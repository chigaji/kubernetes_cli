package translator

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/generator"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"github.com/chigaji/kubernetes-cli/pkg/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	kresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *translationState) translateService(ctx context.Context, service *ir.Service) {
	replicas := service.Replicas
	if override, ok := s.options.ReplicaOverrides[service.Name]; ok {
		replicas = override
	}
	stateful, inferred := classifyWorkload(*service)
	if inferred {
		s.warn("WORKLOAD_STATEFUL_INFERRED", service.Name, service.Source.Path, "persistent database-like service was inferred as stateful", "Set kubernetes-cli.io/workload explicitly to confirm the intended controller.")
	}
	if service.WorkloadExplicit && service.Workload == ir.WorkloadStateless && hasPersistentMount(*service) && isKnownStatefulImage(service.Image) {
		s.warn("WORKLOAD_STATEFUL_HEURISTIC_OVERRIDDEN", service.Name, service.Source.Path, "database-like service with persistent storage was explicitly classified as stateless", "Confirm that stable identity is not required.")
	}
	if isKnownStatefulImage(service.Image) && !hasPersistentMount(*service) {
		s.warn("STATEFUL_IMAGE_NO_PERSISTENCE", service.Name, service.Source.Path+".volumes", "database-like image has no persistent volume and may lose data when its pod is replaced", "Add a named volume or explicitly confirm ephemeral operation.")
	}
	if !service.WorkloadExplicit && hasPersistentMount(*service) && !isKnownStatefulImage(service.Image) {
		s.warn("PERSISTENT_WORKLOAD_REVIEW", service.Name, service.Source.Path+".volumes", "service uses persistent storage but remains a Deployment because stable identity cannot be inferred", "Set kubernetes-cli.io/workload=stateful if stable identity is required.")
	}
	if stateful && replicas > 1 && !service.AllowStatefulScale {
		s.addIssue(service.Name, service.Source.Path+".deploy.replicas", "stateful service replicas greater than one require kubernetes-cli.io/allow-stateful-scale=true")
		return
	}
	if !stateful && hasPersistentMount(*service) && replicas > 1 {
		s.addIssue(service.Name, service.Source.Path+".deploy.replicas", "stateless service with persistent ReadWriteOnce storage cannot safely use more than one replica")
		return
	}

	storage, err := s.volumeGenerator.GenerateVolumes(ctx, s.project, *service, generator.VolumeOptions{
		Namespace: s.options.Namespace, WorkloadName: s.serviceNames[service.Name], Stateful: stateful,
		DefaultPVCSize: s.options.DefaultPVCSize, Labels: s.objectLabels(service),
	})
	if err != nil {
		s.addIssue(service.Name, service.Source.Path+".volumes", err.Error())
		return
	}
	s.result.Diagnostics = append(s.result.Diagnostics, storage.Diagnostics...)
	s.appendGenerated(storage.Resources)
	environment := s.translateEnvironment(service)
	serviceDependencies := s.translateServices(service, stateful)
	podSpec := s.podSpec(service, environment, storage)
	podLabels := s.objectLabels(service)
	selector := selectorLabels(s.project.Name, service.Name, s.serviceNames[service.Name])
	for key, value := range selector {
		podLabels[key] = value
	}

	var translated resource.Resource
	var ok bool
	if stateful {
		name := s.serviceNames[service.Name]
		object := &appsv1.StatefulSet{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
			ObjectMeta: objectMeta(name, s.options.Namespace, s.objectLabels(service)),
			Spec: appsv1.StatefulSetSpec{
				ServiceName: naming.Join(name, "headless"), Replicas: &replicas,
				Selector:             &metav1.LabelSelector{MatchLabels: selector},
				Template:             corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: podLabels}, Spec: podSpec},
				VolumeClaimTemplates: storage.ClaimTemplates,
			},
		}
		translated, ok = s.addResource(object, schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "StatefulSet"}, false, orderWorkload, service.Name, service.Source.Path)
	} else {
		object := &appsv1.Deployment{
			TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
			ObjectMeta: objectMeta(s.serviceNames[service.Name], s.options.Namespace, s.objectLabels(service)),
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Selector: &metav1.LabelSelector{MatchLabels: selector},
				Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: podLabels}, Spec: podSpec},
			},
		}
		translated, ok = s.addResource(object, schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, false, orderWorkload, service.Name, service.Source.Path)
	}
	if ok {
		translated.DependsOn = append(translated.DependsOn, environment.resources...)
		for _, storageResource := range storage.Resources {
			translated.DependsOn = append(translated.DependsOn, storageResource.Identity)
		}
		translated.DependsOn = append(translated.DependsOn, serviceDependencies...)
		s.result.Resources[len(s.result.Resources)-1] = translated
	}
	ingress, err := s.ingressGenerator.GenerateIngress(ctx, s.project, *service, generator.IngressOptions{
		Namespace: s.options.Namespace, WorkloadName: s.serviceNames[service.Name], ServiceName: s.serviceDNS[service.Name],
		Domain: s.options.Domain, Labels: s.objectLabels(service),
	})
	if err != nil {
		s.addIssue(service.Name, service.Source.Path+".labels[kubernetes-cli.io/expose]", err.Error())
		return
	}
	s.result.Diagnostics = append(s.result.Diagnostics, ingress.Diagnostics...)
	s.appendGenerated(ingress.Resources)
}

