package parser

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"gopkg.in/yaml.v3"
)

func (b *projectBuilder) buildService(name string, node *yaml.Node) *ir.Service {
	path := "services." + name
	b.inspectServiceFields(path, node)
	service := &ir.Service{
		Name:     name,
		Replicas: 1,
		Workload: ir.WorkloadAuto,
		Labels:   map[string]string{},
		Exposure: ir.Exposure{ServiceType: ir.ServiceClusterIP},
		Source:   b.ref(path, node),
	}

	if labelsNode, ok := mappingValue(node, "labels"); ok {
		labels, err := stringMap(labelsNode)
		if err != nil {
			b.addError(path+".labels", labelsNode, err.Error())
		} else {
			service.Labels = labels
		}
	}
	b.applyDirectiveLabels(service, path)

	if imageNode, ok := mappingValue(node, "image"); ok {
		image, valid := scalarString(imageNode)
		if !valid || strings.TrimSpace(image) == "" {
			b.addError(path+".image", imageNode, "image must be a non-empty string")
		} else {
			service.Image = strings.TrimSpace(image)
		}
	}
	if service.Image == "" {
		if buildNode, hasBuild := mappingValue(node, "build"); hasBuild {
			b.warn("COMPOSE_SERVICE_SKIPPED", path, buildNode, "service has build configuration but no deployable image and will be skipped", "Build and publish the image, then set services."+name+".image.")
			return nil
		}
		b.addError(path+".image", node, "service must specify an image")
	}

	service.Command = b.parseCommand(path+".entrypoint", valueOrNil(node, "entrypoint"))
	service.Args = b.parseCommand(path+".command", valueOrNil(node, "command"))
	if workNode, ok := mappingValue(node, "working_dir"); ok {
		if value, valid := scalarString(workNode); valid {
			service.WorkingDirectory = value
		} else {
			b.addError(path+".working_dir", workNode, "must be a string")
		}
	}
	b.parseDeploy(service, path, valueOrNil(node, "deploy"))
	service.Ports = b.parsePorts(path, node)
	service.Mounts = b.parseMounts(path, valueOrNil(node, "volumes"))
	service.ConfigMounts = b.parseFileMounts(path+".configs", valueOrNil(node, "configs"))
	service.SecretMounts = b.parseFileMounts(path+".secrets", valueOrNil(node, "secrets"))
	service.Dependencies = b.parseDependencies(path, valueOrNil(node, "depends_on"))
	service.HealthCheck = b.parseHealthCheck(path, valueOrNil(node, "healthcheck"))
	service.Environment = b.parseServiceEnvironment(path, node, service.Labels)
	b.parseSecurityAndRuntime(service, path, node)

	return service
}

func (b *projectBuilder) inspectServiceFields(path string, node *yaml.Node) {
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index]
		fieldPath := path + "." + key.Value
		if strings.HasPrefix(key.Value, "x-") {
			continue
		}
		if _, unsupported := unsupportedServiceFields[key.Value]; unsupported {
			b.warn("COMPOSE_FIELD_UNSUPPORTED", fieldPath, key, "Compose field has no supported Kubernetes equivalent and was skipped", "Translate this behavior manually if it is required.")
			continue
		}
		if _, supported := supportedServiceFields[key.Value]; !supported {
			b.warn("COMPOSE_FIELD_UNKNOWN", fieldPath, key, "unknown service field was skipped", "Check the Compose Specification and translate this behavior manually.")
		}
	}
}

