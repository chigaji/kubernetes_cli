// Package helmclient is a thin, replaceable wrapper around Helm's Go SDK.
package helmclient

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Chart identifies one chart in an HTTP Helm repository.
type Chart struct {
	Name       string
	Repository string
	Version    string
}

// Options controls install and upgrade behavior.
type Options struct {
	ReleaseName string
	Namespace   string
	Timeout     time.Duration
	Atomic      bool
}

// Release is the safe subset of Helm release metadata exposed to callers.
type Release struct {
	Name      string
	Namespace string
	Revision  int
	Status    string
}

// Client is the Helm behavior required by add-on implementations.
type Client interface {
	UpgradeInstall(ctx context.Context, chart Chart, values map[string]interface{}, opts Options) (*Release, error)
	Uninstall(ctx context.Context, releaseName string, timeout time.Duration) error
	Status(ctx context.Context, releaseName string) (*Release, error)
}

// SDKClient implements Client without invoking an external helm binary.
type SDKClient struct {
	configuration *action.Configuration
	namespace     string
	settings      *cli.EnvSettings
}

// New creates a namespace-bound Helm SDK client from Kubernetes REST config.
func New(configuration *rest.Config, namespace string, logf func(string, ...interface{})) (*SDKClient, error) {
	if configuration == nil {
		return nil, errors.New("REST configuration must not be nil")
	}
	if namespace == "" {
		return nil, errors.New("namespace must not be empty")
	}
	if logf == nil {
		logf = func(string, ...interface{}) {}
	}
	actionConfiguration := new(action.Configuration)
	if err := actionConfiguration.Init(newRESTClientGetter(configuration, namespace), namespace, "secret", logf); err != nil {
		return nil, fmt.Errorf("initialize Helm SDK: %w", err)
	}
	return &SDKClient{configuration: actionConfiguration, namespace: namespace, settings: cli.New()}, nil
}

// UpgradeInstall performs Helm upgrade --install semantics with atomic waits.
func (c *SDKClient) UpgradeInstall(ctx context.Context, chartRef Chart, values map[string]interface{}, opts Options) (*Release, error) {
	if chartRef.Name == "" || chartRef.Repository == "" || opts.ReleaseName == "" {
		return nil, errors.New("chart name, repository, and release name are required")
	}
	chartOptions := action.ChartPathOptions{RepoURL: chartRef.Repository, Version: chartRef.Version}
	chartPath, err := chartOptions.LocateChart(chartRef.Name, c.settings)
	if err != nil {
		return nil, fmt.Errorf("locate Helm chart %s: %w", chartRef.Name, err)
	}
	loaded, err := loader.Load(chartPath)
	if err != nil {
		return nil, fmt.Errorf("load Helm chart %s: %w", chartRef.Name, err)
	}

	current, statusErr := action.NewStatus(c.configuration).Run(opts.ReleaseName)
	if statusErr != nil && !errors.Is(statusErr, driver.ErrReleaseNotFound) {
		return nil, fmt.Errorf("read Helm release %q: %w", opts.ReleaseName, statusErr)
	}
	if errors.Is(statusErr, driver.ErrReleaseNotFound) {
		install := newInstallAction(c.configuration, c.namespace, opts)
		created, runErr := install.RunWithContext(ctx, loaded, values)
		if runErr != nil {
			return nil, fmt.Errorf("install Helm release %q: %w", opts.ReleaseName, runErr)
		}
		return releaseMetadata(created), nil
	}
	_ = current

	upgrade := action.NewUpgrade(c.configuration)
	upgrade.Namespace = c.namespace
	upgrade.Timeout = opts.Timeout
	upgrade.Wait = true
	upgrade.WaitForJobs = true
	upgrade.Atomic = opts.Atomic
	upgrade.CleanupOnFail = true
	updated, err := upgrade.RunWithContext(ctx, opts.ReleaseName, loaded, values)
	if err != nil {
		return nil, fmt.Errorf("upgrade Helm release %q: %w", opts.ReleaseName, err)
	}
	return releaseMetadata(updated), nil
}

func newInstallAction(configuration *action.Configuration, namespace string, opts Options) *action.Install {
	install := action.NewInstall(configuration)
	install.ReleaseName = opts.ReleaseName
	install.Namespace = namespace
	install.Timeout = opts.Timeout
	install.Wait = true
	install.WaitForJobs = true
	install.Atomic = opts.Atomic
	// Keep IncludeCRDs false. Helm installs files from the chart's crds/
	// directory before the release manifest and intentionally does not adopt
	// them into release ownership. Including them in the manifest would make a
	// fresh install try to import those same CRDs and fail ownership validation.
	return install
}

// Uninstall removes a Helm release but deliberately leaves retained PVCs.
func (c *SDKClient) Uninstall(ctx context.Context, releaseName string, timeout time.Duration) error {
	uninstall := action.NewUninstall(c.configuration)
	uninstall.Timeout = timeout
	uninstall.Wait = true
	uninstall.KeepHistory = false
	if _, err := uninstall.Run(releaseName); err != nil {
		return fmt.Errorf("uninstall Helm release %q: %w", releaseName, err)
	}
	return ctx.Err()
}

// Status returns the Helm release state.
func (c *SDKClient) Status(_ context.Context, releaseName string) (*Release, error) {
	current, err := action.NewStatus(c.configuration).Run(releaseName)
	if err != nil {
		return nil, fmt.Errorf("read Helm release %q: %w", releaseName, err)
	}
	return releaseMetadata(current), nil
}

func releaseMetadata(value *release.Release) *Release {
	result := &Release{Name: value.Name, Namespace: value.Namespace, Revision: value.Version}
	if value.Info != nil {
		result.Status = value.Info.Status.String()
	}
	return result
}

type restClientGetter struct {
	configuration *rest.Config
	namespace     string

	discoveryMu     sync.Mutex
	discoveryClient discovery.CachedDiscoveryInterface
	mapperMu        sync.Mutex
	mapper          meta.RESTMapper
}

func newRESTClientGetter(configuration *rest.Config, namespace string) *restClientGetter {
	return &restClientGetter{configuration: rest.CopyConfig(configuration), namespace: namespace}
}

func (g *restClientGetter) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(g.configuration), nil
}

func (g *restClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	g.discoveryMu.Lock()
	defer g.discoveryMu.Unlock()
	if g.discoveryClient != nil {
		return g.discoveryClient, nil
	}
	client, err := discovery.NewDiscoveryClientForConfig(g.configuration)
	if err != nil {
		return nil, err
	}
	g.discoveryClient = memory.NewMemCacheClient(client)
	return g.discoveryClient, nil
}

func (g *restClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	g.mapperMu.Lock()
	defer g.mapperMu.Unlock()
	if g.mapper != nil {
		return g.mapper, nil
	}
	client, err := g.ToDiscoveryClient()
	if err != nil {
		return nil, err
	}
	g.mapper = restmapper.NewDeferredDiscoveryRESTMapper(client)
	return g.mapper, nil
}

func (g *restClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewDefaultClientConfig(clientcmdapi.Config{}, &clientcmd.ConfigOverrides{
		Context: clientcmdapi.Context{Namespace: g.namespace},
	})
}
