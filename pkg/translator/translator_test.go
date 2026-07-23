package translator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestTranslate_GeneratesTypedStatelessResources(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Services: []ir.Service{{
		Name: "web", Image: "example/web:1", Replicas: 1,
		Environment: []ir.EnvironmentVariable{
			{Name: "LOG_LEVEL", Value: "info"},
			{Name: "DATABASE_PASSWORD", Value: "do-not-log", Sensitive: true},
		},
		Ports:       []ir.Port{{ContainerPort: 8080, Protocol: ir.ProtocolTCP}},
		HealthCheck: &ir.HealthCheck{Command: []string{"/app/health"}, Interval: 10 * time.Second, Timeout: 2 * time.Second, Retries: 4},
		Resources:   ir.ResourceRequirements{CPURequest: "250m", MemoryLimit: "256Mi"},
		Security:    ir.SecurityContext{RunAsUser: int64Pointer(1000), RunAsGroup: int64Pointer(1000), FSGroup: int64Pointer(1000), ReadOnlyRootFilesystem: boolPointer(true)},
		Labels:      map[string]string{"example.com/team": "platform", "bad label": "value"},
	}}}

	result, err := New().Translate(context.Background(), project, Options{
		Namespace: "production", ReplicaOverrides: map[string]int32{"web": 3},
	})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	deployment := findObject[*appsv1.Deployment](t, result.Resources, "Deployment", "demo-web")
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 3 {
		t.Fatalf("deployment replicas = %#v", deployment.Spec.Replicas)
	}
	container := deployment.Spec.Template.Spec.Containers[0]
	if container.Image != "example/web:1" || len(container.EnvFrom) != 2 {
		t.Fatalf("container = %#v", container)
	}
	if container.ReadinessProbe == nil || container.ReadinessProbe.FailureThreshold != 4 {
		t.Fatalf("readiness probe = %#v", container.ReadinessProbe)
	}
	if got := container.Resources.Requests.Cpu().String(); got != "250m" {
		t.Fatalf("CPU request = %q", got)
	}
	if deployment.Spec.Template.Spec.SecurityContext == nil || *deployment.Spec.Template.Spec.SecurityContext.FSGroup != 1000 {
		t.Fatalf("pod security context = %#v", deployment.Spec.Template.Spec.SecurityContext)
	}

	service := findObject[*corev1.Service](t, result.Resources, "Service", "web")
	if service.Spec.Type != corev1.ServiceTypeClusterIP || len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 8080 {
		t.Fatalf("service spec = %#v", service.Spec)
	}
	configMap := findObject[*corev1.ConfigMap](t, result.Resources, "ConfigMap", "demo-web-env")
	if configMap.Data["LOG_LEVEL"] != "info" {
		t.Fatalf("ConfigMap data = %#v", configMap.Data)
	}
	secretResource := findResource(t, result.Resources, "Secret", "demo-web-secret")
	if !secretResource.Sensitive {
		t.Fatal("Secret resource was not marked sensitive")
	}
	secret := secretResource.Object.(*corev1.Secret)
	if string(secret.Data["DATABASE_PASSWORD"]) != "do-not-log" || secret.StringData != nil {
		t.Fatalf("Secret did not use encoded Data representation")
	}
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Message == "do-not-log" {
			t.Fatal("diagnostic leaked secret value")
		}
	}
	if !hasDiagnostic(result, "COMPOSE_LABEL_INVALID") || !hasDiagnostic(result, "HEALTHCHECK_READINESS_ONLY") {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
}

