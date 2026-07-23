// Package pipeline orchestrates the strict Parser → IR → Translator →
// Renderer → Deployer flow.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/config"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/parser"
	"github.com/chigaji/kubernetes-cli/pkg/renderer"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	"github.com/chigaji/kubernetes-cli/pkg/translator"
	"k8s.io/client-go/rest"
)

// DryRunMode controls pipeline cluster interaction.
type DryRunMode string

const (
	DryRunNone   DryRunMode = "none"
	DryRunClient DryRunMode = "client"
	DryRunServer DryRunMode = "server"
)

// Options contains one complete conversion invocation.
type Options struct {
	ComposePath      string
	OutputDirectory  string
	Namespace        string
	Domain           string
	Kubeconfig       string
	ReplicaOverrides map[string]int32
	DryRun           DryRunMode
	Deploy           bool
	Redact           bool
	ForceConflicts   bool
	Timeout          time.Duration
	NamespaceTimeout time.Duration
}

// Result reports the output of every completed stage.
type Result struct {
	Resources   []projectresource.Resource
	Diagnostics []diagnostic.Diagnostic
	Render      *renderer.Result
	Preflight   *deployer.ApplyResult
	Apply       *deployer.ApplyResult
}

// Observer receives safe user-facing transitions as the pipeline runs.
type Observer interface {
	Diagnostic(diagnostic.Diagnostic)
	Status(deployer.StatusEvent)
}

type nopObserver struct{}

func (nopObserver) Diagnostic(diagnostic.Diagnostic) {}
func (nopObserver) Status(deployer.StatusEvent)      {}

// DeployerFactory creates a cluster-bound deployment implementation.
type DeployerFactory func(*rest.Config) (deployer.Deployer, error)

// Runner executes the complete strict pipeline with injected stages.
type Runner struct {
	parser          parser.Parser
	translator      translator.Translator
	renderer        renderer.Renderer
	resolver        config.KubeconfigResolver
	deployerFactory DeployerFactory
	observer        Observer
	logger          *slog.Logger
}