func (s *translationState) podSpec(service *ir.Service, environment environmentRefs, storage *generator.VolumeResult) corev1.PodSpec {
	container := corev1.Container{
		Name: serviceContainerName(service.Name), Image: service.Image,
		Command: append([]string(nil), service.Command...), Args: append([]string(nil), service.Args...),
		WorkingDir: service.WorkingDirectory, Stdin: service.Stdin, TTY: service.TTY,
		SecurityContext: &corev1.SecurityContext{
			RunAsUser: service.Security.RunAsUser, RunAsGroup: service.Security.RunAsGroup,
			ReadOnlyRootFilesystem: service.Security.ReadOnlyRootFilesystem,
		},
	}
	if environment.configMap != "" {
		container.EnvFrom = append(container.EnvFrom, corev1.EnvFromSource{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: environment.configMap}}})
	}
	if environment.secret != "" {
		container.EnvFrom = append(container.EnvFrom, corev1.EnvFromSource{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: environment.secret}}})
	}
	for _, port := range service.Ports {
		container.Ports = append(container.Ports, corev1.ContainerPort{Name: containerPortName(port), ContainerPort: port.ContainerPort, Protocol: corev1.Protocol(port.Protocol)})
	}
	container.Resources = s.resourceRequirements(service)
	container.ReadinessProbe = s.readinessProbe(service)

	volumes, mounts := s.fileVolumes(service)
	volumes = append(volumes, storage.Volumes...)
	mounts = append(mounts, storage.Mounts...)
	container.VolumeMounts = append(container.VolumeMounts, mounts...)
	podSpec := corev1.PodSpec{
		Containers: []corev1.Container{container}, Volumes: volumes,
		InitContainers: s.dependencyInitContainers(service),
	}
	if service.Hostname != "" {
		if problems := validation.IsDNS1123Label(service.Hostname); len(problems) > 0 {
			s.addIssue(service.Name, service.Source.Path+".hostname", strings.Join(problems, "; "))
		} else {
			podSpec.Hostname = service.Hostname
		}
	}
	if service.Security.FSGroup != nil || service.Security.FSGroupChangePolicy != "" {
		podSpec.SecurityContext = &corev1.PodSecurityContext{FSGroup: service.Security.FSGroup}
		if service.Security.FSGroupChangePolicy != "" {
			policy := corev1.PodFSGroupChangePolicy(service.Security.FSGroupChangePolicy)
			podSpec.SecurityContext.FSGroupChangePolicy = &policy
		}
	}
	if service.Restart != "" && service.Restart != "always" && service.Restart != "unless-stopped" {
		s.warn("COMPOSE_RESTART_PARTIAL", service.Name, service.Source.Path+".restart", "Compose restart policy is represented by the controller-required Always pod policy", "Review the generated workload lifecycle behavior.")
	}
	return podSpec
}

func (s *translationState) resourceRequirements(service *ir.Service) corev1.ResourceRequirements {
	result := corev1.ResourceRequirements{}
	add := func(target corev1.ResourceList, name corev1.ResourceName, value, path string) corev1.ResourceList {
		if value == "" {
			return target
		}
		quantity, err := kresource.ParseQuantity(value)
		if err != nil {
			s.addIssue(service.Name, service.Source.Path+path, fmt.Sprintf("invalid Kubernetes quantity %q", value))
			return target
		}
		if target == nil {
			target = corev1.ResourceList{}
		}
		target[name] = quantity
		return target
	}
	result.Requests = add(result.Requests, corev1.ResourceCPU, service.Resources.CPURequest, ".deploy.resources.reservations.cpus")
	result.Requests = add(result.Requests, corev1.ResourceMemory, service.Resources.MemoryRequest, ".deploy.resources.reservations.memory")
	result.Limits = add(result.Limits, corev1.ResourceCPU, service.Resources.CPULimit, ".deploy.resources.limits.cpus")
	result.Limits = add(result.Limits, corev1.ResourceMemory, service.Resources.MemoryLimit, ".deploy.resources.limits.memory")
	return result
}

