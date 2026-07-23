// Package translator converts the platform-neutral IR into typed Kubernetes
// API objects without contacting a cluster.
package translator

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/chigaji/kubernetes-cli/internal/naming"
	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/generator"
	"github.com/chigaji/kubernetes-cli/pkg/ir"
	"github.com/chigaji/kubernetes-cli/pkg/resource"
	"k8s.io/apimachinery/pkg/util/validation"
)

const defaultNamespace = "default"

// Options controls Kubernetes object generation.
type Options struct {
	Namespace        string
	Domain           string
	ReplicaOverrides map[string]int32
	DefaultPVCSize   string
}

// Result contains translated resources and non-fatal diagnostics.
type Result struct {
	Resources   []resource.Resource
	Diagnostics []diagnostic.Diagnostic
}

// Translator converts stable IR into typed Kubernetes API objects.
type Translator interface {
	Translate(ctx context.Context, project *ir.ComposeProject, opts Options) (*Result, error)
}

// Issue identifies one invalid translation input.
type Issue struct {
	Service   string
	FieldPath string
	Message   string
}

// ValidationError contains all translation issues found before returning.
type ValidationError struct {
	Issues []Issue
}

func (e *ValidationError) Error() string {
	if len(e.Issues) == 0 {
		return "translation validation failed"
	}
	if len(e.Issues) == 1 {
		return fmt.Sprintf("%s: %s", e.Issues[0].FieldPath, e.Issues[0].Message)
	}
	return fmt.Sprintf("translation validation failed with %d issues: %s: %s", len(e.Issues), e.Issues[0].FieldPath, e.Issues[0].Message)
}

// Engine is the default typed Kubernetes translator.
type Engine struct {
	volumeGenerator  generator.VolumeGenerator
	ingressGenerator generator.IngressGenerator
}

// New creates a typed Kubernetes translation engine.
func New() *Engine {
	return NewWithGenerators(generator.NewVolumeGenerator(), generator.NewIngressGenerator())
}

// NewWithGenerators creates an engine with replaceable volume and ingress stages.
func NewWithGenerators(volumeGenerator generator.VolumeGenerator, ingressGenerator generator.IngressGenerator) *Engine {
	return &Engine{volumeGenerator: volumeGenerator, ingressGenerator: ingressGenerator}
}

// Translate converts a project into deterministic typed resources.
func (e *Engine) Translate(ctx context.Context, project *ir.ComposeProject, opts Options) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	volumeGenerator := e.volumeGenerator
	if volumeGenerator == nil {
		volumeGenerator = generator.NewVolumeGenerator()
	}
	ingressGenerator := e.ingressGenerator
	if ingressGenerator == nil {
		ingressGenerator = generator.NewIngressGenerator()
	}
	state := translationState{
		options: opts, result: &Result{}, volumeGenerator: volumeGenerator, ingressGenerator: ingressGenerator,
		resourceKeys: make(map[string]struct{}), diagnosticKeys: make(map[string]struct{}),
	}
	if project == nil {
		return nil, &ValidationError{Issues: []Issue{{FieldPath: "project", Message: "must not be nil"}}}
	}
	state.project = project
	state.prepareNames()
	state.validateOptions()
	state.validateOverrides()
	if len(state.issues) > 0 {
		return nil, &ValidationError{Issues: state.issues}
	}

	state.translateProjectFiles()
	state.warnSharedVolumes()
	for index := range project.Services {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		state.translateService(ctx, &project.Services[index])
	}
	if len(state.issues) > 0 {
		return nil, &ValidationError{Issues: state.issues}
	}
	sortResources(state.result.Resources)
	return state.result, nil
}

type translationState struct {
	project          *ir.ComposeProject
	options          Options
	result           *Result
	issues           []Issue
	serviceNames     map[string]string
	serviceDNS       map[string]string
	configNames      map[string]string
	secretNames      map[string]string
	volumeGenerator  generator.VolumeGenerator
	ingressGenerator generator.IngressGenerator
	resourceKeys     map[string]struct{}
	diagnosticKeys   map[string]struct{}
}

func (s *translationState) appendGenerated(resources []resource.Resource) {
	for _, generated := range resources {
		key := resourceKey(generated)
		if _, exists := s.resourceKeys[key]; exists {
			continue
		}
		s.resourceKeys[key] = struct{}{}
		s.result.Resources = append(s.result.Resources, generated)
	}
}

func resourceKey(item resource.Resource) string {
	return item.Identity.Group + "/" + item.Identity.Kind + "/" + item.Identity.Namespace + "/" + item.Identity.Name
}

