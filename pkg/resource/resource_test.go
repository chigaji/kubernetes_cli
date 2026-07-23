package resource

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestNew(t *testing.T) {
	t.Parallel()

	object := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "settings", Namespace: "demo"}}
	resource, err := New(object, schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, false, 10)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if resource.Identity.Name != "settings" || resource.Identity.Namespace != "demo" || resource.Identity.Kind != "ConfigMap" {
		t.Fatalf("resource identity = %#v", resource.Identity)
	}
	if got := object.GroupVersionKind(); got.Kind != "ConfigMap" || got.Version != "v1" {
		t.Fatalf("object GVK = %s", got)
	}
}

func TestNew_RejectsMissingName(t *testing.T) {
	t.Parallel()

	_, err := New(&corev1.Secret{}, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, true, 10)
	if err == nil {
		t.Fatal("New() error = nil, want missing-name error")
	}
}