func (b *projectBuilder) applyDirectiveLabels(service *ir.Service, path string) {
	labels := service.Labels
	if value, ok := labels["kubernetes-cli.io/workload"]; ok {
		service.WorkloadExplicit = true
		switch strings.ToLower(value) {
		case string(ir.WorkloadStateful):
			service.Workload = ir.WorkloadStateful
		case string(ir.WorkloadStateless):
			service.Workload = ir.WorkloadStateless
		default:
			b.addError(path+".labels[kubernetes-cli.io/workload]", nil, "must be stateful or stateless")
		}
	}
	if value, ok := labels["kubernetes-cli.io/allow-stateful-scale"]; ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			b.addError(path+".labels[kubernetes-cli.io/allow-stateful-scale]", nil, "must be true or false")
		} else {
			service.AllowStatefulScale = parsed
		}
	}
	for _, directive := range []struct {
		key    string
		target **int64
	}{
		{key: "kubernetes-cli.io/run-as-user", target: &service.Security.RunAsUser},
		{key: "kubernetes-cli.io/run-as-group", target: &service.Security.RunAsGroup},
		{key: "kubernetes-cli.io/fs-group", target: &service.Security.FSGroup},
	} {
		if value, ok := labels[directive.key]; ok {
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil || parsed < 0 {
				b.addError(path+".labels["+directive.key+"]", nil, "must be a non-negative integer")
			} else {
				*directive.target = &parsed
			}
		}
	}
	if value, ok := labels["kubernetes-cli.io/fs-group-change-policy"]; ok {
		if value != "OnRootMismatch" && value != "Always" {
			b.addError(path+".labels[kubernetes-cli.io/fs-group-change-policy]", nil, "must be OnRootMismatch or Always")
		} else {
			service.Security.FSGroupChangePolicy = value
		}
	}
	if value, ok := labels["kubernetes-cli.io/expose"]; ok {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			b.addError(path+".labels[kubernetes-cli.io/expose]", nil, "must be true or false")
		} else {
			service.Exposure.Ingress = parsed
		}
	}
	if value, ok := labels["kubernetes-cli.io/service-type"]; ok {
		switch strings.ToLower(value) {
		case "clusterip":
			service.Exposure.ServiceType = ir.ServiceClusterIP
		case "nodeport":
			service.Exposure.ServiceType = ir.ServiceNodePort
		case "loadbalancer":
			service.Exposure.ServiceType = ir.ServiceLoadBalancer
		default:
			b.addError(path+".labels[kubernetes-cli.io/service-type]", nil, "must be ClusterIP, NodePort, or LoadBalancer")
		}
	}
	service.Exposure.IngressPort = labels["kubernetes-cli.io/ingress-port"]
	service.Exposure.Host = labels["kubernetes-cli.io/host"]
	service.Exposure.TLSSecret = labels["kubernetes-cli.io/tls-secret"]
}

func (b *projectBuilder) parseCommand(path string, node *yaml.Node) []string {
	if node == nil || node.Tag == "!!null" {
		return nil
	}
	if node.Kind == yaml.ScalarNode {
		b.warn("COMPOSE_SHELL_FORM_PARTIAL", path, node, "shell-form command is represented through /bin/sh -c and may differ from image-specific Docker behavior", "Use list form for exact argument boundaries.")
		return []string{"/bin/sh", "-c", node.Value}
	}
	values, err := stringList(node)
	if err != nil {
		b.addError(path, node, err.Error())
		return nil
	}
	return values
}

func (b *projectBuilder) parseDeploy(service *ir.Service, path string, node *yaml.Node) {
	if node == nil || node.Tag == "!!null" {
		return
	}
	if node.Kind != yaml.MappingNode {
		b.addError(path+".deploy", node, "must be a mapping")
		return
	}
	if replicasNode, ok := mappingValue(node, "replicas"); ok {
		replicas, err := scalarInt32(replicasNode)
		if err != nil || replicas < 0 {
			b.addError(path+".deploy.replicas", replicasNode, "must be a non-negative integer")
		} else {
			service.Replicas, service.ReplicasExplicit = replicas, true
		}
	}
	if resourcesNode, ok := mappingValue(node, "resources"); ok {
		b.parseResources(&service.Resources, path+".deploy.resources", resourcesNode)
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index]
		if key.Value != "replicas" && key.Value != "resources" {
			b.warn("COMPOSE_DEPLOY_FIELD_UNSUPPORTED", path+".deploy."+key.Value, key, "Docker Swarm deployment policy was skipped", "Configure the equivalent Kubernetes controller policy manually.")
		}
	}
}

