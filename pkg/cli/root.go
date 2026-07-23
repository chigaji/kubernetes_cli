// Package cli defines the kubernetes-cli command tree and its user-facing options.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"
)

const commandName = "kubernetes-cli"

// ErrPipelineUnavailable indicates that a construction phase has not wired the
// conversion pipeline yet.
var ErrPipelineUnavailable = errors.New("conversion pipeline is not available yet")

// ErrAddonUnavailable indicates that the optional day-2 add-on wiring is absent.
var ErrAddonUnavailable = errors.New("add-on manager is not available")

// Handler executes a validated convert-compose invocation.
type Handler func(context.Context, Options) error

// AddonHandler executes a validated add-on invocation.
type AddonHandler func(context.Context, AddonOptions) error

// Streams contains the standard streams used by the command tree.
type Streams struct {
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
}

// NewRootCommand creates the complete Cobra command tree.
func NewRootCommand(streams Streams, handler Handler, addonHandlers ...AddonHandler) *cobra.Command {
	streams = defaultStreams(streams)

	root := &cobra.Command{
		Use:           commandName,
		Short:         "Convert Docker Compose applications into K3s manifests",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.ErrOut)
	root.AddCommand(newConvertCommand(handler))
	var addonHandler AddonHandler
	if len(addonHandlers) > 0 {
		addonHandler = addonHandlers[0]
	}
	root.AddCommand(newAddonsCommand(addonHandler))
	root.AddCommand(newVersionCommand())
	root.AddCommand(newCompletionCommand(root))

	return root
}

// Execute runs the CLI with process standard streams and arguments.
func Execute() error {
	streams := defaultStreams(Streams{})
	return NewRootCommand(streams, newPipelineHandler(streams), newAddonHandler(streams)).Execute()
}

func newConvertCommand(handler Handler) *cobra.Command {
	command := &cobra.Command{
		Use:   "convert",
		Short: "Convert source configuration into Kubernetes resources",
	}
	command.AddCommand(newComposeCommand(handler))
	return command
}

func newComposeCommand(handler Handler) *cobra.Command {
	options := Options{}
	command := &cobra.Command{
		Use:   "compose",
		Short: "Convert a Compose Specification file into K3s manifests",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := options.Validate(); err != nil {
				return fmt.Errorf("validate options: %w", err)
			}
			if handler == nil {
				return ErrPipelineUnavailable
			}
			return handler(cmd.Context(), options)
		},
	}

	flags := command.Flags()
	flags.StringVarP(&options.ComposePath, "file", "f", "docker-compose.yml", "path to the Compose Specification file")
	flags.StringVarP(&options.OutputDirectory, "output", "o", "manifests", "directory for rendered Kubernetes manifests")
	flags.StringVarP(&options.Namespace, "namespace", "n", "default", "target Kubernetes namespace")
	flags.StringArrayVar(&options.ReplicaOverrides, "replicas", nil, "replica override in service=count form (repeatable)")
	flags.Var(newDryRunValue(&options.DryRun), "dry-run", "dry-run strategy: none, client, or server")
	flags.BoolVar(&options.Deploy, "deploy", false, "apply generated resources to the target K3s cluster")
	flags.StringVar(&options.Kubeconfig, "kubeconfig", "", "path to the kubeconfig file")
	flags.BoolVar(&options.Verbose, "verbose", false, "enable verbose structured logging")
	flags.BoolVar(&options.Redact, "redact", false, "redact Secret values in rendered manifests")
	flags.StringVar(&options.Domain, "domain", "", "base domain for explicitly exposed services")
	flags.BoolVar(&options.ForceConflicts, "force-conflicts", false, "force Server-Side Apply field ownership conflicts")
	flags.DurationVar(&options.Timeout, "timeout", 5*time.Minute, "overall deployment readiness timeout")
	flags.DurationVar(&options.NamespaceTimeout, "namespace-timeout", 30*time.Second, "namespace activation timeout")

	return command
}

type dryRunValue struct {
	target *DryRunMode
}

func newDryRunValue(target *DryRunMode) *dryRunValue {
	*target = DryRunNone
	return &dryRunValue{target: target}
}

func (v *dryRunValue) String() string {
	if v == nil || v.target == nil {
		return string(DryRunNone)
	}
	return string(*v.target)
}

func (v *dryRunValue) Set(value string) error {
	mode := DryRunMode(value)
	switch mode {
	case DryRunNone, DryRunClient, DryRunServer:
		*v.target = mode
		return nil
	default:
		return fmt.Errorf("must be one of none, client, or server")
	}
}

func (v *dryRunValue) Type() string {
	return "strategy"
}

func defaultStreams(streams Streams) Streams {
	if streams.In == nil {
		streams.In = os.Stdin
	}
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.ErrOut == nil {
		streams.ErrOut = os.Stderr
	}
	return streams
}
