// Package renderer serializes typed Kubernetes resources into deterministic
// YAML manifests without mutating the in-memory deployment objects.
package renderer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"
)

const manifestFileName = "manifests.yaml"

// Options controls deterministic manifest serialization.
type Options struct {
	OutputDirectory string
	RedactSecrets   bool
}

// FileResult describes one rendered manifest bundle.
type FileResult struct {
	Path      string
	Resources []projectresource.Identity
	Redacted  bool
}

// Result describes all renderer output.
type Result struct {
	Files []FileResult
}

// Renderer writes Kubernetes resources as deterministic YAML manifests.
type Renderer interface {
	Render(ctx context.Context, resources []projectresource.Resource, opts Options) (*Result, error)
}

// YAMLRenderer writes one atomic, deterministic multi-document YAML bundle.
type YAMLRenderer struct{}

// New creates the default YAML renderer.
func New() *YAMLRenderer { return &YAMLRenderer{} }

// Render writes manifests.yaml inside the selected output directory.
func (r *YAMLRenderer) Render(ctx context.Context, resources []projectresource.Resource, opts Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.OutputDirectory == "" {
		return nil, errors.New("output directory must not be empty")
	}
	if len(resources) == 0 {
		return nil, errors.New("no Kubernetes resources to render")
	}
	ordered := append([]projectresource.Resource(nil), resources...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Order != ordered[j].Order {
			return ordered[i].Order < ordered[j].Order
		}
		left, right := ordered[i].Identity, ordered[j].Identity
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		return left.Name < right.Name
	})

	var output bytes.Buffer
	identities := make([]projectresource.Identity, 0, len(ordered))
	containsSecret := false
	for index, item := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item.Object)
		if err != nil {
			return nil, fmt.Errorf("convert %s %s for rendering: %w", item.Identity.Kind, item.Identity.Name, err)
		}
		if item.Identity.Kind == "Secret" || item.Sensitive {
			containsSecret = true
			if opts.RedactSecrets && item.Identity.Kind == "Secret" {
				redactSecret(object)
			}
		}
		jsonData, err := json.Marshal(object)
		if err != nil {
			return nil, fmt.Errorf("encode %s %s: %w", item.Identity.Kind, item.Identity.Name, err)
		}
		yamlData, err := yaml.JSONToYAML(jsonData)
		if err != nil {
			return nil, fmt.Errorf("serialize %s %s as YAML: %w", item.Identity.Kind, item.Identity.Name, err)
		}
		if index > 0 {
			output.WriteString("---\n")
		}
		output.Write(yamlData)
		if len(yamlData) == 0 || yamlData[len(yamlData)-1] != '\n' {
			output.WriteByte('\n')
		}
		identities = append(identities, item.Identity)
	}

	if err := os.MkdirAll(opts.OutputDirectory, 0o750); err != nil {
		return nil, fmt.Errorf("create output directory %q: %w", opts.OutputDirectory, err)
	}
	mode := os.FileMode(0o644)
	if containsSecret {
		mode = 0o600
	}
	path := filepath.Join(opts.OutputDirectory, manifestFileName)
	if err := writeAtomic(path, output.Bytes(), mode); err != nil {
		return nil, err
	}
	return &Result{Files: []FileResult{{Path: path, Resources: identities, Redacted: opts.RedactSecrets && containsSecret}}}, nil
}

func redactSecret(object map[string]interface{}) {
	data, ok := object["data"].(map[string]interface{})
	if ok {
		for key := range data {
			data[key] = "<redacted>"
		}
	}
	if stringData, ok := object["stringData"].(map[string]interface{}); ok {
		for key := range stringData {
			stringData[key] = "<redacted>"
		}
	}
	metadata, _ := object["metadata"].(map[string]interface{})
	if metadata == nil {
		metadata = make(map[string]interface{})
		object["metadata"] = metadata
	}
	annotations, _ := metadata["annotations"].(map[string]interface{})
	if annotations == nil {
		annotations = make(map[string]interface{})
		metadata["annotations"] = annotations
	}
	annotations["kubernetes-cli.io/redacted"] = "true"
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".manifests-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary manifest in %q: %w", directory, err)
	}
	temporaryPath := temporary.Name()
	cleanup := func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}
	if err := temporary.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("set temporary manifest permissions: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temporary manifest: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temporary manifest: %w", err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("close temporary manifest: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		_ = os.Remove(temporaryPath)
		return fmt.Errorf("replace manifest %q: %w", path, err)
	}
	return nil
}
