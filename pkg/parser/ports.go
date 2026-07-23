package parser

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) parsePorts(path string, serviceNode *yaml.Node) []ir.Port {
	var ports []ir.Port
	if node, ok := mappingValue(serviceNode, "ports"); ok {
		if node.Kind != yaml.SequenceNode {
			b.addError(path+".ports", node, "must be a list")
		} else {
			for index, item := range node.Content {
				fieldPath := fmt.Sprintf("%s.ports[%d]", path, index)
				port, valid := b.parsePort(fieldPath, item)
				if valid {
					ports = append(ports, port)
				}
			}
		}
	}
	if node, ok := mappingValue(serviceNode, "expose"); ok {
		if node.Kind != yaml.SequenceNode {
			b.addError(path+".expose", node, "must be a list")
		} else {
			for index, item := range node.Content {
				fieldPath := fmt.Sprintf("%s.expose[%d]", path, index)
				port, valid := b.parseExpose(fieldPath, item)
				if valid && !containsPort(ports, port.ContainerPort, port.Protocol) {
					ports = append(ports, port)
				}
			}
		}
	}
	return ports
}

func (b *projectBuilder) parsePort(path string, node *yaml.Node) (ir.Port, bool) {
	if node.Kind == yaml.MappingNode {
		return b.parseLongPort(path, node)
	}
	value, valid := scalarString(node)
	if !valid {
		b.addError(path, node, "port must be a string, integer, or mapping")
		return ir.Port{}, false
	}
	return b.parseShortPort(path, node, value, false)
}

func (b *projectBuilder) parseExpose(path string, node *yaml.Node) (ir.Port, bool) {
	value, valid := scalarString(node)
	if !valid {
		b.addError(path, node, "exposed port must be a string or integer")
		return ir.Port{}, false
	}
	return b.parseShortPort(path, node, value, true)
}

func (b *projectBuilder) parseShortPort(path string, node *yaml.Node, value string, internal bool) (ir.Port, bool) {
	protocol := ir.ProtocolTCP
	address := value
	if before, after, found := strings.Cut(value, "/"); found {
		address = before
		parsed, ok := parseProtocol(after)
		if !ok {
			b.addError(path, node, fmt.Sprintf("unsupported port protocol %q", after))
			return ir.Port{}, false
		}
		protocol = parsed
	}
	if strings.Contains(address, "-") {
		b.warn("COMPOSE_PORT_RANGE_UNSUPPORTED", path, node, "port ranges are not expanded in v1 and were skipped", "Declare each required port separately.")
		return ir.Port{}, false
	}
	parts := strings.Split(address, ":")
	var targetText, publishedText, hostIP string
	switch len(parts) {
	case 1:
		targetText = parts[0]
	case 2:
		publishedText, targetText = parts[0], parts[1]
	default:
		hostIP = strings.Join(parts[:len(parts)-2], ":")
		publishedText, targetText = parts[len(parts)-2], parts[len(parts)-1]
		hostIP = strings.Trim(hostIP, "[]")
	}
	target, err := parsePortNumber(targetText)
	if err != nil {
		b.addError(path, node, "invalid container port: "+err.Error())
		return ir.Port{}, false
	}
	port := ir.Port{ContainerPort: target, HostIP: hostIP, Protocol: protocol, InternalOnly: internal, Source: b.ref(path, node)}
	if publishedText != "" {
		published, publishedErr := parsePortNumber(publishedText)
		if publishedErr != nil {
			b.addError(path, node, "invalid published port: "+publishedErr.Error())
			return ir.Port{}, false
		}
		port.PublishedPort = &published
	}
	if hostIP != "" || port.PublishedPort != nil {
		b.warn("COMPOSE_HOST_PORT_PARTIAL", path, node, "Compose host binding is not reproduced automatically; only the container-facing Service port is retained", "Use an explicit service-type or ingress label for external access.")
	}
	return port, true
}

func (b *projectBuilder) parseLongPort(path string, node *yaml.Node) (ir.Port, bool) {
	targetNode, ok := mappingValue(node, "target")
	if !ok {
		b.addError(path+".target", node, "required field is missing")
		return ir.Port{}, false
	}
	target, err := parsePortNumber(targetNode.Value)
	if err != nil {
		b.addError(path+".target", targetNode, err.Error())
		return ir.Port{}, false
	}
	port := ir.Port{ContainerPort: target, Protocol: ir.ProtocolTCP, Source: b.ref(path, node)}
	if publishedNode, found := mappingValue(node, "published"); found && publishedNode.Tag != "!!null" {
		published, publishedErr := parsePortNumber(publishedNode.Value)
		if publishedErr != nil {
			b.addError(path+".published", publishedNode, publishedErr.Error())
			return ir.Port{}, false
		}
		port.PublishedPort = &published
		b.warn("COMPOSE_HOST_PORT_PARTIAL", path+".published", publishedNode, "published host port is not reproduced automatically", "Use an explicit service-type or ingress label for external access.")
	}
	if hostNode, found := mappingValue(node, "host_ip"); found {
		port.HostIP = hostNode.Value
		b.warn("COMPOSE_HOST_IP_UNSUPPORTED", path+".host_ip", hostNode, "host IP binding was skipped", "Configure external routing explicitly.")
	}
	if protocolNode, found := mappingValue(node, "protocol"); found {
		protocol, supported := parseProtocol(protocolNode.Value)
		if !supported {
			b.addError(path+".protocol", protocolNode, fmt.Sprintf("unsupported protocol %q", protocolNode.Value))
			return ir.Port{}, false
		}
		port.Protocol = protocol
	}
	if nameNode, found := mappingValue(node, "name"); found {
		port.Name = nameNode.Value
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index]
		switch key.Value {
		case "target", "published", "host_ip", "protocol", "name":
		default:
			b.warn("COMPOSE_PORT_FIELD_PARTIAL", path+"."+key.Value, key, "port option was skipped", "Configure the generated Kubernetes Service manually if required.")
		}
	}
	return port, true
}

func parsePortNumber(value string) (int32, error) {
	port, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("expected a port between 1 and 65535")
	}
	return int32(port), nil
}

func parseProtocol(value string) (ir.Protocol, bool) {
	switch strings.ToLower(value) {
	case "tcp", "":
		return ir.ProtocolTCP, true
	case "udp":
		return ir.ProtocolUDP, true
	case "sctp":
		return ir.ProtocolSCTP, true
	default:
		return "", false
	}
}

func containsPort(ports []ir.Port, target int32, protocol ir.Protocol) bool {
	for _, port := range ports {
		if port.ContainerPort == target && port.Protocol == protocol {
			return true
		}
	}
	return false
}
