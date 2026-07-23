package generator

import (
	"context"
	"testing"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	corev1 "k8s.io/api/core/v1"
)

func TestGenerateVolumes_DeploymentNamedVolume(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Volumes: []ir.Volume{{Name: "data", Kind: ir.VolumePersistent, Size: "5Gi"}}}
	service := ir.Service{Name: "web", Mounts: []ir.Mount{{VolumeName: "data", Kind: ir.VolumePersistent, TargetPath: "/data", ReadOnly: true}}}
	result, err := NewVolumeGenerator().GenerateVolumes(context.Background(), project, service, VolumeOptions{
		Namespace: "production", WorkloadName: "demo-web", DefaultPVCSize: "1Gi", Labels: map[string]string{"app": "web"},
	})
	if err != nil {
		t.Fatalf("GenerateVolumes() error = %v", err)
	}
	if len(result.Resources) != 1 || len(result.Volumes) != 1 || len(result.Mounts) != 1 || len(result.ClaimTemplates) != 0 {
		t.Fatalf("volume result = %#v", result)
	}
	claim := result.Resources[0].Object.(*corev1.PersistentVolumeClaim)
	if claim.Name != "demo-pvc-data" || claim.Namespace != "production" || claim.Spec.StorageClassName != nil {
		t.Fatalf("PVC metadata/spec = %#v %#v", claim.ObjectMeta, claim.Spec)
	}
	if got := claim.Spec.Resources.Requests.Storage().String(); got != "5Gi" {
		t.Fatalf("PVC storage = %q", got)
	}
	if result.Volumes[0].PersistentVolumeClaim.ClaimName != claim.Name || !result.Mounts[0].ReadOnly {
		t.Fatalf("pod attachments = %#v %#v", result.Volumes, result.Mounts)
	}
}

func TestGenerateVolumes_StatefulClaimTemplate(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Volumes: []ir.Volume{{Name: "database", Kind: ir.VolumePersistent, Size: "10Gi", StorageClass: "fast-local"}}}
	service := ir.Service{Name: "db", Mounts: []ir.Mount{{VolumeName: "database", Kind: ir.VolumePersistent, TargetPath: "/var/lib/db"}}}
	result, err := NewVolumeGenerator().GenerateVolumes(context.Background(), project, service, VolumeOptions{
		Namespace: "data", WorkloadName: "demo-db", Stateful: true,
	})
	if err != nil {
		t.Fatalf("GenerateVolumes() error = %v", err)
	}
	if len(result.Resources) != 0 || len(result.Volumes) != 0 || len(result.ClaimTemplates) != 1 || len(result.Mounts) != 1 {
		t.Fatalf("volume result = %#v", result)
	}
	claim := result.ClaimTemplates[0]
	if claim.Name != result.Mounts[0].Name || claim.Namespace != "" || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != "fast-local" {
		t.Fatalf("claim template = %#v, mount = %#v", claim, result.Mounts[0])
	}
}

func TestGenerateVolumes_SkipsBindAndCreatesMemoryEmptyDir(t *testing.T) {
	t.Parallel()

	service := ir.Service{Name: "web", Mounts: []ir.Mount{
		{Kind: ir.VolumeBind, SourcePath: "./config", TargetPath: "/config"},
		{Kind: ir.VolumeMemory, TargetPath: "/tmp"},
	}}
	result, err := NewVolumeGenerator().GenerateVolumes(context.Background(), &ir.ComposeProject{Name: "demo"}, service, VolumeOptions{Namespace: "default"})
	if err != nil {
		t.Fatalf("GenerateVolumes() error = %v", err)
	}
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "BIND_MOUNT_SKIPPED" {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
	if len(result.Volumes) != 1 || result.Volumes[0].EmptyDir == nil || result.Volumes[0].EmptyDir.Medium != corev1.StorageMediumMemory {
		t.Fatalf("volumes = %#v", result.Volumes)
	}
	if len(result.Mounts) != 1 || result.Mounts[0].MountPath != "/tmp" {
		t.Fatalf("mounts = %#v", result.Mounts)
	}
}

func TestGenerateVolumes_RejectsInvalidSize(t *testing.T) {
	t.Parallel()

	project := &ir.ComposeProject{Name: "demo", Volumes: []ir.Volume{{Name: "data", Kind: ir.VolumePersistent, Size: "not-a-size"}}}
	service := ir.Service{Name: "web", Mounts: []ir.Mount{{VolumeName: "data", Kind: ir.VolumePersistent, TargetPath: "/data"}}}
	if _, err := NewVolumeGenerator().GenerateVolumes(context.Background(), project, service, VolumeOptions{Namespace: "default"}); err == nil {
		t.Fatal("GenerateVolumes() error = nil, want invalid-size error")
	}
}