func (s *translationState) readinessProbe(service *ir.Service) *corev1.Probe {
	health := service.HealthCheck
	if health == nil || health.Disabled || len(health.Command) == 0 {
		return nil
	}
	s.warn("HEALTHCHECK_READINESS_ONLY", service.Name, service.Source.Path+".healthcheck", "Compose healthcheck was translated as a readiness probe without an automatic liveness restart", "Add an explicit liveness policy after reviewing application behavior.")
	return &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: append([]string(nil), health.Command...)}},
		InitialDelaySeconds: durationSeconds(health.StartPeriod),
		PeriodSeconds:       maxInt32(1, durationSeconds(health.Interval)),
		TimeoutSeconds:      maxInt32(1, durationSeconds(health.Timeout)),
		FailureThreshold:    maxInt32(1, health.Retries),
	}
}

func (s *translationState) fileVolumes(service *ir.Service) ([]corev1.Volume, []corev1.VolumeMount) {
	volumes := make([]corev1.Volume, 0, len(service.ConfigMounts)+len(service.SecretMounts))
	mounts := make([]corev1.VolumeMount, 0, cap(volumes))
	for _, mount := range service.ConfigMounts {
		name, exists := s.configNames[mount.Name]
		if !exists {
			continue
		}
		volumeName := naming.Join("config", mount.Name)
		volumes = append(volumes, corev1.Volume{Name: volumeName, VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: name}, DefaultMode: mount.Mode,
		}}})
		mounts = append(mounts, corev1.VolumeMount{Name: volumeName, MountPath: fileMountPath(mount.Name, mount.TargetPath), SubPath: fileDataKey, ReadOnly: true})
	}
	for _, mount := range service.SecretMounts {
		name, exists := s.secretNames[mount.Name]
		if !exists {
			continue
		}
		volumeName := naming.Join("secret", mount.Name)
		volumes = append(volumes, corev1.Volume{Name: volumeName, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: name, DefaultMode: mount.Mode,
		}}})
		mounts = append(mounts, corev1.VolumeMount{Name: volumeName, MountPath: fileMountPath(mount.Name, mount.TargetPath), SubPath: fileDataKey, ReadOnly: true})
	}
	return volumes, mounts
}

func classifyWorkload(service ir.Service) (stateful, inferred bool) {
	if service.WorkloadExplicit {
		return service.Workload == ir.WorkloadStateful, false
	}
	return hasPersistentMount(service) && isKnownStatefulImage(service.Image), hasPersistentMount(service) && isKnownStatefulImage(service.Image)
}

func hasPersistentMount(service ir.Service) bool {
	for _, mount := range service.Mounts {
		if mount.Kind == ir.VolumePersistent {
			return true
		}
	}
	return false
}

func isKnownStatefulImage(image string) bool {
	name := image
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	if at := strings.Index(name, "@"); at >= 0 {
		name = name[:at]
	}
	if colon := strings.Index(name, ":"); colon >= 0 {
		name = name[:colon]
	}
	known := map[string]struct{}{
		"postgres": {}, "postgresql": {}, "mysql": {}, "mariadb": {}, "mongo": {}, "mongodb": {},
		"redis": {}, "elasticsearch": {}, "opensearch": {}, "cassandra": {}, "influxdb": {}, "rabbitmq": {},
	}
	_, found := known[strings.ToLower(name)]
	return found
}

func serviceContainerName(name string) string {
	return naming.DNSLabel(name)
}

func containerPortName(port ir.Port) string {
	if port.Name != "" && len(validation.IsValidPortName(port.Name)) == 0 {
		return port.Name
	}
	return fmt.Sprintf("%s-%d", strings.ToLower(string(port.Protocol)), port.ContainerPort)
}

func fileMountPath(name, target string) string {
	if target != "" {
		return target
	}
	return "/" + filepath.Base(name)
}

func durationSeconds(duration time.Duration) int32 {
	seconds := math.Ceil(duration.Seconds())
	if seconds > math.MaxInt32 {
		return math.MaxInt32
	}
	if seconds < 0 {
		return 0
	}
	return int32(seconds)
}

func maxInt32(left, right int32) int32 {
	if left > right {
		return left
	}
	return right
}

func int32String(value int32) string {
	return strconv.FormatInt(int64(value), 10)
}