func (s *translationState) prepareNames() {
	s.serviceNames = make(map[string]string, len(s.project.Services))
	s.serviceDNS = make(map[string]string, len(s.project.Services))
	s.configNames = make(map[string]string, len(s.project.Configs))
	s.secretNames = make(map[string]string, len(s.project.Secrets))
	projectName := naming.DNSLabel(s.project.Name)
	seen := make(map[string]string)
	seenDNS := make(map[string]string)
	for _, service := range s.project.Services {
		name := naming.Join(projectName, service.Name)
		dnsName := naming.DNSLabel(service.Name)
		if previous, exists := seen[name]; exists && previous != service.Name {
			s.addIssue(service.Name, service.Source.Path, fmt.Sprintf("name normalizes to %q, which collides with service %q", name, previous))
		}
		if previous, exists := seenDNS[dnsName]; exists && previous != service.Name {
			s.addIssue(service.Name, service.Source.Path, fmt.Sprintf("Service DNS name normalizes to %q, which collides with service %q", dnsName, previous))
		}
		seen[name], s.serviceNames[service.Name] = service.Name, name
		seenDNS[dnsName], s.serviceDNS[service.Name] = service.Name, dnsName
	}
	for _, config := range s.project.Configs {
		name := naming.Join(projectName, "config", config.Name)
		for previous, previousName := range s.configNames {
			if previousName == name && previous != config.Name {
				s.addIssue("", config.Source.Path, fmt.Sprintf("ConfigMap name normalizes to %q, which collides with config %q", name, previous))
			}
		}
		s.configNames[config.Name] = name
	}
	for _, secret := range s.project.Secrets {
		name := naming.Join(projectName, "secret", secret.Name)
		for previous, previousName := range s.secretNames {
			if previousName == name && previous != secret.Name {
				s.addIssue("", secret.Source.Path, fmt.Sprintf("Secret name normalizes to %q, which collides with secret %q", name, previous))
			}
		}
		s.secretNames[secret.Name] = name
	}
}

func (s *translationState) validateOptions() {
	if strings.TrimSpace(s.options.Namespace) == "" {
		s.options.Namespace = defaultNamespace
	}
	if problems := validation.IsDNS1123Label(s.options.Namespace); len(problems) > 0 {
		s.addIssue("", "options.namespace", strings.Join(problems, "; "))
	}
}

func (s *translationState) validateOverrides() {
	for service, replicas := range s.options.ReplicaOverrides {
		if _, exists := s.serviceNames[service]; !exists {
			s.addIssue(service, "options.replicaOverrides", "service does not exist")
		}
		if replicas < 0 {
			s.addIssue(service, "options.replicaOverrides", "replica count must not be negative")
		}
	}
}

func (s *translationState) addIssue(service, path, message string) {
	s.issues = append(s.issues, Issue{Service: service, FieldPath: path, Message: message})
}

func (s *translationState) warn(code, service, path, message, suggestion string) {
	key := code + "/" + service + "/" + path + "/" + message
	if _, exists := s.diagnosticKeys[key]; exists {
		return
	}
	s.diagnosticKeys[key] = struct{}{}
	s.result.Diagnostics = append(s.result.Diagnostics, diagnostic.Diagnostic{
		Code: code, Severity: diagnostic.SeverityWarning, Service: service,
		FieldPath: path, Message: message, Suggestion: suggestion,
	})
}

func (s *translationState) warnSharedVolumes() {
	users := make(map[string][]string)
	for _, service := range s.project.Services {
		for _, mount := range service.Mounts {
			if mount.Kind == ir.VolumePersistent && mount.VolumeName != "" {
				users[mount.VolumeName] = append(users[mount.VolumeName], service.Name)
			}
		}
	}
	volumes := make([]string, 0, len(users))
	for volume := range users {
		volumes = append(volumes, volume)
	}
	sort.Strings(volumes)
	for _, volume := range volumes {
		services := users[volume]
		if len(services) > 1 {
			s.warn("PVC_SHARED_ACROSS_SERVICES", "", "volumes."+volume,
				fmt.Sprintf("named volume is shared by services %s; K3s local-path ReadWriteOnce storage may prevent concurrent scheduling across nodes", strings.Join(services, ", ")),
				"Confirm that all consumers can run on the same node or use a multi-node storage provider.")
		}
	}
}

func sortResources(resources []resource.Resource) {
	sort.SliceStable(resources, func(i, j int) bool {
		left, right := resources[i], resources[j]
		if left.Order != right.Order {
			return left.Order < right.Order
		}
		if left.Identity.Kind != right.Identity.Kind {
			return left.Identity.Kind < right.Identity.Kind
		}
		return left.Identity.Name < right.Identity.Name
	})
}
