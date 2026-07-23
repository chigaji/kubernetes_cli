package parser

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func mappingValue(node *yaml.Node, key string) (*yaml.Node, bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, false
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1], true
		}
	}
	return nil, false
}

func mappingKeyNode(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index]
		}
	}
	return nil
}

func scalarString(node *yaml.Node) (string, bool) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
		return "", false
	}
	return node.Value, true
}

func scalarBool(node *yaml.Node) (bool, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return false, fmt.Errorf("expected a boolean")
	}
	return strconv.ParseBool(node.Value)
}

func scalarInt32(node *yaml.Node) (int32, error) {
	if node == nil || node.Kind != yaml.ScalarNode {
		return 0, fmt.Errorf("expected an integer")
	}
	value, err := strconv.ParseInt(node.Value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("expected a 32-bit integer")
	}
	return int32(value), nil
}

func stringList(node *yaml.Node) ([]string, error) {
	if node == nil || node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind == yaml.ScalarNode {
		return []string{node.Value}, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("expected a string or list of strings")
	}
	values := make([]string, 0, len(node.Content))
	for _, child := range node.Content {
		if child.Kind != yaml.ScalarNode || child.Tag == "!!null" {
			return nil, fmt.Errorf("expected a list of strings")
		}
		values = append(values, child.Value)
	}
	return values, nil
}

func stringMap(node *yaml.Node) (map[string]string, error) {
	if node == nil || node.Tag == "!!null" {
		return map[string]string{}, nil
	}
	result := make(map[string]string)
	if node.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(node.Content); index += 2 {
			key, value := node.Content[index], node.Content[index+1]
			if key.Kind != yaml.ScalarNode || value.Kind != yaml.ScalarNode || value.Tag == "!!null" {
				return nil, fmt.Errorf("expected string label keys and values")
			}
			result[key.Value] = value.Value
		}
		return result, nil
	}
	if node.Kind == yaml.SequenceNode {
		for _, child := range node.Content {
			if child.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("expected labels in key=value form")
			}
			key, value, ok := strings.Cut(child.Value, "=")
			if !ok || strings.TrimSpace(key) == "" {
				return nil, fmt.Errorf("invalid label %q: expected key=value", child.Value)
			}
			result[strings.TrimSpace(key)] = value
		}
		return result, nil
	}
	return nil, fmt.Errorf("expected a label mapping or list")
}

func sourceRef(file, path string, node *yaml.Node) irSourceRef {
	ref := irSourceRef{File: file, Path: path}
	if node != nil {
		ref.Line = node.Line
		ref.Column = node.Column
	}
	return ref
}

// irSourceRef avoids importing ir throughout low-level YAML helpers.
type irSourceRef struct {
	File   string
	Path   string
	Line   int
	Column int
}
