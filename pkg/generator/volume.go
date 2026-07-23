package generator

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	corev1 "k8s.io/api/core/v1"
	kresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	defaultClaimSize = "1Gi"
	orderPVC         = 15
)

// K3sVolumeGenerator creates default-StorageClass PVCs and pod attachments.
type K3sVolumeGenerator struct{}

// NewVolumeGenerator creates the default K3s storage generator.
func NewVolumeGenerator() *K3sVolumeGenerator {
	return &K3sVolumeGenerator{}
}

// GenerateVolumes generates storage without assuming the default StorageClass name.
func (g *K3sVolumeGenerator) GenerateVolumes(ctx context.Context, project *ir.ComposeProject, service ir.Service, opts VolumeOptions) (*VolumeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if project == nil {
		return nil, fmt.Errorf("project must not be nil")
	}
	result := &VolumeResult{}
	declared := make(map[string]ir.Volume, len(project.Volumes))
	for _, volume := range project.Volumes {
		declared[volume.Name] = volume
	}
	usedVolumeNames := make(map[string]struct{})
	for index, mount := range service.Mounts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		volumeName := podVolumeName(mount, index)
		if _, duplicate := usedVolumeNames[volumeName]; duplicate {
			return nil, fmt.Errorf("service %s: volume name %q collides after normalization", service.Name, volumeName)
		}
		usedVolumeNames[volumeName] = struct{}{}

		switch mount.Kind {
		case ir.VolumeBind:
			result.Diagnostics = append(result.Diagnostics, volumeDiagnostic(
				"BIND_MOUNT_SKIPPED", service, mount,
				"bind mount was skipped because host paths are not portable or safe across K3s nodes",
				"Replace the bind mount with a named volume or add the files to a ConfigMap or Secret.",
			))
			continue
		case ir.VolumeMemory:
			result.Volumes = append(result.Volumes, corev1.Volume{Name: volumeName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}})
		case ir.VolumeEphemeral:
			result.Volumes = append(result.Volumes, corev1.Volume{Name: volumeName, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
		case ir.VolumePersistent:
			definition := ir.Volume{Size: opts.DefaultPVCSize}
			if definition.Size == "" {
				definition.Size = defaultClaimSize
			}
			if mount.VolumeName != "" {
				var exists bool
				definition, exists = declared[mount.VolumeName]
				if !exists {
					return nil, fmt.Errorf("service %s: named volume %q is not declared", service.Name, mount.VolumeName)
				}
				if definition.External {
					result.Diagnostics = append(result.Diagnostics, volumeDiagnostic(
						"EXTERNAL_VOLUME_SKIPPED", service, mount,
						"external Compose volume was skipped because v1 does not resolve external storage",
						"Provision and attach the Kubernetes storage manually.",
					))
					continue
				}
				if definition.Size == "" {
					definition.Size = opts.DefaultPVCSize
				}
				if definition.Size == "" {
					definition.Size = defaultClaimSize
				}
			}
			claim, err := persistentClaim(claimName(project.Name, service.Name, mount, index), opts.Namespace, definition, opts.Labels)
			if err != nil {
				return nil, fmt.Errorf("service %s mount %s: %w", service.Name, mount.TargetPath, err)
			}
			if opts.Stateful {
				claim.Name = volumeName
				claim.Namespace = ""
				result.ClaimTemplates = append(result.ClaimTemplates, *claim)
			} else {
				enveloped, err := projectresource.New(claim, schema.GroupVersionKind{Version: "v1", Kind: "PersistentVolumeClaim"}, false, orderPVC)
				if err != nil {
					return nil, err
				}
				result.Resources = append(result.Resources, enveloped)
				result.Volumes = append(result.Volumes, corev1.Volume{Name: volumeName, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}})
			}
		default:
			return nil, fmt.Errorf("service %s mount %s: unsupported IR volume kind %q", service.Name, mount.TargetPath, mount.Kind)
		}
		if !filepath.IsAbs(mount.TargetPath) {
			return nil, fmt.Errorf("service %s: container mount target %q must be absolute", service.Name, mount.TargetPath)
		}
		result.Mounts = append(result.Mounts, corev1.VolumeMount{Name: volumeName, MountPath: mount.TargetPath, ReadOnly: mount.ReadOnly, SubPath: mount.SubPath})
	}
	if hasPersistentAttachments(service) && service.Security.RunAsUser != nil && service.Security.FSGroup == nil {
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{
			Code: "PVC_NON_ROOT_PERMISSIONS", Severity: diagnostic.SeverityWarning,
			Service: service.Name, FieldPath: service.Source.Path + ".volumes",
			Message:    "non-root service mounts persistent storage without an fsGroup; local-path volume ownership may prevent access",
			Suggestion: "Set kubernetes-cli.io/fs-group to the image's writable group ID.",
		})
	}
	return result, nil
}

func persistentClaim(name, namespace string, definition ir.Volume, labels map[string]string) (*corev1.PersistentVolumeClaim, error) {
	size := definition.Size
	if size == "" {
		size = defaultClaimSize
	}
	quantity, err := kresource.ParseQuantity(size)
	if err != nil || quantity.Sign() <= 0 {
		return nil, fmt.Errorf("PVC size %q must be a positive Kubernetes quantity", size)
	}
	claim := &corev1.PersistentVolumeClaim{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: copyLabels(labels)},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: quantity}},
		},
	}
	if definition.StorageClass != "" {
		storageClass := definition.StorageClass
		claim.Spec.StorageClassName = &storageClass
	}
	return claim, nil
}

func podVolumeName(mount ir.Mount, index int) string {
	if mount.VolumeName != "" {
		return naming.Join("data", mount.VolumeName)
	}
	base := strings.Trim(filepath.Base(mount.TargetPath), ".")
	if base == "" || base == "/" {
		base = fmt.Sprintf("mount-%d", index)
	}
	return naming.Join("data", base, fmt.Sprintf("%d", index))
}

func claimName(projectName, serviceName string, mount ir.Mount, index int) string {
	if mount.VolumeName != "" {
		return naming.Join(projectName, "pvc", mount.VolumeName)
	}
	return naming.Join(projectName, serviceName, "pvc", fmt.Sprintf("%d", index))
}

func volumeDiagnostic(code string, service ir.Service, mount ir.Mount, message, suggestion string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{
		Code: code, Severity: diagnostic.SeverityWarning, Service: service.Name,
		File: mount.Source.File, FieldPath: mount.Source.Path, Line: mount.Source.Line, Column: mount.Source.Column,
		Message: message, Suggestion: suggestion,
	}
}

func hasPersistentAttachments(service ir.Service) bool {
	for _, mount := range service.Mounts {
		if mount.Kind == ir.VolumePersistent {
			return true
		}
	}
	return false
}

func copyLabels(labels map[string]string) map[string]string {
	result := make(map[string]string, len(labels))
	for key, value := range labels {
		result[key] = value
	}
	return result
}
