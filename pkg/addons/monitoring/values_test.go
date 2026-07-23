package monitoring

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildValuesMergesUserOverridesAndDynamicSettings(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(path, []byte("prometheus:\n  prometheusSpec:\n    retention: 14d\n"), 0o600); err != nil {
		t.Fatalf("write values fixture: %v", err)
	}
	values, err := buildValues(Options{ValuesFile: path, StorageClass: "longhorn", GrafanaHost: "grafana.example.com", IngressClass: "traefik"}, "admin-secret")
	if err != nil {
		t.Fatalf("buildValues() error = %v", err)
	}
	if got := valueAt(values, "prometheus", "prometheusSpec", "retention"); got != "14d" {
		t.Fatalf("retention = %#v", got)
	}
	if got := valueAt(values, "prometheus", "prometheusSpec", "storageSpec", "volumeClaimTemplate", "spec", "storageClassName"); got != "longhorn" {
		t.Fatalf("storageClassName = %#v", got)
	}
	if got := valueAt(values, "grafana", "ingress", "hosts"); len(got.([]interface{})) != 1 {
		t.Fatalf("ingress hosts = %#v", got)
	}
}
