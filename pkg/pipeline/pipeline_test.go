package pipeline

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/config"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"github.com/chigaji/kubernetes-cli/pkg/parser"
	"github.com/chigaji/kubernetes-cli/pkg/renderer"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	"github.com/chigaji/kubernetes-cli/pkg/translator"
	"k8s.io/client-go/rest"
)

func TestRun_ClientOnlyUsesStrictLocalStageOrder(t *testing.T) {
	t.Parallel()

	var calls []string
	runner := newTestRunner(t, &calls, &fakeDeployer{})
	result, err := runner.Run(context.Background(), testOptions())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got, want := calls, []string{"parse", "translate", "render"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stage order = %v, want %v", got, want)
	}
	if result.Render == nil || len(result.Render.Files) != 1 {
		t.Fatalf("render result = %#v", result.Render)
	}
}

func TestRun_DeployPreflightsAppliesThenTracksReadiness(t *testing.T) {
	t.Parallel()

	var calls []string
	deployment := &fakeDeployer{calls: &calls}
	observer := &recordingObserver{}
	runner := newTestRunnerWithObserver(t, &calls, deployment, observer)
	opts := testOptions()
	opts.Deploy = true

	result, err := runner.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := []string{"parse", "translate", "render", "resolve", "factory", "ensure", "preflight", "apply", "watch"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("stage order = %v, want %v", calls, want)
	}
	if result.Preflight == nil || result.Apply == nil {
		t.Fatalf("deployment results = %#v", result)
	}
	if len(observer.statuses) != 1 || observer.statuses[0].Phase != deployer.StatusReady {
		t.Fatalf("observed statuses = %#v", observer.statuses)
	}
}

func TestRun_PreflightFailurePreventsMutation(t *testing.T) {
	t.Parallel()

	var calls []string
	deployment := &fakeDeployer{calls: &calls, preflightErr: errors.New("rejected")}
	runner := newTestRunner(t, &calls, deployment)
	opts := testOptions()
	opts.Deploy = true

	_, err := runner.Run(context.Background(), opts)
	if err == nil || !errors.Is(err, deployment.preflightErr) {
		t.Fatalf("Run() error = %v", err)
	}
	want := []string{"parse", "translate", "render", "resolve", "factory", "ensure", "preflight"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("stage order = %v, want %v", calls, want)
	}
}

func TestRun_ServerDryRunStopsAfterPreflight(t *testing.T) {
	t.Parallel()

	var calls []string
	deployment := &fakeDeployer{calls: &calls}
	runner := newTestRunner(t, &calls, deployment)
	opts := testOptions()
	opts.DryRun = DryRunServer

	result, err := runner.Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := []string{"parse", "translate", "render", "resolve", "factory", "ensure", "preflight"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("stage order = %v, want %v", calls, want)
	}
	if result.Preflight == nil || result.Apply != nil {
		t.Fatalf("deployment results = %#v", result)
	}
}

type fakeParser struct{ calls *[]string }

func (f fakeParser) Parse(context.Context, string, parser.Options) (*parser.Result, error) {
	*f.calls = append(*f.calls, "parse")
	return &parser.Result{Project: &ir.ComposeProject{Name: "demo"}}, nil
}

type fakeTranslator struct{ calls *[]string }

func (f fakeTranslator) Translate(context.Context, *ir.ComposeProject, translator.Options) (*translator.Result, error) {
	*f.calls = append(*f.calls, "translate")
	return &translator.Result{}, nil
}

type fakeRenderer struct{ calls *[]string }

func (f fakeRenderer) Render(context.Context, []projectresource.Resource, renderer.Options) (*renderer.Result, error) {
	*f.calls = append(*f.calls, "render")
	return &renderer.Result{Files: []renderer.FileResult{{Path: "manifests.yaml"}}}, nil
}

type fakeResolver struct{ calls *[]string }

func (f fakeResolver) Resolve(context.Context, string) (*config.RESTConfig, error) {
	*f.calls = append(*f.calls, "resolve")
	return &config.RESTConfig{Config: &rest.Config{Host: "https://example.invalid"}}, nil
}

type fakeDeployer struct {
	calls        *[]string
	preflightErr error
}

func (f *fakeDeployer) record(call string) {
	if f.calls != nil {
		*f.calls = append(*f.calls, call)
	}
}

func (f *fakeDeployer) EnsureNamespace(context.Context, string, deployer.Options) error {
	f.record("ensure")
	return nil
}

func (f *fakeDeployer) Preflight(context.Context, []projectresource.Resource, deployer.Options) (*deployer.ApplyResult, error) {
	f.record("preflight")
	return &deployer.ApplyResult{Completed: f.preflightErr == nil, DryRun: true}, f.preflightErr
}

func (f *fakeDeployer) Apply(context.Context, []projectresource.Resource, deployer.Options) (*deployer.ApplyResult, error) {
	f.record("apply")
	return &deployer.ApplyResult{Completed: true}, nil
}

func (f *fakeDeployer) WatchStatus(context.Context, []projectresource.Resource, deployer.WatchOptions) (<-chan deployer.StatusEvent, error) {
	f.record("watch")
	output := make(chan deployer.StatusEvent, 1)
	output <- deployer.StatusEvent{Identity: projectresource.Identity{Kind: "Deployment", Namespace: "demo", Name: "web"}, Phase: deployer.StatusReady}
	close(output)
	return output, nil
}

type recordingObserver struct{ statuses []deployer.StatusEvent }

func (*recordingObserver) Diagnostic(diagnostic.Diagnostic) {}
func (o *recordingObserver) Status(event deployer.StatusEvent) {
	o.statuses = append(o.statuses, event)
}

func newTestRunner(t *testing.T, calls *[]string, deployment deployer.Deployer) *Runner {
	t.Helper()
	return newTestRunnerWithObserver(t, calls, deployment, nil)
}

func newTestRunnerWithObserver(t *testing.T, calls *[]string, deployment deployer.Deployer, observer Observer) *Runner {
	t.Helper()
	runner, err := New(
		fakeParser{calls: calls}, fakeTranslator{calls: calls}, fakeRenderer{calls: calls}, fakeResolver{calls: calls},
		func(*rest.Config) (deployer.Deployer, error) {
			*calls = append(*calls, "factory")
			return deployment, nil
		}, observer, nil,
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return runner
}

func testOptions() Options {
	return Options{
		ComposePath: "compose.yaml", OutputDirectory: "out", Namespace: "demo",
		DryRun: DryRunNone, Timeout: time.Minute, NamespaceTimeout: 10 * time.Second,
	}
}