func TestTranslate_GeneratesProjectFileMounts(t *testing.T) {
	t.Parallel()

	mode := int32(0o440)
	project := &ir.ComposeProject{
		Name:    "demo",
		Configs: []ir.ConfigFile{{Name: "app-config", Content: []byte("enabled=true")}},
		Secrets: []ir.SecretFile{{Name: "tls-key", Content: []byte("private")}},
		Services: []ir.Service{{
			Name: "web", Image: "example/web:1", Replicas: 1,
			ConfigMounts: []ir.FileMount{{Name: "app-config", TargetPath: "/etc/app.conf", Mode: &mode}},
			SecretMounts: []ir.FileMount{{Name: "tls-key", TargetPath: "/etc/tls/key.pem"}},
		}},
	}

	result, err := New().Translate(context.Background(), project, Options{Namespace: "default"})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	findObject[*corev1.ConfigMap](t, result.Resources, "ConfigMap", "demo-config-app-config")
	secretResource := findResource(t, result.Resources, "Secret", "demo-secret-tls-key")
	if !secretResource.Sensitive {
		t.Fatal("file-backed Secret was not marked sensitive")
	}
	deployment := findObject[*appsv1.Deployment](t, result.Resources, "Deployment", "demo-web")
	container := deployment.Spec.Template.Spec.Containers[0]
	if len(container.VolumeMounts) != 2 || container.VolumeMounts[0].SubPath != fileDataKey || !container.VolumeMounts[1].ReadOnly {
		t.Fatalf("volume mounts = %#v", container.VolumeMounts)
	}
	if len(deployment.Spec.Template.Spec.Volumes) != 2 || deployment.Spec.Template.Spec.Volumes[0].ConfigMap.DefaultMode == nil || *deployment.Spec.Template.Spec.Volumes[0].ConfigMap.DefaultMode != mode {
		t.Fatalf("volumes = %#v", deployment.Spec.Template.Spec.Volumes)
	}
}

func TestTranslate_InfersStatefulWorkloadAndRequiresScaleAcknowledgement(t *testing.T) {
	t.Parallel()

	project := statefulProject(2, false)
	_, err := New().Translate(context.Background(), project, Options{Namespace: "data"})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("Translate() error = %v, want ValidationError", err)
	}

	project.Services[0].AllowStatefulScale = true
	result, err := New().Translate(context.Background(), project, Options{Namespace: "data"})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	statefulSet := findObject[*appsv1.StatefulSet](t, result.Resources, "StatefulSet", "demo-db")
	if statefulSet.Spec.Replicas == nil || *statefulSet.Spec.Replicas != 2 || statefulSet.Spec.ServiceName != "demo-db-headless" {
		t.Fatalf("StatefulSet spec = %#v", statefulSet.Spec)
	}
	if len(statefulSet.Spec.VolumeClaimTemplates) != 1 || statefulSet.Spec.VolumeClaimTemplates[0].Name != statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts[0].Name {
		t.Fatalf("claim templates/mounts = %#v %#v", statefulSet.Spec.VolumeClaimTemplates, statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts)
	}
	headless := findObject[*corev1.Service](t, result.Resources, "Service", "demo-db-headless")
	if headless.Spec.ClusterIP != corev1.ClusterIPNone {
		t.Fatalf("headless Service ClusterIP = %q", headless.Spec.ClusterIP)
	}
	if !hasDiagnostic(result, "WORKLOAD_STATEFUL_INFERRED") {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
}

func TestTranslate_GeneratesPVCAndIngress(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{
		Name: "demo", Volumes: []ir.Volume{{Name: "data", Kind: ir.VolumePersistent, Size: "2Gi"}},
		Services: []ir.Service{{
			Name: "web", Image: "example/web:1", Replicas: 1,
			Ports:    []ir.Port{{ContainerPort: 8080, Protocol: ir.ProtocolTCP}},
			Mounts:   []ir.Mount{{VolumeName: "data", Kind: ir.VolumePersistent, TargetPath: "/data"}},
			Exposure: ir.Exposure{Ingress: true},
		}},
	}
	result, err := New().Translate(context.Background(), project, Options{Namespace: "production", Domain: "example.com"})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	claim := findObject[*corev1.PersistentVolumeClaim](t, result.Resources, "PersistentVolumeClaim", "demo-pvc-data")
	if claim.Spec.StorageClassName != nil || claim.Spec.Resources.Requests.Storage().String() != "2Gi" {
		t.Fatalf("PVC spec = %#v", claim.Spec)
	}
	deployment := findObject[*appsv1.Deployment](t, result.Resources, "Deployment", "demo-web")
	if deployment.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != claim.Name {
		t.Fatalf("deployment volumes = %#v", deployment.Spec.Template.Spec.Volumes)
	}
	ingressResource := findResource(t, result.Resources, "Ingress", "demo-web")
	ingress := ingressResource.Object.(*networkingv1.Ingress)
	if ingress.Spec.Rules[0].Host != "web.example.com" || ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name != "web" {
		t.Fatalf("Ingress spec = %#v", ingress.Spec)
	}
}

