// Package resource defines the typed Kubernetes resource envelope shared by
// translation, rendering, and deployment.
package resource

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Identity uniquely identifies a Kubernetes API object.
type Identity struct {
	Group     string
	Version   string
	Kind      string
	Namespace string
	Name      string
}

// Resource contains a typed Kubernetes object and pipeline metadata.
type Resource struct {
	Identity  Identity
	Object    runtime.Object
	Sensitive bool
	DependsOn []Identity
	Order     int
}

// New constructs a resource envelope and verifies its object metadata.
func New(object runtime.Object, gvk schema.GroupVersionKind, sensitive bool, order int) (Resource, error) {
	if object == nil {
		return Resource{}, fmt.Errorf("Kubernetes object must not be nil")
	}
	accessor, err := meta.Accessor(object)
	if err != nil {
		return Resource{}, fmt.Errorf("access Kubernetes object metadata: %w", err)
	}
	if accessor.GetName() == "" {
		return Resource{}, fmt.Errorf("Kubernetes %s object name must not be empty", gvk.Kind)
	}
	object.GetObjectKind().SetGroupVersionKind(gvk)
	return Resource{
		Identity: Identity{
			Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind,
			Namespace: accessor.GetNamespace(), Name: accessor.GetName(),
		},
		Object: object, Sensitive: sensitive, Order: order,
	}, nil
}

// GroupVersionKind returns the resource's Kubernetes type identity.
func (r Resource) GroupVersionKind() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: r.Identity.Group, Version: r.Identity.Version, Kind: r.Identity.Kind}
}
