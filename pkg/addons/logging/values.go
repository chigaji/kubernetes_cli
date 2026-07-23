package logging

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed default-loki-values.yaml
var defaultLokiValues []byte

//go:embed default-alloy-values.yaml
var defaultAlloyValues []byte

func buildLokiValues(opts Options) (map[string]interface{}, error) {
	values, err := decodeValues(defaultLokiValues)
	if err != nil {
		return nil, fmt.Errorf("decode embedded Loki values: %w", err)
	}
	if err := mergeValuesFile(values, opts.ValuesFile); err != nil {
		return nil, err
	}
	if opts.StorageClass != "" {
		setPath(values, []string{"singleBinary", "persistence", "storageClass"}, opts.StorageClass)
	}
	setPath(values, []string{"loki", "limits_config", "retention_period"}, retentionString(opts))
	return values, nil
}

func buildAlloyValues(opts Options) (map[string]interface{}, error) {
	values, err := decodeValues(defaultAlloyValues)
	if err != nil {
		return nil, fmt.Errorf("decode embedded Alloy values: %w", err)
	}
	if err := mergeValuesFile(values, opts.CollectorValuesFile); err != nil {
		return nil, err
	}
	setPath(values, []string{"alloy", "configMap", "create"}, true)
	setPath(values, []string{"alloy", "configMap", "content"}, alloyConfiguration(opts))
	return values, nil
}

func alloyConfiguration(opts Options) string {
	endpoint := fmt.Sprintf("http://%s-gateway.%s.svc.cluster.local/loki/api/v1/push", DefaultLokiRelease, opts.Namespace)
	return fmt.Sprintf(`loki.write "default" {
  endpoint {
    url = %q
  }
}

discovery.kubernetes "pods" {
  role = "pod"
}

discovery.relabel "pod_logs" {
  targets = discovery.kubernetes.pods.targets

  rule {
    source_labels = ["__meta_kubernetes_namespace"]
    action = "replace"
    target_label = "namespace"
  }
  rule {
    source_labels = ["__meta_kubernetes_pod_name"]
    action = "replace"
    target_label = "pod"
  }
  rule {
    source_labels = ["__meta_kubernetes_pod_container_name"]
    action = "replace"
    target_label = "container"
  }
  rule {
    source_labels = ["__meta_kubernetes_pod_label_app_kubernetes_io_name"]
    action = "replace"
    target_label = "app"
  }
  rule {
    source_labels = ["__meta_kubernetes_namespace", "__meta_kubernetes_pod_container_name"]
    action = "replace"
    separator = "/"
    target_label = "job"
    replacement = "$1"
  }
}

loki.source.kubernetes "pod_logs" {
  targets = discovery.relabel.pod_logs.output
  forward_to = [loki.process.pod_logs.receiver]
}

loki.process "pod_logs" {
  stage.static_labels {
    values = {
      cluster = %q,
    }
  }
  forward_to = [loki.write.default.receiver]
}

loki.source.kubernetes_events "cluster_events" {
  job_name = "integrations/kubernetes/eventhandler"
  log_format = "logfmt"
  forward_to = [loki.process.cluster_events.receiver]
}

loki.process "cluster_events" {
  stage.static_labels {
    values = {
      cluster = %q,
    }
  }
  forward_to = [loki.write.default.receiver]
}
`, endpoint, opts.ClusterName, opts.ClusterName)
}

func retentionString(opts Options) string {
	return fmt.Sprintf("%dh", int(opts.Retention.Hours()))
}

func mergeValuesFile(values map[string]interface{}, path string) error {
	if path == "" {
		return nil
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read values file %q: %w", path, err)
	}
	overrides, err := decodeValues(contents)
	if err != nil {
		return fmt.Errorf("decode values file %q: %w", path, err)
	}
	merge(values, overrides)
	return nil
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

func boolSetting(value string) bool {
	return strings.EqualFold(value, "true")
}