func (b *projectBuilder) parseResources(target *ir.ResourceRequirements, path string, node *yaml.Node) {
	if node.Kind != yaml.MappingNode {
		b.addError(path, node, "must be a mapping")
		return
	}
	for _, section := range []struct {
		name   string
		cpu    *string
		memory *string
	}{
		{name: "reservations", cpu: &target.CPURequest, memory: &target.MemoryRequest},
		{name: "limits", cpu: &target.CPULimit, memory: &target.MemoryLimit},
	} {
		sectionNode, ok := mappingValue(node, section.name)
		if !ok {
			continue
		}
		if sectionNode.Kind != yaml.MappingNode {
			b.addError(path+"."+section.name, sectionNode, "must be a mapping")
			continue
		}
		if cpuNode, found := mappingValue(sectionNode, "cpus"); found {
			if value, valid := scalarString(cpuNode); valid {
				*section.cpu = value
			} else {
				b.addError(path+"."+section.name+".cpus", cpuNode, "must be a string or number")
			}
		}
		if memoryNode, found := mappingValue(sectionNode, "memory"); found {
			if value, valid := scalarString(memoryNode); valid {
				*section.memory = value
			} else {
				b.addError(path+"."+section.name+".memory", memoryNode, "must be a string")
			}
		}
		for index := 0; index+1 < len(sectionNode.Content); index += 2 {
			key := sectionNode.Content[index]
			if key.Value != "cpus" && key.Value != "memory" {
				b.warn("COMPOSE_RESOURCE_UNSUPPORTED", path+"."+section.name+"."+key.Value, key, "non-CPU/memory resource was skipped", "Configure the Kubernetes resource explicitly.")
			}
		}
	}
}

func (b *projectBuilder) parseSecurityAndRuntime(service *ir.Service, path string, node *yaml.Node) {
	if userNode, ok := mappingValue(node, "user"); ok {
		value, valid := scalarString(userNode)
		if !valid {
			b.addError(path+".user", userNode, "must be a numeric UID or UID:GID string")
		} else {
			parts := strings.Split(value, ":")
			uid, err := strconv.ParseInt(parts[0], 10, 64)
			if err != nil || uid < 0 || len(parts) > 2 {
				b.warn("COMPOSE_NAMED_USER_PARTIAL", path+".user", userNode, "named or malformed image user cannot be resolved without inspecting the image", "Use a numeric UID or UID:GID value.")
			} else {
				if service.Security.RunAsUser == nil {
					service.Security.RunAsUser = &uid
				}
				if len(parts) == 2 {
					gid, gidErr := strconv.ParseInt(parts[1], 10, 64)
					if gidErr != nil || gid < 0 {
						b.addError(path+".user", userNode, "GID must be a non-negative integer")
					} else {
						if service.Security.RunAsGroup == nil {
							service.Security.RunAsGroup = &gid
						}
						if service.Security.FSGroup == nil {
							service.Security.FSGroup = &gid
						}
					}
				}
			}
		}
	}
	for _, field := range []struct {
		name   string
		target *bool
	}{
		{name: "read_only", target: &service.ReadOnly},
		{name: "stdin_open", target: &service.Stdin},
		{name: "tty", target: &service.TTY},
	} {
		if valueNode, ok := mappingValue(node, field.name); ok {
			value, err := scalarBool(valueNode)
			if err != nil {
				b.addError(path+"."+field.name, valueNode, err.Error())
			} else {
				*field.target = value
			}
		}
	}
	if service.ReadOnly {
		value := true
		service.Security.ReadOnlyRootFilesystem = &value
	}
	for _, field := range []struct {
		name   string
		target *string
	}{
		{name: "hostname", target: &service.Hostname},
		{name: "restart", target: &service.Restart},
	} {
		if valueNode, ok := mappingValue(node, field.name); ok {
			value, valid := scalarString(valueNode)
			if !valid {
				b.addError(path+"."+field.name, valueNode, "must be a string")
			} else {
				*field.target = value
			}
		}
	}
	if tmpfsNode, ok := mappingValue(node, "tmpfs"); ok {
		for _, target := range b.parseTmpfs(path+".tmpfs", tmpfsNode) {
			service.Mounts = append(service.Mounts, ir.Mount{Kind: ir.VolumeMemory, TargetPath: target, Source: b.ref(path+".tmpfs", tmpfsNode)})
		}
	}
}

