// Package monitoring installs kube-prometheus-stack as an independent day-2
// add-on for an already healthy K3s cluster.
package monitoring

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/addons"
	"github.com/chigaji/kubernetes-cli/pkg/addons/helmclient"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
)

const (
	Name                = "monitoring"
	DefaultNamespace    = "monitoring"
	DefaultReleaseName  = "monitoring"
	DefaultChartVersion = "86.0.1"
	chartName           = "kube-prometheus-stack"
	chartRepository     = "https://prometheus-community.github.io/helm-charts"
	adminSecretName     = "kubernetes-cli-monitoring-grafana-admin"
	adminUserKey        = "admin-user"
	adminPasswordKey    = "admin-password"
	defaultIngressClass = "traefik"
)

// NamespaceEnsurer is the existing namespace lifecycle behavior reused by the add-on.
type NamespaceEnsurer interface {
	EnsureNamespace(context.Context, string, deployer.Options) error
}

// Options controls kube-prometheus-stack installation.
type Options struct {
	Namespace      string
	ReleaseName    string
	ChartVersion   string
	ValuesFile     string
	StorageClass   string
	GrafanaHost    string
	IngressClass   string
	ConfirmIngress bool
	AdminPassword  string
	Timeout        time.Duration
}

// Installer manages the monitoring release.
type Installer struct {
	kubernetes kubernetes.Interface
	namespaces NamespaceEnsurer
	helm       helmclient.Client
}

// New creates the monitoring implementation from replaceable cluster clients.
func New(kubernetesClient kubernetes.Interface, namespaces NamespaceEnsurer, helm helmclient.Client) (*Installer, error) {
	if kubernetesClient == nil || namespaces == nil || helm == nil {
		return nil, errors.New("Kubernetes client, namespace ensurer, and Helm client are required")
	}
	return &Installer{kubernetes: kubernetesClient, namespaces: namespaces, helm: helm}, nil
}

// Install verifies cluster preconditions, ensures credentials, and atomically
// installs or upgrades kube-prometheus-stack.
func (i *Installer) Install(ctx context.Context, generic addons.InstallOptions) (*addons.Result, error) {
	opts, err := optionsFromGeneric(generic)
	if err != nil {
		return nil, err
	}
	if err := i.ensureHealthyCluster(ctx); err != nil {
		return nil, fmt.Errorf("cluster health precondition: %w", err)
	}
	if opts.GrafanaHost != "" {
		if !opts.ConfirmIngress {
			return nil, errors.New("--grafana-host requires --confirm-ingress-working")
		}
		if err := i.ensureIngress(ctx, opts.IngressClass); err != nil {
			return nil, fmt.Errorf("ingress precondition: %w", err)
		}
	}
	if err := i.namespaces.EnsureNamespace(ctx, opts.Namespace, deployer.Options{Namespace: opts.Namespace, NamespaceTimeout: opts.Timeout}); err != nil {
		return nil, fmt.Errorf("ensure monitoring namespace: %w", err)
	}
	if err := i.ensureAdminSecret(ctx, opts); err != nil {
		return nil, err
	}
	values, err := buildValues(opts, adminSecretName)
	if err != nil {
		return nil, err
	}
	release, err := i.helm.UpgradeInstall(ctx, helmclient.Chart{Name: chartName, Repository: chartRepository, Version: opts.ChartVersion}, values, helmclient.Options{
		ReleaseName: opts.ReleaseName, Namespace: opts.Namespace, Timeout: opts.Timeout, Atomic: true,
	})
	if err != nil {
		return nil, err
	}
	warnings, err := i.storageWarnings(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &addons.Result{Name: Name, Namespace: opts.Namespace, Release: release.Name, Revision: release.Revision, Status: release.Status, Warnings: warnings}, nil
}

// Uninstall removes the Helm release and reports retained monitoring PVCs.
func (i *Installer) Uninstall(ctx context.Context, generic addons.UninstallOptions) (*addons.Result, error) {
	namespace := generic.Namespace
	if namespace == "" {
		namespace = DefaultNamespace
	}
	timeout := generic.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	pvcs, err := i.kubernetes.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect monitoring PVCs before uninstall: %w", err)
	}
	warnings := make([]string, 0, 1)
	if len(pvcs.Items) > 0 {
		names := make([]string, 0, len(pvcs.Items))
		for _, pvc := range pvcs.Items {
			names = append(names, pvc.Name)
		}
		warnings = append(warnings, fmt.Sprintf("Helm uninstall will leave PVC data intact: %s", strings.Join(names, ", ")))
	}
	if err := i.helm.Uninstall(ctx, DefaultReleaseName, timeout); err != nil {
		return nil, err
	}
	if err := i.kubernetes.CoreV1().Secrets(namespace).Delete(ctx, adminSecretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("delete Grafana admin Secret after uninstall: %w", err)
	}
	return &addons.Result{Name: Name, Namespace: namespace, Release: DefaultReleaseName, Status: "uninstalled", Warnings: warnings}, nil
}

