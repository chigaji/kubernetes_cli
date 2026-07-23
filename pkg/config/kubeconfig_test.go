package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolve_ExplicitFlagPrecedesEnvironment(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	flagPath := writeKubeconfig(t, directory, "flag.yaml", "https://flag.example")
	envPath := writeKubeconfig(t, directory, "env.yaml", "https://env.example")
	resolver := NewKubeconfigResolver()
	resolver.lookupEnv = func(key string) (string, bool) { return envPath, key == "KUBECONFIG" }

	result, err := resolver.Resolve(context.Background(), flagPath)
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if result.Source != KubeconfigFlag || result.Path != flagPath || result.Config.Host != "https://flag.example" {
		t.Fatalf("RESTConfig = %#v", result)
	}
}

func TestResolve_UsesEnvironmentBeforeUserDefault(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	envPath := writeKubeconfig(t, directory, "env.yaml", "https://env.example")
	userPath := filepath.Join(directory, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
		t.Fatal(err)
	}
	writeKubeconfigAt(t, userPath, "https://user.example")
	resolver := NewKubeconfigResolver()
	resolver.lookupEnv = func(key string) (string, bool) { return envPath, key == "KUBECONFIG" }
	resolver.userHomeDir = func() (string, error) { return directory, nil }

	result, err := resolver.Resolve(context.Background(), "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if result.Source != KubeconfigEnvironment || result.Config.Host != "https://env.example" {
		t.Fatalf("RESTConfig = %#v", result)
	}
}

func TestResolve_UsesUserDefault(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	path := filepath.Join(directory, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeKubeconfigAt(t, path, "https://user.example")
	resolver := NewKubeconfigResolver()
	resolver.lookupEnv = func(string) (string, bool) { return "", false }
	resolver.userHomeDir = func() (string, error) { return directory, nil }

	result, err := resolver.Resolve(context.Background(), "")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if result.Source != KubeconfigUserDefault || result.Path != path {
		t.Fatalf("RESTConfig = %#v", result)
	}
}

func TestResolve_ReportsMissingConfiguration(t *testing.T) {
	t.Parallel()

	resolver := NewKubeconfigResolver()
	resolver.lookupEnv = func(string) (string, bool) { return "", false }
	resolver.userHomeDir = func() (string, error) { return "/missing-home", nil }
	resolver.stat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	_, err := resolver.Resolve(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "no kubeconfig found") {
		t.Fatalf("Resolve() error = %v", err)
	}
}

func TestResolve_HonorsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewKubeconfigResolver().Resolve(ctx, "unused")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Resolve() error = %v, want context.Canceled", err)
	}
}

func writeKubeconfig(t *testing.T, directory, name, server string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	writeKubeconfigAt(t, path, server)
	return path
}

func writeKubeconfigAt(t *testing.T, path, server string) {
	t.Helper()
	content := `apiVersion: v1
kind: Config
clusters:
- name: target
  cluster:
    server: ` + server + `
contexts:
- name: target
  context:
    cluster: target
    user: operator
current-context: target
users:
- name: operator
  user: {}
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
}