func TestTranslate_DeduplicatesSharedNamedPVC(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Volumes: []ir.Volume{{Name: "shared", Kind: ir.VolumePersistent}}, Services: []ir.Service{
		{Name: "one", Image: "example/one:1", Replicas: 1, Mounts: []ir.Mount{{VolumeName: "shared", Kind: ir.VolumePersistent, TargetPath: "/shared"}}},
		{Name: "two", Image: "example/two:1", Replicas: 1, Mounts: []ir.Mount{{VolumeName: "shared", Kind: ir.VolumePersistent, TargetPath: "/shared"}}},
	}}
	result, err := New().Translate(context.Background(), project, Options{Namespace: "default"})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	count := 0
	for _, item := range result.Resources {
		if item.Identity.Kind == "PersistentVolumeClaim" && item.Identity.Name == "demo-pvc-shared" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("shared PVC count = %d, resources = %#v", count, resourceIdentities(result.Resources))
	}
}

func TestTranslate_AddsDependencyWaitContainer(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Services: []ir.Service{
		{Name: "web", Image: "example/web:1", Replicas: 1, Dependencies: []ir.Dependency{{Service: "db", Condition: ir.DependencyHealthy, Required: true}}},
		{Name: "db", Image: "example/db:1", Replicas: 1, Ports: []ir.Port{{ContainerPort: 5432, Protocol: ir.ProtocolTCP}}},
	}}
	result, err := New().Translate(context.Background(), project, Options{Namespace: "default"})
	if err != nil {
		t.Fatalf("Translate() error = %v", err)
	}
	deployment := findObject[*appsv1.Deployment](t, result.Resources, "Deployment", "demo-web")
	if len(deployment.Spec.Template.Spec.InitContainers) != 1 {
		t.Fatalf("init containers = %#v", deployment.Spec.Template.Spec.InitContainers)
	}
	init := deployment.Spec.Template.Spec.InitContainers[0]
	if init.Image != dependencyWaitImage || len(init.Command) != 3 || init.Command[2] != "until nc -z db 5432; do sleep 2; done" {
		t.Fatalf("dependency init container = %#v", init)
	}
	if !hasDiagnostic(result, "DEPENDENCY_HEALTH_PARTIAL") {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
}

func TestTranslate_RejectsUnknownOverrideAndNameCollision(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Services: []ir.Service{
		{Name: "api_one", Image: "example/api:1", Replicas: 1},
		{Name: "api-one", Image: "example/api:2", Replicas: 1},
	}}
	_, err := New().Translate(context.Background(), project, Options{Namespace: "default", ReplicaOverrides: map[string]int32{"missing": 2}})
	var validation *ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) < 2 {
		t.Fatalf("Translate() error = %v, want collision and override issues", err)
	}
}

func TestTranslate_HonorsCancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New().Translate(ctx, &ir.ComposeProject{Name: "demo"}, Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Translate() error = %v, want context.Canceled", err)
	}
}

func statefulProject(replicas int32, allow bool) *ir.ComposeProject {
	return &ir.ComposeProject{Name: "demo", Volumes: []ir.Volume{{Name: "data", Kind: ir.VolumePersistent}}, Services: []ir.Service{{
		Name: "db", Image: "postgres:16", Replicas: replicas, AllowStatefulScale: allow,
		Ports:  []ir.Port{{ContainerPort: 5432, Protocol: ir.ProtocolTCP}},
		Mounts: []ir.Mount{{VolumeName: "data", Kind: ir.VolumePersistent, TargetPath: "/var/lib/postgresql/data"}},
	}}}
}

func findResource(t *testing.T, resources []projectresource.Resource, kind, name string) projectresource.Resource {
	t.Helper()
	for _, item := range resources {
		if item.Identity.Kind == kind && item.Identity.Name == name {
			return item
		}
	}
	t.Fatalf("resource %s/%s not found in %#v", kind, name, resourceIdentities(resources))
	return projectresource.Resource{}
}

func findObject[T any](t *testing.T, resources []projectresource.Resource, kind, name string) T {
	t.Helper()
	item := findResource(t, resources, kind, name)
	object, ok := item.Object.(T)
	if !ok {
		t.Fatalf("resource %s/%s object has type %T", kind, name, item.Object)
	}
	return object
}

func resourceIdentities(resources []projectresource.Resource) []projectresource.Identity {
	identities := make([]projectresource.Identity, len(resources))
	for index := range resources {
		identities[index] = resources[index].Identity
	}
	return identities
}

func hasDiagnostic(result *Result, code string) bool {
	for _, item := range result.Diagnostics {
		if item.Code == code {
			return true
		}
	}
	return false
}

func int64Pointer(value int64) *int64 { return &value }
func boolPointer(value bool) *bool    { return &value }
