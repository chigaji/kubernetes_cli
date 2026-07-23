// Package generator creates focused Kubernetes resources that supplement the
// core workload translation.
package generator

import (
	"context"

	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	corev1 "k8s.io/api/core/v1"
)

// VolumeOptions controls storage generation for one service.
type VolumeOptions struct {
	Namespace      string
	WorkloadName   string
	Stateful       bool
	DefaultPVCSize string
	Labels         map[string]string
}

// VolumeResult contains pod attachments and independently applied PVCs.
type VolumeResult struct {
	Resources      []projectresource.Resource
	Volumes        []corev1.Volume
	Mounts         []corev1.VolumeMount
	ClaimTemplates []corev1.PersistentVolumeClaim
	Diagnostics    []diagnostic.Diagnostic
}

// VolumeGenerator converts IR mounts into PVCs and pod storage attachments.
type VolumeGenerator interface {
	GenerateVolumes(ctx context.Context, project *ir.ComposeProject, service ir.Service, opts VolumeOptions) (*VolumeResult, error)
}

// IngressOptions controls routing generation for one exposed service.
type IngressOptions struct {
	Namespace    string
	WorkloadName string
	ServiceName  string
	Domain       string
	Labels       map[string]string
}

// IngressResult contains generated routing resources and diagnostics.
type IngressResult struct {
	Resources   []projectresource.Resource
	Diagnostics []diagnostic.Diagnostic
}

// IngressGenerator creates standard Traefik-class Ingress resources.
type IngressGenerator interface {
	GenerateIngress(ctx context.Context, project *ir.ComposeProject, service ir.Service, opts IngressOptions) (*IngressResult, error)
}
