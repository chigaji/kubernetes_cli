package generator

import (
	"context"
	"testing"

	"github.com/chigaji/kubernetes-cli/pkg/ir"
	networkingv1 "k8s.io/api/networking/v1"
)

func TestGenerateIngress_TraefikStandardIngress(t *testing.T) {
	t.Parallel()

	service := ir.Service{
		Name: "web", Exposure: ir.Exposure{Ingress: true, TLSSecret: "web-tls"},
		Ports: []ir.Port{{ContainerPort: 8080, Protocol: ir.ProtocolTCP}},
	}
	result, err := NewIngressGenerator().GenerateIngress(context.Background(), &ir.ComposeProject{Name: "demo"}, service, IngressOptions{
		Namespace: "production", WorkloadName: "demo-web", ServiceName: "web", Domain: "example.com", Labels: map[string]string{"app": "web"},
	})
	if err != nil {
		t.Fatalf("GenerateIngress() error = %v", err)
	}
	if len(result.Resources) != 1 {
		t.Fatalf("resources = %#v", result.Resources)
	}
	ingress := result.Resources[0].Object.(*networkingv1.Ingress)
	if ingress.Spec.IngressClassName == nil || *ingress.Spec.IngressClassName != "traefik" {
		t.Fatalf("ingressClassName = %#v", ingress.Spec.IngressClassName)
	}
	if ingress.Spec.Rules[0].Host != "web.example.com" {
		t.Fatalf("host = %q", ingress.Spec.Rules[0].Host)
	}
	backend := ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service
	if backend.Name != "web" || backend.Port.Number != 8080 {
		t.Fatalf("backend = %#v", backend)
	}
	if len(ingress.Spec.TLS) != 1 || ingress.Spec.TLS[0].SecretName != "web-tls" {
		t.Fatalf("TLS = %#v", ingress.Spec.TLS)
	}
}

func TestGenerateIngress_RequiresExplicitExposure(t *testing.T) {
	t.Parallel()

	result, err := NewIngressGenerator().GenerateIngress(context.Background(), &ir.ComposeProject{}, ir.Service{Name: "web"}, IngressOptions{})
	if err != nil || len(result.Resources) != 0 {
		t.Fatalf("GenerateIngress() = %#v, %v", result, err)
	}
}

func TestGenerateIngress_RejectsAmbiguousPort(t *testing.T) {
	t.Parallel()

	service := ir.Service{Name: "web", Exposure: ir.Exposure{Ingress: true}, Ports: []ir.Port{
		{ContainerPort: 8080, Protocol: ir.ProtocolTCP}, {ContainerPort: 9090, Protocol: ir.ProtocolTCP},
	}}
	_, err := NewIngressGenerator().GenerateIngress(context.Background(), &ir.ComposeProject{}, service, IngressOptions{
		Namespace: "default", WorkloadName: "demo-web", ServiceName: "web", Domain: "example.com",
	})
	if err == nil {
		t.Fatal("GenerateIngress() error = nil, want ambiguous-port error")
	}
}
