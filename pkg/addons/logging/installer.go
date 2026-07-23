// Package logging installs monolithic Loki and Grafana Alloy as an independent
// day-2 logging add-on for an already healthy K3s cluster.
package logging

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/addons"
	"github.com/chigaji/kubernetes-cli/pkg/addons/helmclient"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
)

const (
	Name                     = "logging"
	DefaultNamespace         = "logging"
	DefaultLokiRelease       = "logging-loki"
	DefaultAlloyRelease      = "logging-alloy"
	DefaultLokiChartVersion  = "18.5.2"
	DefaultAlloyChartVersion = "1.11.0"
	DefaultGrafanaNamespace  = "monitoring"
	lokiChartRepository      = "https://grafana-community.github.io/helm-charts"
	alloyChartRepository     = "https://grafana.github.io/helm-charts"
	grafanaDatasourceName    = "kubernetes-cli-loki-datasource"
	managedByLabel           = "app.kubernetes.io/managed-by"
	managedByValue           = "kubernetes-cli"
)

// NamespaceEnsurer is the existing namespace lifecycle behavior reused by the add-on.
type NamespaceEnsurer interface {
	EnsureNamespace(context.Context, string, deployer.Options) error
}

// Options controls the Loki and Alloy releases.
type Options struct {
	Namespace             string
	ValuesFile            string
	CollectorValuesFile   string
	StorageClass          string
	ClusterName           string
	GrafanaNamespace      string
	SkipGrafanaDatasource bool
	LokiChartVersion      string
	AlloyChartVersion     string
	Retention             time.Duration
	Timeout               time.Duration
}

// Installer manages the two releases that form the logging add-on.
type Installer struct {
	kubernetes kubernetes.Interface
	namespaces NamespaceEnsurer
	helm       helmclient.Client
}

// New creates a logging installer from replaceable cluster clients.
func New(kubernetesClient kubernetes.Interface, namespaces NamespaceEnsurer, helm helmclient.Client) (*Installer, error) {
	if kubernetesClient == nil || namespaces == nil || helm == nil {
		return nil, errors.New("Kubernetes client, namespace ensurer, and Helm client are required")
	}
	return &Installer{kubernetes: kubernetesClient, namespaces: namespaces, helm: helm}, nil
}

// Install verifies cluster health, installs Loki before Alloy, and registers a
// datasource in an existing Grafana deployment when requested.
func (i *Installer) Install(ctx context.Context, generic addons.InstallOptions) (*addons.Result, error) {
	opts, err := optionsFromGeneric(generic)
	if err != nil {
		return nil, err
	}
	if err := i.ensureHealthyCluster(ctx); err != nil {
		return nil, fmt.Errorf("cluster health precondition: %w", err)
	}
	if err := i.namespaces.EnsureNamespace(ctx, opts.Namespace, deployer.Options{Namespace: opts.Namespace, NamespaceTimeout: opts.Timeout}); err != nil {
		return nil, fmt.Errorf("ensure logging namespace: %w", err)
	}
	lokiValues, err := buildLokiValues(opts)
	if err != nil {
		return nil, err
	}
	alloyValues, err := buildAlloyValues(opts)
	if err != nil {
		return nil, err
	}
	lokiRelease, err := i.helm.UpgradeInstall(ctx, helmclient.Chart{Name: "loki", Repository: lokiChartRepository, Version: opts.LokiChartVersion}, lokiValues, helmclient.Options{
		ReleaseName: DefaultLokiRelease, Namespace: opts.Namespace, Timeout: opts.Timeout, Atomic: true,
	})
	if err != nil {
		return nil, fmt.Errorf("install Loki release: %w", err)
	}
	alloyRelease, err := i.helm.UpgradeInstall(ctx, helmclient.Chart{Name: "alloy", Repository: alloyChartRepository, Version: opts.AlloyChartVersion}, alloyValues, helmclient.Options{
		ReleaseName: DefaultAlloyRelease, Namespace: opts.Namespace, Timeout: opts.Timeout, Atomic: true,
	})
	if err != nil {
		return nil, fmt.Errorf("install Alloy collector release (Loki remains installed and can be reused on retry): %w", err)
	}
	warnings, err := i.storageWarnings(ctx, opts)
	if err != nil {
		return nil, err
	}
	if !opts.SkipGrafanaDatasource {
		installed, datasourceErr := i.ensureGrafanaDatasource(ctx, opts)
		if datasourceErr != nil {
			return nil, datasourceErr
		}
		if !installed {
			warnings = append(warnings, fmt.Sprintf("Grafana was not found in namespace %q; add Loki manually with URL http://%s-gateway.%s.svc.cluster.local", opts.GrafanaNamespace, DefaultLokiRelease, opts.Namespace))
		}
	}
	return &addons.Result{
		Name: Name, Namespace: opts.Namespace,
		Release:  fmt.Sprintf("%s@%d,%s@%d", lokiRelease.Name, lokiRelease.Revision, alloyRelease.Name, alloyRelease.Revision),
		Revision: lokiRelease.Revision, Status: fmt.Sprintf("loki=%s alloy=%s", lokiRelease.Status, alloyRelease.Status), Warnings: warnings,
	}, nil
}

