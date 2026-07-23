package generator

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

const orderIngress = 40

// TraefikIngressGenerator creates standard networking.k8s.io/v1 Ingress objects.
type TraefikIngressGenerator struct{}

// NewIngressGenerator creates the default standard-Ingress generator.
func NewIngressGenerator() *TraefikIngressGenerator {
	return &TraefikIngressGenerator{}
}

// GenerateIngress generates an Ingress only when exposure was explicitly requested.
func (g *TraefikIngressGenerator) GenerateIngress(ctx context.Context, _ *ir.ComposeProject, service ir.Service, opts IngressOptions) (*IngressResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := &IngressResult{}
	if !service.Exposure.Ingress {
		return result, nil
	}
	host := strings.TrimSpace(service.Exposure.Host)
	if host == "" {
		domain := strings.Trim(strings.TrimSpace(opts.Domain), ".")
		if domain == "" {
			return nil, fmt.Errorf("service %s: ingress exposure requires --domain or kubernetes-cli.io/host", service.Name)
		}
		host = opts.ServiceName + "." + domain
	}
	if problems := validation.IsDNS1123Subdomain(host); len(problems) > 0 {
		return nil, fmt.Errorf("service %s: invalid ingress host %q: %s", service.Name, host, strings.Join(problems, "; "))
	}
	if service.Exposure.TLSSecret != "" {
		if problems := validation.IsDNS1123Subdomain(service.Exposure.TLSSecret); len(problems) > 0 {
			return nil, fmt.Errorf("service %s: invalid TLS Secret name %q: %s", service.Name, service.Exposure.TLSSecret, strings.Join(problems, "; "))
		}
	}
	backend, err := ingressBackendPort(service)
	if err != nil {
		return nil, err
	}
	pathType := networkingv1.PathTypePrefix
	ingressClass := "traefik"
	object := &networkingv1.Ingress{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
		ObjectMeta: metav1.ObjectMeta{Name: opts.WorkloadName, Namespace: opts.Namespace, Labels: copyLabels(opts.Labels)},
		Spec: networkingv1.IngressSpec{
			IngressClassName: &ingressClass,
			Rules: []networkingv1.IngressRule{{
				Host: host,
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
					Path: "/", PathType: &pathType,
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: opts.ServiceName, Port: backend}},
				}}}},
			}},
		},
	}
	if service.Exposure.TLSSecret != "" {
		object.Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{host}, SecretName: service.Exposure.TLSSecret}}
	}
	resource, err := projectresource.New(object, schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"}, false, orderIngress)
	if err != nil {
		return nil, err
	}
	resource.DependsOn = []projectresource.Identity{{Version: "v1", Kind: "Service", Namespace: opts.Namespace, Name: opts.ServiceName}}
	result.Resources = append(result.Resources, resource)
	return result, nil
}

func ingressBackendPort(service ir.Service) (networkingv1.ServiceBackendPort, error) {
	requested := strings.TrimSpace(service.Exposure.IngressPort)
	if requested != "" {
		if number, err := strconv.ParseInt(requested, 10, 32); err == nil {
			for _, port := range service.Ports {
				if port.ContainerPort == int32(number) && port.Protocol == ir.ProtocolTCP {
					return networkingv1.ServiceBackendPort{Number: int32(number)}, nil
				}
			}
			return networkingv1.ServiceBackendPort{}, fmt.Errorf("service %s: ingress port %d is not declared", service.Name, number)
		}
		for _, port := range service.Ports {
			if port.Name == requested && port.Protocol == ir.ProtocolTCP {
				return networkingv1.ServiceBackendPort{Name: requested}, nil
			}
		}
		return networkingv1.ServiceBackendPort{}, fmt.Errorf("service %s: ingress port %q is not declared", service.Name, requested)
	}
	if len(service.Ports) == 1 {
		if service.Ports[0].Protocol != ir.ProtocolTCP {
			return networkingv1.ServiceBackendPort{}, fmt.Errorf("service %s: ingress requires a TCP Service port", service.Name)
		}
		return networkingv1.ServiceBackendPort{Number: service.Ports[0].ContainerPort}, nil
	}
	candidates := make([]ir.Port, 0, len(service.Ports))
	for _, port := range service.Ports {
		name := strings.ToLower(port.Name)
		if port.Protocol == ir.ProtocolTCP && (name == "http" || name == "https" || strings.HasPrefix(name, "http-") || strings.HasPrefix(name, "web")) {
			candidates = append(candidates, port)
		}
	}
	if len(candidates) == 1 {
		if candidates[0].Name != "" {
			return networkingv1.ServiceBackendPort{Name: candidates[0].Name}, nil
		}
		return networkingv1.ServiceBackendPort{Number: candidates[0].ContainerPort}, nil
	}
	if len(service.Ports) == 0 {
		return networkingv1.ServiceBackendPort{}, fmt.Errorf("service %s: ingress exposure requires a declared port", service.Name)
	}
	return networkingv1.ServiceBackendPort{}, fmt.Errorf("service %s: ingress port is ambiguous; set kubernetes-cli.io/ingress-port", service.Name)
}
