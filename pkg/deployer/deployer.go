// Package deployer validates and applies typed Kubernetes resources through
// Server-Side Apply.
package deployer

import (
	"context"
	"errors"
	"fmt"
	"time"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
)

const (
	defaultFieldManager     = "kubernetes-cli"
	defaultNamespaceTimeout = 30 * time.Second
	defaultRetryLimit       = 3
)

// DryRunMode controls persistence behavior in the deployment layer.
type DryRunMode string

const (
	DryRunNone   DryRunMode = "none"
	DryRunServer DryRunMode = "server"
)

// Options controls preflight and Server-Side Apply.
type Options struct {
	Namespace        string
	DryRun           DryRunMode
	FieldManager     string
	ForceConflicts   bool
	NamespaceTimeout time.Duration
	RetryLimit       int
}

// Action describes one resource-level operation outcome.
type Action string

const (
	ActionApplied   Action = "applied"
	ActionValidated Action = "validated"
	ActionFailed    Action = "failed"
)

// ResourceResult records a sanitized resource-level apply outcome.
type ResourceResult struct {
	Identity projectresource.Identity
	Action   Action
	Error    error
	Attempts int
}

// ApplyResult records successful and failed resources.
type ApplyResult struct {
	Results   []ResourceResult
	Completed bool
	DryRun    bool
}

// Deployer ensures namespace readiness and applies resources using SSA.
type Deployer interface {
	EnsureNamespace(ctx context.Context, namespace string, opts Options) error
	Preflight(ctx context.Context, resources []projectresource.Resource, opts Options) (*ApplyResult, error)
	Apply(ctx context.Context, resources []projectresource.Resource, opts Options) (*ApplyResult, error)
	WatchStatus(ctx context.Context, resources []projectresource.Resource, opts WatchOptions) (<-chan StatusEvent, error)
}

// Engine implements namespace handling and Server-Side Apply.
type Engine struct {
	typed        kubernetes.Interface
	dynamic      dynamic.Interface
	mapper       meta.RESTMapper
	pollInterval time.Duration
	retryDelay   func(int) time.Duration
}

// New creates a deployer from replaceable Kubernetes client interfaces.
func New(typed kubernetes.Interface, dynamicClient dynamic.Interface, mapper meta.RESTMapper) (*Engine, error) {
	if typed == nil {
		return nil, errors.New("typed Kubernetes client must not be nil")
	}
	if dynamicClient == nil {
		return nil, errors.New("dynamic Kubernetes client must not be nil")
	}
	if mapper == nil {
		return nil, errors.New("REST mapper must not be nil")
	}
	return &Engine{
		typed: typed, dynamic: dynamicClient, mapper: mapper,
		pollInterval: 200 * time.Millisecond,
		retryDelay: func(attempt int) time.Duration {
			return time.Duration(1<<min(attempt-1, 4)) * 100 * time.Millisecond
		},
	}, nil
}

// NewForConfig constructs production typed, dynamic, discovery, and mapping clients.
func NewForConfig(configuration *rest.Config) (*Engine, error) {
	if configuration == nil {
		return nil, errors.New("REST configuration must not be nil")
	}
	typed, err := kubernetes.NewForConfig(configuration)
	if err != nil {
		return nil, fmt.Errorf("create typed Kubernetes client: %w", err)
	}
	dynamicClient, err := dynamic.NewForConfig(configuration)
	if err != nil {
		return nil, fmt.Errorf("create dynamic Kubernetes client: %w", err)
	}
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(configuration)
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes discovery client: %w", err)
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(discoveryClient))
	return New(typed, dynamicClient, mapper)
}

func normalizeOptions(opts Options) Options {
	if opts.FieldManager == "" {
		opts.FieldManager = defaultFieldManager
	}
	if opts.NamespaceTimeout <= 0 {
		opts.NamespaceTimeout = defaultNamespaceTimeout
	}
	if opts.RetryLimit <= 0 {
		opts.RetryLimit = defaultRetryLimit
	}
	return opts
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
}
