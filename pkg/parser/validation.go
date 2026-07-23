package parser

import (
	"fmt"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) validateReferences(project *ir.ComposeProject) {
	services := make(map[string]struct{}, len(project.Services))
	volumes := make(map[string]struct{}, len(project.Volumes))
	configs := make(map[string]struct{}, len(project.Configs))
	secrets := make(map[string]struct{}, len(project.Secrets))
	for _, service := range project.Services {
		services[service.Name] = struct{}{}
	}
	for _, volume := range project.Volumes {
		volumes[volume.Name] = struct{}{}
	}
	for _, config := range project.Configs {
		configs[config.Name] = struct{}{}
	}
	for _, secret := range project.Secrets {
		secrets[secret.Name] = struct{}{}
	}

	for _, service := range project.Services {
		for _, dependency := range service.Dependencies {
			if _, exists := services[dependency.Service]; !exists {
				b.addError(dependency.Source.Path, sourceNodeFromRef(dependency.Source), fmt.Sprintf("dependency service %q is not defined or was skipped", dependency.Service))
			}
		}
		for _, mount := range service.Mounts {
			if mount.Kind == ir.VolumePersistent && mount.VolumeName != "" {
				if _, exists := volumes[mount.VolumeName]; !exists {
					b.addError(mount.Source.Path, sourceNodeFromRef(mount.Source), fmt.Sprintf("named volume %q is not declared at the project level", mount.VolumeName))
				}
			}
		}
		for _, mount := range service.ConfigMounts {
			if _, exists := configs[mount.Name]; !exists {
				b.addError(mount.Source.Path, sourceNodeFromRef(mount.Source), fmt.Sprintf("config %q is not defined or was skipped", mount.Name))
			}
		}
		for _, mount := range service.SecretMounts {
			if _, exists := secrets[mount.Name]; !exists {
				b.addError(mount.Source.Path, sourceNodeFromRef(mount.Source), fmt.Sprintf("secret %q is not defined or was skipped", mount.Name))
			}
		}
	}
	b.warnDependencyCycles(project)
}

func (b *projectBuilder) warnDependencyCycles(project *ir.ComposeProject) {
	adjacency := make(map[string][]string, len(project.Services))
	for _, service := range project.Services {
		for _, dependency := range service.Dependencies {
			adjacency[service.Name] = append(adjacency[service.Name], dependency.Service)
		}
	}
	state := make(map[string]uint8, len(project.Services))
	stack := make([]string, 0, len(project.Services))
	warned := make(map[string]struct{})
	var visit func(string)
	visit = func(service string) {
		state[service] = 1
		stack = append(stack, service)
		for _, dependency := range adjacency[service] {
			if state[dependency] == 0 {
				visit(dependency)
				continue
			}
			if state[dependency] != 1 {
				continue
			}
			start := 0
			for index, item := range stack {
				if item == dependency {
					start = index
					break
				}
			}
			cycle := append(append([]string{}, stack[start:]...), dependency)
			key := strings.Join(cycle, "->")
			if _, exists := warned[key]; exists {
				continue
			}
			warned[key] = struct{}{}
			b.warn("COMPOSE_DEPENDENCY_CYCLE", "services."+service+".depends_on", nil, "dependency cycle detected: "+strings.Join(cycle, " -> "), "Init-container ordering will be disabled for this cycle; ensure applications retry dependencies.")
		}
		stack = stack[:len(stack)-1]
		state[service] = 2
	}
	for _, service := range project.Services {
		if state[service.Name] == 0 {
			visit(service.Name)
		}
	}
}

func sourceNodeFromRef(ref ir.SourceRef) *yaml.Node {
	return &yaml.Node{Line: ref.Line, Column: ref.Column}
}
