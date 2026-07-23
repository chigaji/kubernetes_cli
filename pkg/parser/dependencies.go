package parser

import (
	"fmt"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) parseDependencies(path string, node *yaml.Node) []ir.Dependency {
	if node == nil || node.Tag == "!!null" {
		return nil
	}
	dependencies := make([]ir.Dependency, 0)
	if node.Kind == yaml.SequenceNode {
		for index, item := range node.Content {
			if item.Kind != yaml.ScalarNode || strings.TrimSpace(item.Value) == "" {
				b.addError(fmt.Sprintf("%s.depends_on[%d]", path, index), item, "dependency must be a non-empty service name")
				continue
			}
			dependencies = append(dependencies, ir.Dependency{Service: item.Value, Condition: ir.DependencyStarted, Required: true, Source: b.ref(path+".depends_on", item)})
		}
		return dependencies
	}
	if node.Kind != yaml.MappingNode {
		b.addError(path+".depends_on", node, "must be a list or mapping")
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		nameNode, configNode := node.Content[index], node.Content[index+1]
		dependency := ir.Dependency{Service: nameNode.Value, Condition: ir.DependencyStarted, Required: true, Source: b.ref(path+".depends_on."+nameNode.Value, nameNode)}
		if configNode.Kind == yaml.MappingNode {
			if conditionNode, ok := mappingValue(configNode, "condition"); ok {
				switch conditionNode.Value {
				case "service_started":
					dependency.Condition = ir.DependencyStarted
				case "service_healthy":
					dependency.Condition = ir.DependencyHealthy
				case "service_completed_successfully":
					b.warn("COMPOSE_DEPENDENCY_COMPLETION_UNSUPPORTED", path+".depends_on."+nameNode.Value+".condition", conditionNode, "one-shot service completion cannot be represented by v1 workloads", "Model the dependency as a Kubernetes Job manually.")
				default:
					b.addError(path+".depends_on."+nameNode.Value+".condition", conditionNode, "unsupported dependency condition")
				}
			}
			if requiredNode, ok := mappingValue(configNode, "required"); ok {
				required, err := scalarBool(requiredNode)
				if err != nil {
					b.addError(path+".depends_on."+nameNode.Value+".required", requiredNode, err.Error())
				} else {
					dependency.Required = required
				}
			}
			if _, ok := mappingValue(configNode, "restart"); ok {
				b.warn("COMPOSE_DEPENDENCY_RESTART_UNSUPPORTED", path+".depends_on."+nameNode.Value+".restart", configNode, "dependency-triggered restarts have no Kubernetes equivalent and were skipped", "Use probes and application retry behavior.")
			}
		} else if configNode.Tag != "!!null" {
			b.addError(path+".depends_on."+nameNode.Value, configNode, "dependency options must be a mapping")
			continue
		}
		dependencies = append(dependencies, dependency)
	}
	return dependencies
}
