package parser

import (
	"fmt"
	"strings"

	"github.com/chigaji/kubernetes-cli/internal/sensitive"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) parseServiceEnvironment(path string, serviceNode *yaml.Node, labels map[string]string) []ir.EnvironmentVariable {
	values := make(map[string]ir.EnvironmentVariable)
	order := make([]string, 0)
	put := func(variable ir.EnvironmentVariable) {
		if _, exists := values[variable.Name]; !exists {
			order = append(order, variable.Name)
		}
		values[variable.Name] = variable
	}

	if envFilesNode, ok := mappingValue(serviceNode, "env_file"); ok {
		for _, file := range b.parseEnvFileDeclarations(path+".env_file", envFilesNode) {
			data, err := b.readFile(file.path)
			if err != nil {
				if !file.required && isNotExist(err) {
					b.warn("COMPOSE_ENV_FILE_OPTIONAL_MISSING", file.fieldPath, file.node, "optional env_file was not found and was skipped", "No action is required if the file is intentionally optional.")
					continue
				}
				b.addError(file.fieldPath, file.node, fmt.Sprintf("read env_file: %v", err))
				continue
			}
			parsed, errs := parseEnvData(data, file.path, b.processEnv)
			if len(errs) > 0 {
				b.fieldErrors = append(b.fieldErrors, errs...)
				continue
			}
			for _, key := range sortedKeys(parsed) {
				put(ir.EnvironmentVariable{
					Name: key, Value: parsed[key], SourceKind: ir.ValueFromEnvFile,
					Source: ir.SourceRef{File: file.path, Path: key},
				})
			}
		}
	}

	if environmentNode, ok := mappingValue(serviceNode, "environment"); ok {
		b.parseExplicitEnvironment(path+".environment", environmentNode, put)
	}

	secretKeys := commaSet(labels["kubernetes-cli.io/secret-keys"])
	configKeys := commaSet(labels["kubernetes-cli.io/config-keys"])
	for key := range secretKeys {
		if _, conflict := configKeys[key]; conflict {
			b.warn("ENV_CLASSIFICATION_CONFLICT", path+".labels", serviceNode, "environment key "+key+" is listed as both secret and config; secret classification wins", "Remove the key from one override list.")
		}
	}

	result := make([]ir.EnvironmentVariable, 0, len(order))
	for _, key := range order {
		variable := values[key]
		_, forceSecret := secretKeys[key]
		_, forceConfig := configKeys[key]
		variable.Sensitive = forceSecret || (!forceConfig && sensitive.Key(key))
		result = append(result, variable)
	}
	return result
}

func (b *projectBuilder) parseExplicitEnvironment(path string, node *yaml.Node, put func(ir.EnvironmentVariable)) {
	if node.Tag == "!!null" {
		return
	}
	if node.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(node.Content); index += 2 {
			keyNode, valueNode := node.Content[index], node.Content[index+1]
			key := keyNode.Value
			fieldPath := path + "." + key
			if !validVariableName(key) {
				b.addError(fieldPath, keyNode, "invalid environment variable name")
				continue
			}
			value, present := scalarString(valueNode)
			if !present {
				value, present = b.processEnv[key]
				if !present {
					b.warn("COMPOSE_ENV_UNRESOLVED", fieldPath, keyNode, "environment key has no value and is not present in the process environment; it was omitted", "Set the value explicitly or export the variable before conversion.")
					continue
				}
			}
			put(ir.EnvironmentVariable{Name: key, Value: value, SourceKind: ir.ValueFromEnvironment, Source: b.ref(fieldPath, keyNode)})
		}
		return
	}
	if node.Kind == yaml.SequenceNode {
		for index, item := range node.Content {
			fieldPath := fmt.Sprintf("%s[%d]", path, index)
			if item.Kind != yaml.ScalarNode {
				b.addError(fieldPath, item, "environment list entries must be strings")
				continue
			}
			key, value, hasValue := strings.Cut(item.Value, "=")
			if !validVariableName(key) {
				b.addError(fieldPath, item, "invalid environment variable name")
				continue
			}
			if !hasValue {
				var present bool
				value, present = b.processEnv[key]
				if !present {
					b.warn("COMPOSE_ENV_UNRESOLVED", fieldPath, item, "environment key "+key+" has no value and was omitted", "Set the value explicitly or export the variable before conversion.")
					continue
				}
			}
			put(ir.EnvironmentVariable{Name: key, Value: value, SourceKind: ir.ValueFromEnvironment, Source: b.ref(fieldPath, item)})
		}
		return
	}
	b.addError(path, node, "must be a mapping or list")
}

type envFileDeclaration struct {
	path      string
	required  bool
	fieldPath string
	node      *yaml.Node
}

func (b *projectBuilder) parseEnvFileDeclarations(path string, node *yaml.Node) []envFileDeclaration {
	items := []*yaml.Node{node}
	if node.Kind == yaml.SequenceNode {
		items = node.Content
	}
	declarations := make([]envFileDeclaration, 0, len(items))
	for index, item := range items {
		fieldPath := path
		if node.Kind == yaml.SequenceNode {
			fieldPath = fmt.Sprintf("%s[%d]", path, index)
		}
		declaration := envFileDeclaration{required: true, fieldPath: fieldPath, node: item}
		if item.Kind == yaml.ScalarNode {
			declaration.path = b.resolvePath(item.Value)
		} else if item.Kind == yaml.MappingNode {
			pathNode, found := mappingValue(item, "path")
			if !found || strings.TrimSpace(pathNode.Value) == "" {
				b.addError(fieldPath+".path", item, "required non-empty path is missing")
				continue
			}
			declaration.path = b.resolvePath(pathNode.Value)
			if requiredNode, ok := mappingValue(item, "required"); ok {
				required, err := scalarBool(requiredNode)
				if err != nil {
					b.addError(fieldPath+".required", requiredNode, err.Error())
					continue
				}
				declaration.required = required
			}
			if formatNode, ok := mappingValue(item, "format"); ok && formatNode.Value != "compose" {
				b.warn("COMPOSE_ENV_FILE_FORMAT_UNSUPPORTED", fieldPath+".format", formatNode, "non-Compose env_file format was skipped", "Use standard key=value env_file syntax.")
			}
		} else {
			b.addError(fieldPath, item, "must be a path or mapping")
			continue
		}
		declarations = append(declarations, declaration)
	}
	return declarations
}

func commaSet(value string) map[string]struct{} {
	result := make(map[string]struct{})
	for _, item := range strings.Split(value, ",") {
		if key := strings.TrimSpace(item); key != "" {
			result[key] = struct{}{}
		}
	}
	return result
}
