package parser

import (
	"fmt"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

func interpolateNode(node *yaml.Node, environment map[string]string, file string) []FieldError {
	var fieldErrors []FieldError
	var walk func(*yaml.Node, string)
	walk = func(current *yaml.Node, path string) {
		if current.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(current.Content); i += 2 {
				key, value := current.Content[i], current.Content[i+1]
				childPath := key.Value
				if path != "" {
					childPath = path + "." + key.Value
				}
				walk(value, childPath)
			}
			return
		}
		if current.Kind == yaml.SequenceNode {
			for i, child := range current.Content {
				walk(child, fmt.Sprintf("%s[%d]", path, i))
			}
			return
		}
		if current.Kind != yaml.ScalarNode || current.Tag != "!!str" || current.Style == yaml.SingleQuotedStyle {
			return
		}

		value, err := interpolateString(current.Value, environment)
		if err != nil {
			fieldErrors = append(fieldErrors, FieldError{
				File: file, FieldPath: path, Line: current.Line, Column: current.Column, Message: err.Error(),
			})
			return
		}
		current.Value = value
	}
	walk(node, "")
	return fieldErrors
}

func interpolateString(input string, environment map[string]string) (string, error) {
	var output strings.Builder
	for index := 0; index < len(input); {
		if input[index] != '$' {
			output.WriteByte(input[index])
			index++
			continue
		}
		if index+1 >= len(input) {
			output.WriteByte('$')
			index++
			continue
		}
		if input[index+1] == '$' {
			output.WriteByte('$')
			index += 2
			continue
		}
		if input[index+1] == '{' {
			end := strings.IndexByte(input[index+2:], '}')
			if end < 0 {
				return "", fmt.Errorf("unterminated variable interpolation")
			}
			end += index + 2
			expression := input[index+2 : end]
			value, err := expandExpression(expression, environment)
			if err != nil {
				return "", err
			}
			output.WriteString(value)
			index = end + 1
			continue
		}

		end := index + 1
		for end < len(input) && isVariableCharacter(rune(input[end]), end == index+1) {
			end++
		}
		if end == index+1 {
			output.WriteByte('$')
			index++
			continue
		}
		output.WriteString(environment[input[index+1:end]])
		index = end
	}
	return output.String(), nil
}

func expandExpression(expression string, environment map[string]string) (string, error) {
	name, operator, operand := splitExpression(expression)
	if !validVariableName(name) {
		return "", fmt.Errorf("invalid variable expression %q", expression)
	}
	value, set := environment[name]
	nonEmpty := set && value != ""

	switch operator {
	case "":
		return value, nil
	case ":-":
		if nonEmpty {
			return value, nil
		}
		return interpolateString(operand, environment)
	case "-":
		if set {
			return value, nil
		}
		return interpolateString(operand, environment)
	case ":?":
		if nonEmpty {
			return value, nil
		}
		return "", requiredVariableError(name, operand)
	case "?":
		if set {
			return value, nil
		}
		return "", requiredVariableError(name, operand)
	case ":+":
		if nonEmpty {
			return interpolateString(operand, environment)
		}
		return "", nil
	case "+":
		if set {
			return interpolateString(operand, environment)
		}
		return "", nil
	default:
		return "", fmt.Errorf("unsupported variable expression %q", expression)
	}
}

func splitExpression(expression string) (name, operator, operand string) {
	for _, candidate := range []string{":-", ":?", ":+", "-", "?", "+"} {
		if index := strings.Index(expression, candidate); index >= 0 {
			return expression[:index], candidate, expression[index+len(candidate):]
		}
	}
	return expression, "", ""
}

func requiredVariableError(name, message string) error {
	if message == "" {
		message = "variable is required"
	}
	return fmt.Errorf("required variable %s is unset or empty: %s", name, message)
}

func validVariableName(name string) bool {
	if name == "" {
		return false
	}
	for index, char := range name {
		if !isVariableCharacter(char, index == 0) {
			return false
		}
	}
	return true
}

func isVariableCharacter(char rune, first bool) bool {
	if char == '_' || unicode.IsLetter(char) {
		return true
	}
	return !first && unicode.IsDigit(char)
}
