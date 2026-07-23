// Package parser converts a Compose Specification document into the stable IR.
package parser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

// Options controls resolution and validation of one Compose project.
type Options struct {
	ProjectName string
	EnvFile     string
	ProcessEnv  map[string]string
}

// Result contains a validated project and non-fatal diagnostics.
type Result struct {
	Project     *ir.ComposeProject
	Diagnostics []diagnostic.Diagnostic
}

// Parser converts one Compose Specification file into the stable IR.
type Parser interface {
	Parse(ctx context.Context, path string, opts Options) (*Result, error)
}

// FieldError identifies one invalid field without exposing adjacent values.
type FieldError struct {
	File      string
	FieldPath string
	Line      int
	Column    int
	Message   string
}

func (e FieldError) Error() string {
	location := e.File
	if e.Line > 0 {
		location = fmt.Sprintf("%s:%d:%d", location, e.Line, e.Column)
	}
	if e.FieldPath != "" {
		return fmt.Sprintf("%s: %s: %s", location, e.FieldPath, e.Message)
	}
	return fmt.Sprintf("%s: %s", location, e.Message)
}

// ValidationError contains every field error found during one parse pass.
type ValidationError struct {
	Errors []FieldError
}

func (e *ValidationError) Error() string {
	if len(e.Errors) == 0 {
		return "compose validation failed"
	}
	if len(e.Errors) == 1 {
		return e.Errors[0].Error()
	}
	return fmt.Sprintf("compose validation failed with %d field errors: %s", len(e.Errors), e.Errors[0].Error())
}

// Unwrap exposes individual field errors to errors.Is/errors.As traversal.
func (e *ValidationError) Unwrap() []error {
	errs := make([]error, len(e.Errors))
	for i := range e.Errors {
		errs[i] = e.Errors[i]
	}
	return errs
}

// FileParser reads Compose projects from an injected filesystem boundary.
type FileParser struct {
	readFile func(string) ([]byte, error)
}

// New creates a filesystem-backed Compose parser.
func New() *FileParser {
	return &FileParser{readFile: os.ReadFile}
}

// Parse reads, interpolates, validates, and normalizes a Compose document.
func (p *FileParser) Parse(ctx context.Context, path string, opts Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		return nil, &ValidationError{Errors: []FieldError{{File: path, Message: "compose file path must not be empty"}}}
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve compose path %q: %w", path, err)
	}
	data, err := p.readFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("read compose file %q: %w", absPath, err)
	}

	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("parse compose YAML %q: %w", absPath, err)
	}
	root, err := documentRoot(&document, absPath)
	if err != nil {
		return nil, err
	}
	if fieldErrors := normalizeYAMLNode(root, absPath); len(fieldErrors) > 0 {
		return nil, &ValidationError{Errors: fieldErrors}
	}

	processEnv := opts.ProcessEnv
	if processEnv == nil {
		processEnv = currentEnvironment()
	} else {
		processEnv = cloneMap(processEnv)
	}
	interpolationEnv, err := p.interpolationEnvironment(absPath, opts.EnvFile, processEnv)
	if err != nil {
		return nil, err
	}
	if fieldErrors := interpolateNode(root, interpolationEnv, absPath); len(fieldErrors) > 0 {
		return nil, &ValidationError{Errors: fieldErrors}
	}

	builder := projectBuilder{
		file:        absPath,
		dir:         filepath.Dir(absPath),
		readFile:    p.readFile,
		processEnv:  processEnv,
		diagnostics: make([]diagnostic.Diagnostic, 0),
	}
	project := builder.build(root, opts.ProjectName)
	if len(builder.fieldErrors) > 0 {
		return nil, &ValidationError{Errors: builder.fieldErrors}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sort.SliceStable(builder.diagnostics, func(i, j int) bool {
		a, b := builder.diagnostics[i], builder.diagnostics[j]
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.FieldPath < b.FieldPath
	})
	return &Result{Project: project, Diagnostics: builder.diagnostics}, nil
}

func documentRoot(document *yaml.Node, file string) (*yaml.Node, error) {
	if document == nil || len(document.Content) == 0 {
		return nil, &ValidationError{Errors: []FieldError{{File: file, Message: "compose document is empty"}}}
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, &ValidationError{Errors: []FieldError{{File: file, Line: root.Line, Column: root.Column, Message: "compose document must be a mapping"}}}
	}
	return root, nil
}

func currentEnvironment() map[string]string {
	values := make(map[string]string)
	for _, item := range os.Environ() {
		key, value, ok := strings.Cut(item, "=")
		if ok {
			values[key] = value
		}
	}
	return values
}

func cloneMap(source map[string]string) map[string]string {
	clone := make(map[string]string, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

func isNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
