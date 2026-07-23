package parser

import (
	"bufio"
	"fmt"
	"path/filepath"
	"strings"
)

func (p *FileParser) interpolationEnvironment(composePath, explicitEnvFile string, processEnv map[string]string) (map[string]string, error) {
	path := explicitEnvFile
	required := explicitEnvFile != ""
	if path == "" {
		path = filepath.Join(filepath.Dir(composePath), ".env")
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(composePath), path)
	}

	values := make(map[string]string)
	data, err := p.readFile(path)
	if err != nil {
		if !required && isNotExist(err) {
			return cloneMap(processEnv), nil
		}
		return nil, fmt.Errorf("read environment file %q: %w", path, err)
	}
	fileValues, fieldErrors := parseEnvData(data, path, processEnv)
	if len(fieldErrors) > 0 {
		return nil, &ValidationError{Errors: fieldErrors}
	}
	for key, value := range fileValues {
		values[key] = value
	}
	for key, value := range processEnv {
		values[key] = value
	}
	return values, nil
}

func parseEnvData(data []byte, file string, lookup map[string]string) (map[string]string, []FieldError) {
	values := make(map[string]string)
	var fieldErrors []FieldError
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, raw, hasValue := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !validVariableName(key) {
			fieldErrors = append(fieldErrors, FieldError{File: file, FieldPath: key, Line: lineNumber, Column: 1, Message: "invalid environment variable name"})
			continue
		}
		if !hasValue {
			if value, ok := lookup[key]; ok {
				values[key] = value
			}
			continue
		}

		value, err := parseEnvValue(strings.TrimSpace(raw), mergeMaps(lookup, values))
		if err != nil {
			fieldErrors = append(fieldErrors, FieldError{File: file, FieldPath: key, Line: lineNumber, Column: 1, Message: err.Error()})
			continue
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		fieldErrors = append(fieldErrors, FieldError{File: file, Message: fmt.Sprintf("read environment data: %v", err)})
	}
	return values, fieldErrors
}

func parseEnvValue(raw string, environment map[string]string) (string, error) {
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1], nil
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		raw = raw[1 : len(raw)-1]
		raw = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\"`, `"`, `\\`, `\`).Replace(raw)
		return interpolateString(raw, environment)
	}
	if index := inlineCommentIndex(raw); index >= 0 {
		raw = strings.TrimSpace(raw[:index])
	}
	return interpolateString(raw, environment)
}

func inlineCommentIndex(value string) int {
	for index := 1; index < len(value); index++ {
		if value[index] == '#' && (value[index-1] == ' ' || value[index-1] == '\t') {
			return index
		}
	}
	return -1
}

func mergeMaps(lower, upper map[string]string) map[string]string {
	merged := cloneMap(lower)
	for key, value := range upper {
		merged[key] = value
	}
	return merged
}
