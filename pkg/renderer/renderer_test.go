package renderer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestRender_DeterministicBundleAndPermissions(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	resources := renderResources(t)
	result, err := New().Render(context.Background(), resources, Options{OutputDirectory: directory})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	path := filepath.Join(directory, manifestFileName)
	if len(result.Files) != 1 || result.Files[0].Path != path {
		t.Fatalf("result = %#v", result)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), "kind: ConfigMap") || !strings.Contains(string(first), "kind: Secret") || !strings.Contains(string(first), "---\n") {
		t.Fatalf("manifest = %s", first)
	}
	if strings.Contains(string(first), "plain-secret") {
		t.Fatal("manifest exposed decoded Secret data")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("manifest mode = %o", info.Mode().Perm())
	}
	if _, err := New().Render(context.Background(), resources, Options{OutputDirectory: directory}); err != nil {
		t.Fatalf("second Render() error = %v", err)
	}
	second, _ := os.ReadFile(path)
	if string(first) != string(second) {
		t.Fatal("rendered output is not deterministic")
	}
	matches, _ := filepath.Glob(filepath.Join(directory, ".manifests-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("temporary files remain: %#v", matches)
	}
}

func TestRender_RedactsCopyWithoutMutatingSecret(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	resources := renderResources(t)
	secret := resources[1].Object.(*corev1.Secret)
	result, err := New().Render(context.Background(), resources, Options{OutputDirectory: directory, RedactSecrets: true})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	data, _ := os.ReadFile(result.Files[0].Path)
	manifest := string(data)
	if !strings.Contains(manifest, "<redacted>") || !strings.Contains(manifest, "kubernetes-cli.io/redacted") {
		t.Fatalf("redacted manifest = %s", manifest)
	}
	if strings.Contains(manifest, "plain-secret") || strings.Contains(manifest, "cGxhaW4tc2VjcmV0") {
		t.Fatal("redacted manifest retained Secret data")
	}
	if string(secret.Data["password"]) != "plain-secret" {
		t.Fatal("renderer mutated in-memory Secret")
	}
	if !result.Files[0].Redacted {
		t.Fatal("result did not report redaction")
	}
}

func TestRender_HonorsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New().Render(ctx, renderResources(t), Options{OutputDirectory: t.TempDir()})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Render() error = %v, want context.Canceled", err)
	}
}

func renderResources(t *testing.T) []projectresource.Resource {
	t.Helper()
	configMap, err := projectresource.New(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "demo"}, Data: map[string]string{"mode": "production"},
	}, schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := projectresource.New(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "credentials", Namespace: "demo"}, Data: map[string][]byte{"password": []byte("plain-secret")},
	}, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, true, 10)
	if err != nil {
		t.Fatal(err)
	}
	return []projectresource.Resource{configMap, secret}
}
