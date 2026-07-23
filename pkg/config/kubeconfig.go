// Package config resolves runtime and Kubernetes client configuration.
package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const k3sDefaultKubeconfig = "/etc/rancher/k3s/k3s.yaml"

// KubeconfigSource identifies how cluster credentials were discovered.
type KubeconfigSource string

const (
	KubeconfigFlag        KubeconfigSource = "flag"
	KubeconfigEnvironment KubeconfigSource = "environment"
	KubeconfigUserDefault KubeconfigSource = "user-default"
	KubeconfigK3sDefault  KubeconfigSource = "k3s-default"
)

// RESTConfig contains client configuration and safe source metadata.
type RESTConfig struct {
	Config *rest.Config
	Source KubeconfigSource
	Path   string
}

// KubeconfigResolver discovers and loads Kubernetes client configuration.
type KubeconfigResolver interface {
	Resolve(ctx context.Context, explicitPath string) (*RESTConfig, error)
}

// FileKubeconfigResolver resolves kubeconfig files from the local filesystem.
type FileKubeconfigResolver struct {
	lookupEnv   func(string) (string, bool)
	userHomeDir func() (string, error)
	stat        func(string) (os.FileInfo, error)
}

// NewKubeconfigResolver creates the default kubeconfig resolver.
func NewKubeconfigResolver() *FileKubeconfigResolver {
	return &FileKubeconfigResolver{lookupEnv: os.LookupEnv, userHomeDir: os.UserHomeDir, stat: os.Stat}
}

// Resolve applies flag, KUBECONFIG, user-default, then K3s-default precedence.
func (r *FileKubeconfigResolver) Resolve(ctx context.Context, explicitPath string) (*RESTConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path := strings.TrimSpace(explicitPath); path != "" {
		return loadExplicit(path, KubeconfigFlag)
	}
	if value, ok := r.lookupEnv("KUBECONFIG"); ok && strings.TrimSpace(value) != "" {
		paths := filepath.SplitList(value)
		rules := &clientcmd.ClientConfigLoadingRules{Precedence: paths, WarnIfAllMissing: false}
		configuration, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("load KUBECONFIG: %w", err)
		}
		return &RESTConfig{Config: configuration, Source: KubeconfigEnvironment, Path: value}, nil
	}
	home, err := r.userHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve user home directory: %w", err)
	}
	userDefault := filepath.Join(home, ".kube", "config")
	if exists, err := r.exists(userDefault); err != nil {
		return nil, fmt.Errorf("inspect user kubeconfig %q: %w", userDefault, err)
	} else if exists {
		return loadExplicit(userDefault, KubeconfigUserDefault)
	}
	if exists, err := r.exists(k3sDefaultKubeconfig); err != nil {
		return nil, fmt.Errorf("inspect K3s kubeconfig %q: %w", k3sDefaultKubeconfig, err)
	} else if exists {
		resolved, loadErr := loadExplicit(k3sDefaultKubeconfig, KubeconfigK3sDefault)
		if loadErr != nil {
			return nil, fmt.Errorf("%w; the K3s kubeconfig is commonly root-owned (0600), so pass --kubeconfig pointing to a protected user-readable copy", loadErr)
		}
		return resolved, nil
	}
	return nil, fmt.Errorf("no kubeconfig found: use --kubeconfig, KUBECONFIG, %s, or %s", userDefault, k3sDefaultKubeconfig)
}

func (r *FileKubeconfigResolver) exists(path string) (bool, error) {
	_, err := r.stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func loadExplicit(path string, source KubeconfigSource) (*RESTConfig, error) {
	configuration, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig %q: %w", path, err)
	}
	return &RESTConfig{Config: configuration, Source: source, Path: path}, nil
}