// Status returns monitoring release status.
func (i *Installer) Status(ctx context.Context, namespace string) (*addons.Status, error) {
	if namespace == "" {
		namespace = DefaultNamespace
	}
	release, err := i.helm.Status(ctx, DefaultReleaseName)
	if err != nil {
		return nil, err
	}
	return &addons.Status{Name: Name, Namespace: namespace, Release: release.Name, Revision: release.Revision, State: release.Status}, nil
}

func optionsFromGeneric(value addons.InstallOptions) (Options, error) {
	opts := Options{Namespace: value.Namespace, ValuesFile: value.ValuesFile, Timeout: value.Timeout}
	if opts.Namespace == "" {
		opts.Namespace = DefaultNamespace
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Minute
	}
	opts.ReleaseName = value.Settings["release-name"]
	if opts.ReleaseName == "" {
		opts.ReleaseName = DefaultReleaseName
	}
	opts.ChartVersion = value.Settings["chart-version"]
	if opts.ChartVersion == "" {
		opts.ChartVersion = DefaultChartVersion
	}
	opts.StorageClass = value.Settings["storage-class"]
	opts.GrafanaHost = value.Settings["grafana-host"]
	opts.IngressClass = value.Settings["ingress-class"]
	if opts.IngressClass == "" {
		opts.IngressClass = defaultIngressClass
	}
	opts.ConfirmIngress = value.Settings["confirm-ingress"] == "true"
	opts.AdminPassword = value.Settings["admin-password"]
	if problems := validation.IsDNS1123Label(opts.Namespace); len(problems) > 0 {
		return Options{}, fmt.Errorf("invalid namespace %q: %s", opts.Namespace, strings.Join(problems, "; "))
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

func (i *Installer) ensureIngress(ctx context.Context, className string) error {
	if _, err := i.kubernetes.NetworkingV1().IngressClasses().Get(ctx, className, metav1.GetOptions{}); err != nil {
		return fmt.Errorf("get IngressClass %q: %w", className, err)
	}
	deployments, err := i.kubernetes.AppsV1().Deployments("").List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=traefik"})
	if err != nil {
		return fmt.Errorf("list Traefik deployments: %w", err)
	}
	for _, deployment := range deployments.Items {
		if deployment.Status.AvailableReplicas > 0 && deploymentAvailable(&deployment) {
			return nil
		}
	}
	return errors.New("no ready Traefik deployment was found")
}

func deploymentAvailable(deployment *appsv1.Deployment) bool {
	for _, condition := range deployment.Status.Conditions {
		if condition.Type == appsv1.DeploymentAvailable && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func (i *Installer) ensureAdminSecret(ctx context.Context, opts Options) error {
	secrets := i.kubernetes.CoreV1().Secrets(opts.Namespace)
	existing, err := secrets.Get(ctx, adminSecretName, metav1.GetOptions{})
	if err == nil {
		if len(existing.Data[adminUserKey]) == 0 || len(existing.Data[adminPasswordKey]) == 0 {
			return fmt.Errorf("existing Grafana admin Secret %s/%s is missing %q or %q", opts.Namespace, adminSecretName, adminUserKey, adminPasswordKey)
		}
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get Grafana admin Secret: %w", err)
	}
	password := []byte(opts.AdminPassword)
	if len(password) == 0 {
		password = make([]byte, 24)
		if _, err := rand.Read(password); err != nil {
			return fmt.Errorf("generate Grafana admin password: %w", err)
		}
		encoded := make([]byte, base64.RawURLEncoding.EncodedLen(len(password)))
		base64.RawURLEncoding.Encode(encoded, password)
		password = encoded
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: adminSecretName, Namespace: opts.Namespace, Labels: map[string]string{"app.kubernetes.io/managed-by": "kubernetes-cli", "app.kubernetes.io/part-of": Name}},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{adminUserKey: []byte("admin"), adminPasswordKey: password},
	}
	if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create Grafana admin Secret: %w", err)
	}
	return nil
}

func (i *Installer) storageWarnings(ctx context.Context, opts Options) ([]string, error) {
	nodes, err := i.kubernetes.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("inspect nodes for storage warning: %w", err)
	}
	if len(nodes.Items) > 1 && (opts.StorageClass == "" || opts.StorageClass == "local-path") {
		return []string{"monitoring PVCs use K3s local-path storage and are node-pinned; use Longhorn, NFS, or another non-local CSI StorageClass for freely reschedulable monitoring workloads"}, nil
	}
	return nil, nil
}

// GrafanaSecretRetrievalCommand returns instructions without exposing the password.
func GrafanaSecretRetrievalCommand(namespace string) string {
	return fmt.Sprintf("kubectl -n %s get secret %s -o jsonpath='{.data.%s}' | base64 -d", namespace, adminSecretName, adminPasswordKey)
}
