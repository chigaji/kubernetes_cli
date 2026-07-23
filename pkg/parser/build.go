package parser

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

type projectBuilder struct {
	file        string
	dir         string
	readFile    func(string) ([]byte, error)
	processEnv  map[string]string
	diagnostics []diagnostic.Diagnostic
	fieldErrors []FieldError
}

func (b *projectBuilder) build(root *yaml.Node, explicitProjectName string) *ir.ComposeProject {
	b.inspectTopLevel(root)
	project := &ir.ComposeProject{
		Name:       b.projectName(root, explicitProjectName),
		SourcePath: b.file,
		Labels:     map[string]string{},
	}
	if labelsNode, ok := mappingValue(root, "labels"); ok {
		labels, err := stringMap(labelsNode)
		if err != nil {
			b.addError("labels", labelsNode, err.Error())
		} else {
			project.Labels = labels
		}
	}
	project.Volumes = b.buildVolumes(root)
	project.Configs = b.buildConfigs(root)
	project.Secrets = b.buildSecrets(root)
	project.Services = b.buildServices(root)
	b.validateReferences(project)
	return project
}

func (b *projectBuilder) inspectTopLevel(root *yaml.Node) {
	for index := 0; index+1 < len(root.Content); index += 2 {
		key, value := root.Content[index], root.Content[index+1]
		if strings.HasPrefix(key.Value, "x-") {
			continue
		}
		if _, known := supportedTopLevelFields[key.Value]; !known {
			b.warn("COMPOSE_FIELD_UNKNOWN", key.Value, key, "unknown top-level Compose field was skipped", "Remove the field or translate it manually.")
			continue
		}
		switch key.Value {
		case "version":
			b.warn("COMPOSE_LEGACY_VERSION", "version", key, "legacy Compose version is ignored; the Compose Specification is assumed", "Remove the version field.")
		case "networks":
			if value.Tag != "!!null" && len(value.Content) > 0 {
				b.warn("COMPOSE_NETWORKS_PARTIAL", "networks", key, "custom network isolation and drivers are not represented in v1", "Use Kubernetes Services and add NetworkPolicy manually if isolation is required.")
			}
		}
	}
}

func (b *projectBuilder) projectName(root *yaml.Node, explicit string) string {
	if name := strings.TrimSpace(explicit); name != "" {
		return name
	}
	if node, ok := mappingValue(root, "name"); ok {
		if value, valid := scalarString(node); valid && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		b.addError("name", node, "project name must be a non-empty string")
	}
	return filepath.Base(b.dir)
}

func (b *projectBuilder) buildServices(root *yaml.Node) []ir.Service {
	node, ok := mappingValue(root, "services")
	if !ok {
		b.addError("services", root, "required field is missing")
		return nil
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		b.addError("services", node, "must be a non-empty mapping")
		return nil
	}
	services := make([]ir.Service, 0, len(node.Content)/2)
	seen := make(map[string]struct{})
	for index := 0; index+1 < len(node.Content); index += 2 {
		nameNode, serviceNode := node.Content[index], node.Content[index+1]
		name := strings.TrimSpace(nameNode.Value)
		path := "services." + name
		if name == "" {
			b.addError(path, nameNode, "service name must not be empty")
			continue
		}
		if _, exists := seen[name]; exists {
			b.addError(path, nameNode, "service is declared more than once")
			continue
		}
		seen[name] = struct{}{}
		if serviceNode.Kind != yaml.MappingNode {
			b.addError(path, serviceNode, "service must be a mapping")
			continue
		}
		if service := b.buildService(name, serviceNode); service != nil {
			services = append(services, *service)
		}
	}
	return services
}