// New creates a fully injectable pipeline runner.
func New(parserStage parser.Parser, translatorStage translator.Translator, rendererStage renderer.Renderer, resolver config.KubeconfigResolver, factory DeployerFactory, observer Observer, logger *slog.Logger) (*Runner, error) {
	if parserStage == nil || translatorStage == nil || rendererStage == nil {
		return nil, errors.New("parser, translator, and renderer stages are required")
	}
	if resolver == nil || factory == nil {
		return nil, errors.New("kubeconfig resolver and deployer factory are required")
	}
	if observer == nil {
		observer = nopObserver{}
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Runner{
		parser: parserStage, translator: translatorStage, renderer: rendererStage,
		resolver: resolver, deployerFactory: factory, observer: observer, logger: logger,
	}, nil
}

// NewDefault creates the production parser, translator, renderer, resolver,
// and client-go deployment factory.
func NewDefault(observer Observer, logger *slog.Logger) (*Runner, error) {
	return New(parser.New(), translator.New(), renderer.New(), config.NewKubeconfigResolver(), func(configuration *rest.Config) (deployer.Deployer, error) {
		return deployer.NewForConfig(configuration)
	}, observer, logger)
}

// Run executes conversion and optional deployment.
func (r *Runner) Run(ctx context.Context, opts Options) (*Result, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	result := &Result{}
	r.logger.DebugContext(ctx, "parse Compose project", "stage", "parser", "path", opts.ComposePath)
	parsed, err := r.parser.Parse(ctx, opts.ComposePath, parser.Options{})
	if err != nil {
		return result, fmt.Errorf("parser stage: %w", err)
	}
	r.observeDiagnostics(&result.Diagnostics, parsed.Diagnostics)

	r.logger.DebugContext(ctx, "translate project", "stage", "translator", "project", parsed.Project.Name)
	translated, err := r.translator.Translate(ctx, parsed.Project, translator.Options{
		Namespace: opts.Namespace, Domain: opts.Domain, ReplicaOverrides: opts.ReplicaOverrides,
	})
	if err != nil {
		return result, fmt.Errorf("translator stage: %w", err)
	}
	result.Resources = translated.Resources
	r.observeDiagnostics(&result.Diagnostics, translated.Diagnostics)

	r.logger.DebugContext(ctx, "render manifests", "stage", "renderer", "resources", len(result.Resources), "output", opts.OutputDirectory, "redacted", opts.Redact)
	result.Render, err = r.renderer.Render(ctx, result.Resources, renderer.Options{OutputDirectory: opts.OutputDirectory, RedactSecrets: opts.Redact})
	if err != nil {
		return result, fmt.Errorf("renderer stage: %w", err)
	}
	if opts.DryRun == DryRunClient || (!opts.Deploy && opts.DryRun != DryRunServer) {
		return result, nil
	}

	r.logger.DebugContext(ctx, "resolve Kubernetes client", "stage", "deployer", "namespace", opts.Namespace)
	configuration, err := r.resolver.Resolve(ctx, opts.Kubeconfig)
	if err != nil {
		return result, fmt.Errorf("deployer configuration: %w", err)
	}
	deployment, err := r.deployerFactory(configuration.Config)
	if err != nil {
		return result, fmt.Errorf("construct deployer: %w", err)
	}
	deployOptions := deployer.Options{
		Namespace: opts.Namespace, FieldManager: "kubernetes-cli", ForceConflicts: opts.ForceConflicts,
		NamespaceTimeout: opts.NamespaceTimeout,
	}
	if opts.DryRun == DryRunServer {
		deployOptions.DryRun = deployer.DryRunServer
	}
	deploymentCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	if err := deployment.EnsureNamespace(deploymentCtx, opts.Namespace, deployOptions); err != nil {
		return result, fmt.Errorf("ensure namespace: %w", err)
	}
	r.logger.DebugContext(ctx, "server-side preflight", "stage", "deployer", "resources", len(result.Resources))
	result.Preflight, err = deployment.Preflight(deploymentCtx, result.Resources, deployOptions)
	if err != nil {
		return result, fmt.Errorf("server-side preflight: %w", err)
	}
	if opts.DryRun == DryRunServer {
		return result, nil
	}

	r.logger.DebugContext(ctx, "apply resources", "stage", "deployer", "resources", len(result.Resources))
	result.Apply, err = deployment.Apply(deploymentCtx, result.Resources, deployOptions)
	if err != nil {
		return result, fmt.Errorf("apply resources: %w", err)
	}
	statusEvents, err := deployment.WatchStatus(deploymentCtx, result.Resources, deployer.WatchOptions{Namespace: opts.Namespace, Timeout: opts.Timeout})
	if err != nil {
		return result, fmt.Errorf("start readiness tracking: %w", err)
	}
	for event := range statusEvents {
		r.observer.Status(event)
		if event.Phase == deployer.StatusFailed || event.Phase == deployer.StatusTimedOut {
			return result, fmt.Errorf("workload readiness failed: %s %s/%s: %s", event.Identity.Kind, event.Identity.Namespace, event.Identity.Name, event.Reason)
		}
	}
	if err := deploymentCtx.Err(); err != nil {
		return result, fmt.Errorf("deployment timed out or was canceled: %w", err)
	}
	return result, nil
}

func (r *Runner) observeDiagnostics(target *[]diagnostic.Diagnostic, values []diagnostic.Diagnostic) {
	*target = append(*target, values...)
	for _, item := range values {
		r.observer.Diagnostic(item)
	}
}

func validateOptions(opts Options) error {
	if opts.ComposePath == "" || opts.OutputDirectory == "" || opts.Namespace == "" {
		return errors.New("compose path, output directory, and namespace are required")
	}
	switch opts.DryRun {
	case DryRunNone, DryRunClient, DryRunServer:
	default:
		return fmt.Errorf("invalid dry-run mode %q", opts.DryRun)
	}
	if opts.Deploy && opts.DryRun == DryRunClient {
		return errors.New("client dry-run cannot deploy")
	}
	if opts.Timeout <= 0 || opts.NamespaceTimeout <= 0 {
		return errors.New("timeouts must be greater than zero")
	}
	return nil
}