func (b *projectBuilder) parseTmpfs(path string, node *yaml.Node) []string {
	values, err := stringList(node)
	if err != nil {
		b.addError(path, node, err.Error())
		return nil
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		target, options, _ := strings.Cut(value, ":")
		if !strings.HasPrefix(target, "/") {
			b.addError(path, node, fmt.Sprintf("tmpfs target %q must be an absolute container path", target))
			continue
		}
		if options != "" {
			b.warn("COMPOSE_TMPFS_OPTIONS_PARTIAL", path, node, "tmpfs mount options were skipped", "Configure emptyDir size limits or mount options manually.")
		}
		result = append(result, target)
	}
	return result
}

func (b *projectBuilder) parseHealthCheck(path string, node *yaml.Node) *ir.HealthCheck {
	if node == nil || node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		b.addError(path+".healthcheck", node, "must be a mapping")
		return nil
	}
	health := &ir.HealthCheck{Interval: 30 * time.Second, Timeout: 30 * time.Second, Retries: 3}
	if disableNode, ok := mappingValue(node, "disable"); ok {
		disabled, err := scalarBool(disableNode)
		if err != nil {
			b.addError(path+".healthcheck.disable", disableNode, err.Error())
		} else {
			health.Disabled = disabled
		}
	}
	if testNode, ok := mappingValue(node, "test"); ok {
		values, err := stringList(testNode)
		if err != nil || len(values) == 0 {
			b.addError(path+".healthcheck.test", testNode, "must be a non-empty string or list")
		} else {
			switch strings.ToUpper(values[0]) {
			case "NONE":
				health.Disabled = true
			case "CMD":
				health.Command = values[1:]
			case "CMD-SHELL":
				health.Command = []string{"/bin/sh", "-c", strings.Join(values[1:], " ")}
			default:
				health.Command = values
			}
		}
	}
	for _, field := range []struct {
		name   string
		target *time.Duration
	}{
		{name: "interval", target: &health.Interval},
		{name: "timeout", target: &health.Timeout},
		{name: "start_period", target: &health.StartPeriod},
	} {
		if durationNode, ok := mappingValue(node, field.name); ok {
			duration, err := time.ParseDuration(durationNode.Value)
			if err != nil || duration < 0 {
				b.addError(path+".healthcheck."+field.name, durationNode, "must be a non-negative duration")
			} else {
				*field.target = duration
			}
		}
	}
	if retriesNode, ok := mappingValue(node, "retries"); ok {
		retries, err := scalarInt32(retriesNode)
		if err != nil || retries < 1 {
			b.addError(path+".healthcheck.retries", retriesNode, "must be a positive integer")
		} else {
			health.Retries = retries
		}
	}
	if startIntervalNode, ok := mappingValue(node, "start_interval"); ok {
		b.warn("COMPOSE_HEALTHCHECK_PARTIAL", path+".healthcheck.start_interval", startIntervalNode, "start_interval has no direct Kubernetes probe equivalent and was skipped", "Adjust probe timing after conversion if needed.")
	}
	return health
}

func valueOrNil(mapping *yaml.Node, key string) *yaml.Node {
	value, _ := mappingValue(mapping, key)
	return value
}
