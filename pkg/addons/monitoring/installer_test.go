package monitoring

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/addons"
	"github.com/chigaji/kubernetes-cli/pkg/addons/helmclient"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientfake "k8s.io/client-go/kubernetes/fake"
)

type fakeNamespaceEnsurer struct {
	called bool
	name   string
}

func (f *fakeNamespaceEnsurer) EnsureNamespace(_ context.Context, name string, _ deployer.Options) error {
	f.called, f.name = true, name
	return nil
}

type fakeHelm struct {
	installCalled   bool
	uninstallCalled bool
	chart           helmclient.Chart
	values          map[string]interface{}
	opts            helmclient.Options
}

func (f *fakeHelm) UpgradeInstall(_ context.Context, chart helmclient.Chart, values map[string]interface{}, opts helmclient.Options) (*helmclient.Release, error) {
	f.installCalled, f.chart, f.values, f.opts = true, chart, values, opts
	return &helmclient.Release{Name: opts.ReleaseName, Namespace: opts.Namespace, Revision: 2, Status: "deployed"}, nil
}
func (f *fakeHelm) Uninstall(context.Context, string, time.Duration) error {
	f.uninstallCalled = true
	return nil
}
func (f *fakeHelm) Status(context.Context, string) (*helmclient.Release, error) {
	return &helmclient.Release{Name: DefaultReleaseName, Namespace: DefaultNamespace, Revision: 2, Status: "deployed"}, nil
}

func TestInstallCreatesSecretAndUsesLowFootprintValues(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(readyNode("one"), readyNode("two"))
	namespaces := &fakeNamespaceEnsurer{}
	helm := &fakeHelm{}
	installer, err := New(client, namespaces, helm)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result, err := installer.Install(context.Background(), addons.InstallOptions{Namespace: "monitoring", Timeout: time.Minute, Settings: map[string]string{"chart-version": "86.0.1"}})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if !namespaces.called || namespaces.name != "monitoring" || !helm.installCalled || !helm.opts.Atomic {
		t.Fatalf("namespace = %#v, Helm opts = %#v", namespaces, helm.opts)
	}
	if helm.chart.Name != chartName || helm.chart.Repository != chartRepository || helm.chart.Version != "86.0.1" {
		t.Fatalf("chart = %#v", helm.chart)
	}
	secret, err := client.CoreV1().Secrets("monitoring").Get(context.Background(), adminSecretName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get generated Secret: %v", err)
	}
	if len(secret.Data[adminPasswordKey]) == 0 || string(secret.Data[adminUserKey]) != "admin" {
		t.Fatalf("generated Secret data keys = %v", secret.Data)
	}
	if got := valueAt(helm.values, "prometheus", "prometheusSpec", "retention"); got != "3d" {
		t.Fatalf("retention = %#v", got)
	}
	if got := valueAt(helm.values, "grafana", "admin", "existingSecret"); got != adminSecretName {
		t.Fatalf("Grafana existingSecret = %#v", got)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "node-pinned") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	firstPassword := string(secret.Data[adminPasswordKey])
	if _, err := installer.Install(context.Background(), addons.InstallOptions{Namespace: "monitoring", Timeout: time.Minute, Settings: map[string]string{"chart-version": "86.0.1"}}); err != nil {
		t.Fatalf("second Install() error = %v", err)
	}
	secret, err = client.CoreV1().Secrets("monitoring").Get(context.Background(), adminSecretName, metav1.GetOptions{})
	if err != nil || string(secret.Data[adminPasswordKey]) != firstPassword {
		t.Fatalf("second install rotated Grafana credentials: error=%v", err)
	}
}

func TestInstallRejectsUnhealthyClusterBeforeMutation(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "not-ready"}})
	namespaces := &fakeNamespaceEnsurer{}
	helm := &fakeHelm{}
	installer, _ := New(client, namespaces, helm)
	_, err := installer.Install(context.Background(), addons.InstallOptions{Settings: map[string]string{}})
	if err == nil || !strings.Contains(err.Error(), "not Ready") {
		t.Fatalf("Install() error = %v", err)
	}
	if namespaces.called || helm.installCalled {
		t.Fatal("installation mutated the cluster after a failed health check")
	}
}

func TestInstallWithIngressRequiresReadyTraefik(t *testing.T) {
	t.Parallel()
	traefik := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "traefik", Namespace: "kube-system", Labels: map[string]string{"app.kubernetes.io/name": "traefik"}},
		Status:     appsv1.DeploymentStatus{AvailableReplicas: 1, Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}}},
	}
	client := clientfake.NewSimpleClientset(readyNode("one"), &networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, traefik)
	helm := &fakeHelm{}
	installer, _ := New(client, &fakeNamespaceEnsurer{}, helm)
	_, err := installer.Install(context.Background(), addons.InstallOptions{Settings: map[string]string{"grafana-host": "grafana.example.com", "confirm-ingress": "true"}})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if valueAt(helm.values, "grafana", "ingress", "enabled") != true {
		t.Fatalf("Grafana ingress values = %#v", valueAt(helm.values, "grafana", "ingress"))
	}
}

func TestUninstallWarnsAboutPVCAndDeletesCredentialSecret(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "prometheus-data", Namespace: "monitoring", Labels: map[string]string{"app.kubernetes.io/instance": DefaultReleaseName}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: adminSecretName, Namespace: "monitoring"}},
	)
	helm := &fakeHelm{}
	installer, _ := New(client, &fakeNamespaceEnsurer{}, helm)
	result, err := installer.Uninstall(context.Background(), addons.UninstallOptions{Namespace: "monitoring", Timeout: time.Minute})
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if !helm.uninstallCalled || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "prometheus-data") {
		t.Fatalf("Helm called = %t, warnings = %v", helm.uninstallCalled, result.Warnings)
	}
	if _, err := client.CoreV1().Secrets("monitoring").Get(context.Background(), adminSecretName, metav1.GetOptions{}); err == nil {
		t.Fatal("Grafana credential Secret still exists")
	}
}

func readyNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
}

func valueAt(values map[string]interface{}, path ...string) interface{} {
	var current interface{} = values
	for _, item := range path {
		next, ok := current.(map[string]interface{})
		if !ok {
			return nil
		}
		current = next[item]
	}
	return current
}
