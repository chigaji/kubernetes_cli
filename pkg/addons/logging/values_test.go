package logging

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/addons"
)

func TestBuildLokiValuesMergesOverridesThenAppliesSafetySettings(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "loki.yaml")
	if err := os.WriteFile(path, []byte("singleBinary:\n  resources:\n    requests:\n      memory: 768Mi\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	values, err := buildLokiValues(Options{ValuesFile: path, StorageClass: "longhorn", Retention: 168 * time.Hour})
	if err != nil {
		t.Fatalf("buildLokiValues() error = %v", err)
	}
	if got := valueAt(values, "singleBinary", "resources", "requests", "memory"); got != "768Mi" {
		t.Fatalf("memory request = %#v", got)
	}
	if got := valueAt(values, "loki", "limits_config", "retention_period"); got != "168h" {
		t.Fatalf("retention = %#v", got)
	}
}

func TestOptionsRejectSubHourRetention(t *testing.T) {
	t.Parallel()
	_, err := optionsFromGeneric(addonsInstallOptions(map[string]string{"retention": "30m"}))
	if err == nil {
		t.Fatal("optionsFromGeneric() error = nil")
	}
}

func addonsInstallOptions(settings map[string]string) addons.InstallOptions {
	return addons.InstallOptions{Settings: settings}
}
