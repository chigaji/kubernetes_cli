package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestConvertCompose_BindsOptions(t *testing.T) {
	t.Parallel()

	want := Options{
		ComposePath:      "compose.yaml",
		OutputDirectory:  "out",
		Namespace:        "production",
		ReplicaOverrides: []string{"web=3", "worker=0"},
		DryRun:           DryRunServer,
		Deploy:           true,
		Kubeconfig:       "/tmp/kubeconfig",
		Verbose:          true,
		Redact:           true,
		Domain:           "example.com",
		ForceConflicts:   true,
		Timeout:          2 * time.Minute,
		NamespaceTimeout: 15 * time.Second,
	}

	var got Options
	handler := func(_ context.Context, options Options) error {
		got = options
		return nil
	}
	command := NewRootCommand(testStreams(), handler)
	command.SetArgs([]string{
		"convert", "compose",
		"--file", "compose.yaml",
		"--output", "out",
		"--namespace", "production",
		"--replicas", "web=3",
		"--replicas", "worker=0",
		"--dry-run", "server",
		"--deploy",
		"--kubeconfig", "/tmp/kubeconfig",
		"--verbose",
		"--redact",
		"--domain", "example.com",
		"--force-conflicts",
		"--timeout", "2m",
		"--namespace-timeout", "15s",
	})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

func TestConvertCompose_RejectsClientDryRunWithDeploy(t *testing.T) {
	t.Parallel()

	command := NewRootCommand(testStreams(), func(context.Context, Options) error {
		t.Fatal("handler must not run when validation fails")
		return nil
	})
	command.SetArgs([]string{"convert", "compose", "--deploy", "--dry-run=client"})

	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "--deploy cannot be combined") {
		t.Fatalf("Execute() error = %v, want deploy/client validation error", err)
	}
}

func TestConvertCompose_RequiresConfiguredPipeline(t *testing.T) {
	t.Parallel()

	command := NewRootCommand(testStreams(), nil)
	command.SetArgs([]string{"convert", "compose"})

	if err := command.Execute(); !errors.Is(err, ErrPipelineUnavailable) {
		t.Fatalf("Execute() error = %v, want %v", err, ErrPipelineUnavailable)
	}
}

func TestVersion_PrintsBuildInformation(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	command := NewRootCommand(Streams{Out: &output}, nil)
	command.SetArgs([]string{"version"})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := output.String(); !strings.Contains(got, "kubernetes-cli version=") {
		t.Fatalf("version output = %q", got)
	}
}

func TestAddonsInstallMonitoring_BindsOptions(t *testing.T) {
	t.Parallel()

	var got AddonOptions
	handler := func(_ context.Context, options AddonOptions) error {
		got = options
		return nil
	}
	command := NewRootCommand(testStreams(), nil, handler)
	command.SetArgs([]string{
		"addons", "install", "monitoring",
		"--namespace", "observability",
		"--kubeconfig", "/tmp/kubeconfig",
		"--values", "monitoring-values.yaml",
		"--storage-class", "longhorn",
		"--grafana-host", "grafana.example.com",
		"--confirm-ingress-working",
		"--chart-version", "86.0.1",
		"--timeout", "12m",
		"--verbose",
	})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got.Operation != AddonInstall || got.Name != "monitoring" || got.Namespace != "observability" || got.StorageClass != "longhorn" {
		t.Fatalf("options = %#v", got)
	}
	if got.GrafanaHost != "grafana.example.com" || !got.ConfirmIngressWorking || got.Timeout != 12*time.Minute {
		t.Fatalf("options = %#v", got)
	}
}

func TestAddonsInstallMonitoring_RequiresIngressConfirmation(t *testing.T) {
	t.Parallel()
	command := NewRootCommand(testStreams(), nil, func(context.Context, AddonOptions) error {
		t.Fatal("handler must not run when validation fails")
		return nil
	})
	command.SetArgs([]string{"addons", "install", "monitoring", "--grafana-host", "grafana.example.com"})
	if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "--confirm-ingress-working") {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestAddonsInstallLogging_BindsDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	var got AddonOptions
	command := NewRootCommand(testStreams(), nil, func(_ context.Context, options AddonOptions) error {
		got = options
		return nil
	})
	command.SetArgs([]string{
		"addons", "install", "logging",
		"--storage-class", "longhorn",
		"--retention", "168h",
		"--cluster-name", "home-lab",
		"--collector-values", "alloy-values.yaml",
		"--chart-version", "18.5.2",
		"--collector-chart-version", "1.11.0",
	})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got.Name != "logging" || got.Namespace != "logging" || got.Retention != 168*time.Hour {
		t.Fatalf("options = %#v", got)
	}
	if got.ClusterName != "home-lab" || got.StorageClass != "longhorn" || got.CollectorValuesFile != "alloy-values.yaml" {
		t.Fatalf("options = %#v", got)
	}
	if got.ChartVersion != "18.5.2" || got.CollectorChartVersion != "1.11.0" || got.GrafanaNamespace != "monitoring" {
		t.Fatalf("options = %#v", got)
	}
}

func TestConvertCompose_ExecutesLocalPipelineAndRedactsSecrets(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	composePath := filepath.Join(directory, "compose.yaml")
	compose := `name: demo
services:
  web:
    image: nginx:1.27
    ports:
      - "8080:80"
    environment:
      DATABASE_PASSWORD: do-not-render
`
	if err := os.WriteFile(composePath, []byte(compose), 0o600); err != nil {
		t.Fatalf("write Compose fixture: %v", err)
	}
	outputDirectory := filepath.Join(directory, "out")
	var stdout, stderr bytes.Buffer
	streams := Streams{In: &bytes.Buffer{}, Out: &stdout, ErrOut: &stderr}
	command := NewRootCommand(streams, newPipelineHandler(streams))
	command.SetArgs([]string{"convert", "compose", "--file", composePath, "--output", outputDirectory, "--namespace", "demo", "--dry-run=client", "--redact"})

	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v, stderr = %s", err, stderr.String())
	}
	manifest, err := os.ReadFile(filepath.Join(outputDirectory, "manifests.yaml"))
	if err != nil {
		t.Fatalf("read rendered manifest: %v", err)
	}
	if strings.Contains(string(manifest), "do-not-render") {
		t.Fatal("rendered manifest leaked a Secret value")
	}
	if !strings.Contains(string(manifest), "<redacted>") || !strings.Contains(string(manifest), "kind: Deployment") {
		t.Fatalf("rendered manifest did not contain expected redaction and workload:\n%s", manifest)
	}
	if !strings.Contains(stdout.String(), "rendered") || !strings.Contains(stdout.String(), "review only") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func testStreams() Streams {
	return Streams{
		In:     &bytes.Buffer{},
		Out:    &bytes.Buffer{},
		ErrOut: &bytes.Buffer{},
	}
}