func (b *projectBuilder) buildVolumes(root *yaml.Node) []ir.Volume {
	node, ok := mappingValue(root, "volumes")
	if !ok || node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		b.addError("volumes", node, "must be a mapping")
		return nil
	}
	volumes := make([]ir.Volume, 0, len(node.Content)/2)
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, value := node.Content[index], node.Content[index+1]
		path := "volumes." + key.Value
		volume := ir.Volume{Name: key.Value, Kind: ir.VolumePersistent, Size: "1Gi", Source: b.ref(path, key), Labels: map[string]string{}}
		if value.Tag != "!!null" && value.Kind != yaml.MappingNode {
			b.addError(path, value, "volume definition must be a mapping or null")
			continue
		}
		if value.Kind == yaml.MappingNode {
			if externalNode, found := mappingValue(value, "external"); found {
				external, err := scalarBool(externalNode)
				if err != nil {
					b.addError(path+".external", externalNode, err.Error())
				} else {
					volume.External = external
					if external {
						b.warn("COMPOSE_EXTERNAL_VOLUME_UNSUPPORTED", path+".external", externalNode, "external volumes are not resolved in v1", "Create and mount the Kubernetes storage manually.")
					}
				}
			}
			if labelsNode, found := mappingValue(value, "labels"); found {
				labels, err := stringMap(labelsNode)
				if err != nil {
					b.addError(path+".labels", labelsNode, err.Error())
				} else {
					volume.Labels = labels
					if size := strings.TrimSpace(labels["kubernetes-cli.io/size"]); size != "" {
						volume.Size = size
					}
					volume.StorageClass = strings.TrimSpace(labels["kubernetes-cli.io/storage-class"])
				}
			}
			for fieldIndex := 0; fieldIndex+1 < len(value.Content); fieldIndex += 2 {
				field := value.Content[fieldIndex]
				if field.Value != "external" && field.Value != "labels" && field.Value != "name" {
					b.warn("COMPOSE_VOLUME_FIELD_UNSUPPORTED", path+"."+field.Value, field, "volume field has no portable K3s local-path equivalent and was skipped", "Configure storage explicitly after conversion.")
				}
			}
		}
		volumes = append(volumes, volume)
	}
	return volumes
}

func (b *projectBuilder) buildConfigs(root *yaml.Node) []ir.ConfigFile {
	return b.buildProjectFiles(root, "configs", false)
}

func (b *projectBuilder) buildSecrets(root *yaml.Node) []ir.SecretFile {
	configs := b.buildProjectFiles(root, "secrets", true)
	secrets := make([]ir.SecretFile, 0, len(configs))
	for _, config := range configs {
		secrets = append(secrets, ir.SecretFile(config))
	}
	return secrets
}

func (b *projectBuilder) buildProjectFiles(root *yaml.Node, field string, sensitive bool) []ir.ConfigFile {
	node, ok := mappingValue(root, field)
	if !ok || node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		b.addError(field, node, "must be a mapping")
		return nil
	}
	files := make([]ir.ConfigFile, 0, len(node.Content)/2)
	for index := 0; index+1 < len(node.Content); index += 2 {
		key, definition := node.Content[index], node.Content[index+1]
		path := field + "." + key.Value
		if definition.Kind != yaml.MappingNode {
			b.addError(path, definition, "definition must be a mapping containing file")
			continue
		}
		if externalNode, found := mappingValue(definition, "external"); found {
			external, err := scalarBool(externalNode)
			if err != nil {
				b.addError(path+".external", externalNode, err.Error())
			} else if external {
				b.warn("COMPOSE_EXTERNAL_FILE_UNSUPPORTED", path+".external", externalNode, "external project files are not resolved in v1", "Provide a local file-backed definition.")
				continue
			}
		}
		fileNode, found := mappingValue(definition, "file")
		fileName, valid := scalarString(fileNode)
		if !found || !valid || strings.TrimSpace(fileName) == "" {
			b.addError(path+".file", definition, "a non-empty local file path is required")
			continue
		}
		resolved := b.resolvePath(fileName)
		content, err := b.readFile(resolved)
		if err != nil {
			kind := "config"
			if sensitive {
				kind = "secret"
			}
			b.addError(path+".file", fileNode, fmt.Sprintf("read %s file: %v", kind, err))
			continue
		}
		files = append(files, ir.ConfigFile{Name: key.Value, SourcePath: resolved, Content: content, Source: b.ref(path, key)})
	}
	return files
}

func (b *projectBuilder) addError(path string, node *yaml.Node, message string) {
	error := FieldError{File: b.file, FieldPath: path, Message: message}
	if node != nil {
		error.Line, error.Column = node.Line, node.Column
	}
	b.fieldErrors = append(b.fieldErrors, error)
}

func (b *projectBuilder) warn(code, path string, node *yaml.Node, message, suggestion string) {
	d := diagnostic.Diagnostic{Code: code, Severity: diagnostic.SeverityWarning, File: b.file, FieldPath: path, Message: message, Suggestion: suggestion}
	if node != nil {
		d.Line, d.Column = node.Line, node.Column
	}
	if strings.HasPrefix(path, "services.") {
		parts := strings.Split(path, ".")
		if len(parts) > 1 {
			d.Service = parts[1]
		}
	}
	b.diagnostics = append(b.diagnostics, d)
}

func (b *projectBuilder) ref(path string, node *yaml.Node) ir.SourceRef {
	ref := ir.SourceRef{File: b.file, Path: path}
	if node != nil {
		ref.Line, ref.Column = node.Line, node.Column
	}
	return ref
}

func (b *projectBuilder) resolvePath(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(b.dir, filepath.Clean(path))
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
