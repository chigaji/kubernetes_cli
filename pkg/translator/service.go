package translator

import (
	"fmt"
	"strings"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"github.com/chigaji/kubernetes-cli/pkg/resource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *translationState) translateServices(service *ir.Service, stateful bool) []resource.Identity {
	identities := make([]resource.Identity, 0, 2)
	ports := s.servicePorts(service)
	if len(ports) > 0 {
		serviceType := corev1.ServiceTypeClusterIP
		switch service.Exposure.ServiceType {
		case ir.ServiceNodePort:
			serviceType = corev1.ServiceTypeNodePort
		case ir.ServiceLoadBalancer:
			serviceType = corev1.ServiceTypeLoadBalancer
		}
		object := &corev1.Service{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
			ObjectMeta: objectMeta(s.serviceDNS[service.Name], s.options.Namespace, s.objectLabels(service)),
			Spec: corev1.ServiceSpec{
				Type: serviceType, Selector: selectorLabels(s.project.Name, service.Name, s.serviceNames[service.Name]), Ports: ports,
			},
		}
		if translated, ok := s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "Service"}, false, orderService, service.Name, service.Source.Path+".ports"); ok {
			identities = append(identities, translated.Identity)
		}
	}
	if stateful {
		headlessName := naming.Join(s.serviceNames[service.Name], "headless")
		object := &corev1.Service{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
			ObjectMeta: objectMeta(headlessName, s.options.Namespace, s.objectLabels(service)),
			Spec: corev1.ServiceSpec{
				ClusterIP: corev1.ClusterIPNone,
				Selector:  selectorLabels(s.project.Name, service.Name, s.serviceNames[service.Name]),
				Ports:     ports,
			},
		}
		if translated, ok := s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "Service"}, false, orderService, service.Name, service.Source.Path); ok {
			identities = append(identities, translated.Identity)
		}
	}
	return identities
}

func (s *translationState) servicePorts(service *ir.Service) []corev1.ServicePort {
	ports := make([]corev1.ServicePort, 0, len(service.Ports))
	seen := make(map[string]struct{})
	for _, port := range service.Ports {
		name := port.Name
		if name == "" {
			name = fmt.Sprintf("%s-%d", strings.ToLower(string(port.Protocol)), port.ContainerPort)
		}
		if problems := validation.IsValidPortName(name); len(problems) > 0 {
			s.addIssue(service.Name, port.Source.Path, fmt.Sprintf("invalid service port name %q: %s", name, strings.Join(problems, "; ")))
			continue
		}
		if _, duplicate := seen[name]; duplicate {
			s.addIssue(service.Name, port.Source.Path, fmt.Sprintf("service port name %q is duplicated", name))
			continue
		}
		seen[name] = struct{}{}
		ports = append(ports, corev1.ServicePort{
			Name: name, Protocol: corev1.Protocol(port.Protocol), Port: port.ContainerPort,
			TargetPort: intstr.FromInt32(port.ContainerPort),
		})
	}
	return ports
}