// Uninstall removes Alloy before Loki, preserves PVCs, and removes only the
// datasource ConfigMap owned by kubernetes-cli.
func (i *Installer) Uninstall(ctx context.Context, generic addons.UninstallOptions) (*addons.Result, error) {
	options, err := optionsFromGeneric(addons.InstallOptions{Namespace: generic.Namespace, Timeout: generic.Timeout, Settings: generic.Settings})
	if err != nil {
		return nil, err
	}
	pvcs, err := i.kubernetes.CoreV1().PersistentVolumeClaims(options.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect logging PVCs before uninstall: %w", err)
	}
	warnings := make([]string, 0, 1)
	if len(pvcs.Items) > 0 {
		names := make([]string, 0, len(pvcs.Items))
		for _, pvc := range pvcs.Items {
			names = append(names, pvc.Name)
		}
		sort.Strings(names)
		warnings = append(warnings, fmt.Sprintf("Helm uninstall will leave logging PVC data intact: %s", strings.Join(names, ", ")))
	}
	if err := i.helm.Uninstall(ctx, DefaultAlloyRelease, options.Timeout); err != nil {
		return nil, fmt.Errorf("uninstall Alloy collector: %w", err)
	}
	if err := i.helm.Uninstall(ctx, DefaultLokiRelease, options.Timeout); err != nil {
		return nil, fmt.Errorf("uninstall Loki: %w", err)
	}
	if !options.SkipGrafanaDatasource {
		if err := i.deleteGrafanaDatasource(ctx, options.GrafanaNamespace); err != nil {
			return nil, err
		}
	}
	return &addons.Result{Name: Name, Namespace: options.Namespace, Release: DefaultLokiRelease + "," + DefaultAlloyRelease, Status: "uninstalled", Warnings: warnings}, nil
}

// Status combines the two Helm release states.
func (i *Installer) Status(ctx context.Context, namespace string) (*addons.Status, error) {
	if namespace == "" {
		namespace = DefaultNamespace
	}
	lokiRelease, err := i.helm.Status(ctx, DefaultLokiRelease)
	if err != nil {
		return nil, fmt.Errorf("read Loki status: %w", err)
	}
	alloyRelease, err := i.helm.Status(ctx, DefaultAlloyRelease)
	if err != nil {
		return nil, fmt.Errorf("read Alloy status: %w", err)
	}
	return &addons.Status{
		Name: Name, Namespace: namespace,
		Release:  fmt.Sprintf("%s@%d,%s@%d", lokiRelease.Name, lokiRelease.Revision, alloyRelease.Name, alloyRelease.Revision),
		Revision: lokiRelease.Revision, State: fmt.Sprintf("loki=%s alloy=%s", lokiRelease.Status, alloyRelease.Status),
	}, nil
}

func optionsFromGeneric(value addons.InstallOptions) (Options, error) {
	opts := Options{Namespace: value.Namespace, ValuesFile: value.ValuesFile, Timeout: value.Timeout}
	if opts.Namespace == "" {
		opts.Namespace = DefaultNamespace
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Minute
	}
	opts.CollectorValuesFile = value.Settings["collector-values"]
	opts.StorageClass = value.Settings["storage-class"]
	opts.ClusterName = value.Settings["cluster-name"]
	if opts.ClusterName == "" {
		opts.ClusterName = "local-k3s"
	}
	opts.GrafanaNamespace = value.Settings["grafana-namespace"]
	if opts.GrafanaNamespace == "" {
		opts.GrafanaNamespace = DefaultGrafanaNamespace
	}
	opts.SkipGrafanaDatasource = boolSetting(value.Settings["skip-grafana-datasource"])
	opts.LokiChartVersion = value.Settings["chart-version"]
	if opts.LokiChartVersion == "" {
		opts.LokiChartVersion = DefaultLokiChartVersion
	}
	opts.AlloyChartVersion = value.Settings["collector-chart-version"]
	if opts.AlloyChartVersion == "" {
		opts.AlloyChartVersion = DefaultAlloyChartVersion
	}
	opts.Retention = 72 * time.Hour
	if retention := value.Settings["retention"]; retention != "" {
		parsed, err := time.ParseDuration(retention)
		if err != nil {
			return Options{}, fmt.Errorf("invalid retention %q: %w", retention, err)
		}
		opts.Retention = parsed
	}
	if opts.Retention < time.Hour || opts.Retention%time.Hour != 0 {
		return Options{}, errors.New("retention must be a whole number of hours and at least 1h")
	}
	for label, name := range map[string]string{"namespace": opts.Namespace, "Grafana namespace": opts.GrafanaNamespace} {
		if problems := validation.IsDNS1123Label(name); len(problems) > 0 {
			return Options{}, fmt.Errorf("invalid %s %q: %s", label, name, strings.Join(problems, "; "))
		}
	}
	return opts, nil
}

