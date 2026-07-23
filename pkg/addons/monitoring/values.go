package monitoring

import (
	_ "embed"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

//go:embed default-values.yaml
var defaultValues []byte

func buildValues(opts Options, secretName string) (map[string]interface{}, error) {
	values, err := decodeValues(defaultValues)
	if err != nil {
		return nil, fmt.Errorf("decode embedded monitoring values: %w", err)
	}
	if opts.ValuesFile != "" {
		contents, readErr := os.ReadFile(opts.ValuesFile)
		if readErr != nil {
			return nil, fmt.Errorf("read values file %q: %w", opts.ValuesFile, readErr)
		}
		overrides, decodeErr := decodeValues(contents)
		if decodeErr != nil {
			return nil, fmt.Errorf("decode values file %q: %w", opts.ValuesFile, decodeErr)
		}
		merge(values, overrides)
	}

	setPath(values, []string{"grafana", "admin", "existingSecret"}, secretName)
	setPath(values, []string{"grafana", "admin", "userKey"}, adminUserKey)
	setPath(values, []string{"grafana", "admin", "passwordKey"}, adminPasswordKey)
	if opts.StorageClass != "" {
		setPath(values, []string{"grafana", "persistence", "storageClassName"}, opts.StorageClass)
		setPath(values, []string{"prometheus", "prometheusSpec", "storageSpec", "volumeClaimTemplate", "spec", "storageClassName"}, opts.StorageClass)
	}
	if opts.GrafanaHost != "" {
		setPath(values, []string{"grafana", "ingress", "enabled"}, true)
		setPath(values, []string{"grafana", "ingress", "ingressClassName"}, opts.IngressClass)
		setPath(values, []string{"grafana", "ingress", "hosts"}, []interface{}{opts.GrafanaHost})
	}
	return values, nil
}

func decodeValues(contents []byte) (map[string]interface{}, error) {
	values := map[string]interface{}{}
	if err := yaml.Unmarshal(contents, &values); err != nil {
		return nil, err
	}
	return values, nil
}

func merge(destination, source map[string]interface{}) {
	for key, value := range source {
		sourceMap, sourceIsMap := value.(map[string]interface{})
		destinationMap, destinationIsMap := destination[key].(map[string]interface{})
		if sourceIsMap && destinationIsMap {
			merge(destinationMap, sourceMap)
			continue
		}
		destination[key] = value
	}
}

func setPath(values map[string]interface{}, path []string, value interface{}) {
	current := values
	for _, part := range path[:len(path)-1] {
		next, ok := current[part].(map[string]interface{})
		if !ok {
			next = map[string]interface{}{}
			current[part] = next
		}
		current = next
	}
	current[path[len(path)-1]] = value
}
