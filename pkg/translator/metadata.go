package translator

import (
	"strings"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *translationState) objectLabels(service *ir.Service) map[string]string {
	labels := map[string]string{
		"app.kubernetes.io/managed-by": "kubernetes-cli",
		"app.kubernetes.io/part-of":    naming.DNSLabel(s.project.Name),
	}
	if service == nil {
		return labels
	}
	labels["app.kubernetes.io/name"] = naming.DNSLabel(service.Name)
	labels["app.kubernetes.io/instance"] = s.serviceNames[service.Name]
	for key, value := range service.Labels {
		if strings.HasPrefix(key, "kubernetes-cli.io/") {
			continue
		}
		if len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
			s.warn("COMPOSE_LABEL_INVALID", service.Name, service.Source.Path+".labels."+key, "label is not valid Kubernetes metadata and was skipped", "Use a valid qualified label key and value.")
			continue
		}
		labels[key] = value
	}
	return labels
}

func selectorLabels(projectName, serviceName, instance string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/part-of":  naming.DNSLabel(projectName),
		"app.kubernetes.io/name":     naming.DNSLabel(serviceName),
		"app.kubernetes.io/instance": instance,
	}
}

func objectMeta(name, namespace string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}
}
