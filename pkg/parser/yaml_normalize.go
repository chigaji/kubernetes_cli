package parser

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// normalizeYAMLNode resolves aliases and YAML merge keys before Compose fields
// are inspected. It also rejects duplicate explicit keys, which yaml.Node keeps
// but ordinary Go map decoding would silently overwrite.
func normalizeYAMLNode(root *yaml.Node, file string) []FieldError {
	var fieldErrors []FieldError
	var resolve func(*yaml.Node, string, map[*yaml.Node]bool)
	resolve = func(node *yaml.Node, path string, aliases map[*yaml.Node]bool) {
		if node == nil {
			return
		}
		if node.Kind == yaml.AliasNode {
			if node.Alias == nil {
				fieldErrors = append(fieldErrors, yamlFieldError(file, path, node, "YAML alias has no target"))
				return
			}
			if aliases[node.Alias] {
				fieldErrors = append(fieldErrors, yamlFieldError(file, path, node, "cyclic YAML alias is not supported"))
				return
			}
			nextAliases := cloneNodeSet(aliases)
			nextAliases[node.Alias] = true
			clone := cloneYAMLNode(node.Alias)
			resolve(clone, path, nextAliases)
			*node = *clone
			return
		}
		if node.Kind == yaml.SequenceNode {
			for index, child := range node.Content {
				resolve(child, fmt.Sprintf("%s[%d]", path, index), aliases)
			}
			return
		}
		if node.Kind != yaml.MappingNode {
			return
		}

		explicit := make(map[string]struct{})
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			childPath := key.Value
			if path != "" {
				childPath = path + "." + key.Value
			}
			resolve(value, childPath, aliases)
			if key.Tag == "!!merge" || key.Value == "<<" {
				continue
			}
			if _, duplicate := explicit[key.Value]; duplicate {
				fieldErrors = append(fieldErrors, yamlFieldError(file, childPath, key, "field is declared more than once"))
			}
			explicit[key.Value] = struct{}{}
		}

		mergedKeys := make(map[string]struct{})
		mergedContent := make([]*yaml.Node, 0)
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, source := node.Content[index], node.Content[index+1]
			if key.Tag != "!!merge" && key.Value != "<<" {
				continue
			}
			sources := []*yaml.Node{source}
			if source.Kind == yaml.SequenceNode {
				sources = source.Content
			}
			for _, mapping := range sources {
				if mapping.Kind != yaml.MappingNode {
					fieldErrors = append(fieldErrors, yamlFieldError(file, path, mapping, "YAML merge source must be a mapping or list of mappings"))
					continue
				}
				for sourceIndex := 0; sourceIndex+1 < len(mapping.Content); sourceIndex += 2 {
					mergedKey, mergedValue := mapping.Content[sourceIndex], mapping.Content[sourceIndex+1]
					if _, overridden := explicit[mergedKey.Value]; overridden {
						continue
					}
					if _, alreadyMerged := mergedKeys[mergedKey.Value]; alreadyMerged {
						continue
					}
					mergedKeys[mergedKey.Value] = struct{}{}
					mergedContent = append(mergedContent, cloneYAMLNode(mergedKey), cloneYAMLNode(mergedValue))
				}
			}
		}

		explicitContent := make([]*yaml.Node, 0, len(node.Content))
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]
			if key.Tag == "!!merge" || key.Value == "<<" {
				continue
			}
			explicitContent = append(explicitContent, key, node.Content[index+1])
		}
		node.Content = append(mergedContent, explicitContent...)
	}
	resolve(root, "", map[*yaml.Node]bool{})
	return fieldErrors
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	clone := *node
	clone.Alias = nil
	clone.Content = make([]*yaml.Node, len(node.Content))
	for index, child := range node.Content {
		clone.Content[index] = cloneYAMLNode(child)
	}
	return &clone
}

func cloneNodeSet(source map[*yaml.Node]bool) map[*yaml.Node]bool {
	clone := make(map[*yaml.Node]bool, len(source))
	for node, value := range source {
		clone[node] = value
	}
	return clone
}

func yamlFieldError(file, path string, node *yaml.Node, message string) FieldError {
	fieldError := FieldError{File: file, FieldPath: path, Message: message}
	if node != nil {
		fieldError.Line, fieldError.Column = node.Line, node.Column
	}
	return fieldError
}
