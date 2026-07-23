package translator

import (
	"fmt"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"github.com/chigaji/kubernetes-cli/pkg/resource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	orderConfiguration = 10
	orderService       = 20
	orderWorkload      = 30
	fileDataKey        = "content"
)

func (s *translationState) translateProjectFiles() {
	for _, config := range s.project.Configs {
		object := &corev1.ConfigMap{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			ObjectMeta: objectMeta(s.configNames[config.Name], s.options.Namespace, s.objectLabels(nil)),
			BinaryData: map[string][]byte{fileDataKey: append([]byte(nil), config.Content...)},
		}
		s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, false, orderConfiguration, "", config.Source.Path)
	}
	for _, secret := range s.project.Secrets {
		object := &corev1.Secret{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: objectMeta(s.secretNames[secret.Name], s.options.Namespace, s.objectLabels(nil)),
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{fileDataKey: append([]byte(nil), secret.Content...)},
		}
		s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, true, orderConfiguration, "", secret.Source.Path)
	}
}

type environmentRefs struct {
	configMap string
	secret    string
	resources []resource.Identity
}

func (s *translationState) translateEnvironment(service *ir.Service) environmentRefs {
	refs := environmentRefs{}
	configData := make(map[string]string)
	secretData := make(map[string][]byte)
	for _, variable := range service.Environment {
		if variable.Sensitive {
			secretData[variable.Name] = []byte(variable.Value)
		} else {
			configData[variable.Name] = variable.Value
		}
	}
	baseName := s.serviceNames[service.Name]
	labels := s.objectLabels(service)
	if len(configData) > 0 {
		refs.configMap = naming.Join(baseName, "env")
		object := &corev1.ConfigMap{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
			ObjectMeta: objectMeta(refs.configMap, s.options.Namespace, labels),
			Data:       configData,
		}
		if translated, ok := s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, false, orderConfiguration, service.Name, service.Source.Path+".environment"); ok {
			refs.resources = append(refs.resources, translated.Identity)
		}
	}
	if len(secretData) > 0 {
		refs.secret = naming.Join(baseName, "secret")
		object := &corev1.Secret{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: objectMeta(refs.secret, s.options.Namespace, labels),
			Type:       corev1.SecretTypeOpaque,
			Data:       secretData,
		}
		if translated, ok := s.addResource(object, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, true, orderConfiguration, service.Name, service.Source.Path+".environment"); ok {
			refs.resources = append(refs.resources, translated.Identity)
		}
	}
	return refs
}

func (s *translationState) addResource(object runtime.Object, gvk schema.GroupVersionKind, sensitive bool, order int, service, path string) (resource.Resource, bool) {
	translated, err := resource.New(object, gvk, sensitive, order)
	if err != nil {
		s.addIssue(service, path, fmt.Sprintf("construct %s: %v", gvk.Kind, err))
		return resource.Resource{}, false
	}
	s.result.Resources = append(s.result.Resources, translated)
	s.resourceKeys[resourceKey(translated)] = struct{}{}
	return translated, true
}