func (i *Installer) ensureHealthyCluster(ctx context.Context) error {
	nodes, err := i.kubernetes.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list nodes: %w", err)
	}
	if len(nodes.Items) == 0 {
		return errors.New("cluster has no nodes")
	}
	for _, node := range nodes.Items {
		ready := false
		for _, condition := range node.Status.Conditions {
			if condition.Type == corev1.NodeReady && condition.Status == corev1.ConditionTrue {
				ready = true
				break
			}
		}
		if !ready {
			return fmt.Errorf("node %q is not Ready", node.Name)
		}
	}
	return nil
}

func (i *Installer) storageWarnings(ctx context.Context, opts Options) ([]string, error) {
	nodes, err := i.kubernetes.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect nodes for storage warning: %w", err)
	}
	if len(nodes.Items) > 1 && (opts.StorageClass == "" || opts.StorageClass == "local-path") {
		return []string{"Loki uses K3s local-path storage and is node-pinned; use Longhorn, NFS, or another non-local CSI StorageClass for freely reschedulable log storage"}, nil
	}
	return nil, nil
}

func (i *Installer) ensureGrafanaDatasource(ctx context.Context, opts Options) (bool, error) {
	if _, err := i.kubernetes.CoreV1().Namespaces().Get(ctx, opts.GrafanaNamespace, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("inspect Grafana namespace: %w", err)
	}
	deployments, err := i.kubernetes.AppsV1().Deployments(opts.GrafanaNamespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=grafana"})
	if err != nil {
		return false, fmt.Errorf("inspect Grafana deployment: %w", err)
	}
	if len(deployments.Items) == 0 {
		return false, nil
	}
	configMaps := i.kubernetes.CoreV1().ConfigMaps(opts.GrafanaNamespace)
	current, err := configMaps.Get(ctx, grafanaDatasourceName, metav1.GetOptions{})
	data := map[string]string{"loki.yaml": grafanaDatasourceYAML(opts)}
	labels := map[string]string{"grafana_datasource": "1", managedByLabel: managedByValue, "app.kubernetes.io/part-of": Name}
	if apierrors.IsNotFound(err) {
		_, err = configMaps.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: grafanaDatasourceName, Namespace: opts.GrafanaNamespace, Labels: labels}, Data: data}, metav1.CreateOptions{})
		if err != nil {
			return false, fmt.Errorf("create Grafana Loki datasource: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get Grafana Loki datasource: %w", err)
	}
	if current.Labels[managedByLabel] != managedByValue {
		return false, fmt.Errorf("Grafana datasource ConfigMap %s/%s exists but is not managed by kubernetes-cli", opts.GrafanaNamespace, grafanaDatasourceName)
	}
	current.Labels = labels
	current.Data = data
	if _, err := configMaps.Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		return false, fmt.Errorf("update Grafana Loki datasource: %w", err)
	}
	return true, nil
}

func (i *Installer) deleteGrafanaDatasource(ctx context.Context, namespace string) error {
	configMaps := i.kubernetes.CoreV1().ConfigMaps(namespace)
	current, err := configMaps.Get(ctx, grafanaDatasourceName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get Grafana Loki datasource before uninstall: %w", err)
	}
	if current.Labels[managedByLabel] != managedByValue {
		return fmt.Errorf("refuse to delete Grafana datasource ConfigMap %s/%s because it is not managed by kubernetes-cli", namespace, grafanaDatasourceName)
	}
	if err := configMaps.Delete(ctx, grafanaDatasourceName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Grafana Loki datasource: %w", err)
	}
	return nil
}

func grafanaDatasourceYAML(opts Options) string {
	return fmt.Sprintf("apiVersion: 1\ndatasources:\n  - name: Loki\n    uid: kubernetes-cli-loki\n    type: loki\n    access: proxy\n    url: http://%s-gateway.%s.svc.cluster.local\n    isDefault: false\n    editable: true\n", DefaultLokiRelease, opts.Namespace)
}
