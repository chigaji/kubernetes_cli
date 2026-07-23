package translator

import (
	"fmt"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	corev1 "k8s.io/api/core/v1"
)

const dependencyWaitImage = "busybox:1.36.1"

func (s *translationState) dependencyInitContainers(service *ir.Service) []corev1.Container {
	cyclic := dependencyCycleServices(s.project)
	if cyclic[service.Name] {
		s.warn("DEPENDENCY_CYCLE_WAIT_SKIPPED", service.Name, service.Source.Path+".depends_on", "dependency waits were disabled because this service participates in a cycle", "Ensure the application retries dependency connections.")
		return nil
	}
	containers := make([]corev1.Container, 0, len(service.Dependencies))
	for _, dependency := range service.Dependencies {
		if !dependency.Required {
			s.warn("DEPENDENCY_OPTIONAL_WAIT_SKIPPED", service.Name, dependency.Source.Path, "optional dependency does not block pod startup", "Use application-level retry behavior for optional dependencies.")
			continue
		}
		port, ok := s.dependencyPort(dependency)
		if !ok {
			s.warn("DEPENDENCY_PORT_UNKNOWN", service.Name, dependency.Source.Path, "dependency wait was skipped because no unambiguous TCP port is available", "Declare exactly one TCP port or configure application retry behavior.")
			continue
		}
		if dependency.Condition == ir.DependencyHealthy {
			s.warn("DEPENDENCY_HEALTH_PARTIAL", service.Name, dependency.Source.Path, "service_healthy is approximated by accepting TCP connections", "Retain application-level health and retry checks.")
		}
		host := s.serviceDNS[dependency.Service]
		containers = append(containers, corev1.Container{
			Name: naming.Join("wait-for", dependency.Service), Image: dependencyWaitImage,
			Command: []string{"sh", "-c", fmt.Sprintf("until nc -z %s %s; do sleep 2; done", host, int32String(port))},
		})
	}
	return containers
}

func (s *translationState) dependencyPort(dependency ir.Dependency) (int32, bool) {
	if dependency.Port != nil {
		return *dependency.Port, true
	}
	for _, service := range s.project.Services {
		if service.Name != dependency.Service {
			continue
		}
		var selected int32
		count := 0
		for _, port := range service.Ports {
			if port.Protocol == ir.ProtocolTCP {
				selected, count = port.ContainerPort, count+1
			}
		}
		return selected, count == 1
	}
	return 0, false
}

func dependencyCycleServices(project *ir.ComposeProject) map[string]bool {
	result := make(map[string]bool)
	adjacency := make(map[string][]string, len(project.Services))
	for _, service := range project.Services {
		for _, dependency := range service.Dependencies {
			adjacency[service.Name] = append(adjacency[service.Name], dependency.Service)
		}
	}
	state := make(map[string]uint8)
	stack := make([]string, 0, len(project.Services))
	var visit func(string)
	visit = func(name string) {
		state[name] = 1
		stack = append(stack, name)
		for _, next := range adjacency[name] {
			if state[next] == 0 {
				visit(next)
			} else if state[next] == 1 {
				for index := len(stack) - 1; index >= 0; index-- {
					result[stack[index]] = true
					if stack[index] == next {
						break
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[name] = 2
	}
	for _, service := range project.Services {
		if state[service.Name] == 0 {
			visit(service.Name)
		}
	}
	return result
}
