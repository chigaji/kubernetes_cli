package logging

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

type helmCall struct {
	chart  helmclient.Chart
	values map[string]interface{}
	opts   helmclient.Options
}

type fakeHelm struct {
	installs   []helmCall
	uninstalls []string
}

func (f *fakeHelm) UpgradeInstall(_ context.Context, chart helmclient.Chart, values map[string]interface{}, opts helmclient.Options) (*helmclient.Release, error) {
	f.installs = append(f.installs, helmCall{chart: chart, values: values, opts: opts})
	return &helmclient.Release{Name: opts.ReleaseName, Namespace: opts.Namespace, Revision: 1, Status: "deployed"}, nil
}

func (f *fakeHelm) Uninstall(_ context.Context, releaseName string, _ time.Duration) error {
	f.uninstalls = append(f.uninstalls, releaseName)
	return nil
}

func (f *fakeHelm) Status(_ context.Context, releaseName string) (*helmclient.Release, error) {
	return &helmclient.Release{Name: releaseName, Namespace: DefaultNamespace, Revision: 2, Status: "deployed"}, nil
}

func TestInstallDeploysLokiThenAlloyAndRegistersGrafanaDatasource(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(
		readyNode("one"),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "monitoring"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "monitoring-grafana", Namespace: "monitoring", Labels: map[string]string{"app.kubernetes.io/name": "grafana"}}},
	)
	namespaces := &fakeNamespaceEnsurer{}
	helm := &fakeHelm{}
	installer, err := New(client, namespaces, helm)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result, err := installer.Install(context.Background(), addons.InstallOptions{Namespace: "logging", Timeout: time.Minute, Settings: map[string]string{
		"storage-class": "longhorn", "cluster-name": "lab", "retention": "48h",
	}})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if !namespaces.called || namespaces.name != "logging" || len(helm.installs) != 2 {
		t.Fatalf("namespace = %#v, Helm calls = %#v", namespaces, helm.installs)
	}
	if helm.installs[0].chart.Name != "loki" || helm.installs[0].chart.Repository != lokiChartRepository || helm.installs[0].chart.Version != DefaultLokiChartVersion {
		t.Fatalf("Loki chart = %#v", helm.installs[0].chart)
	}
	if helm.installs[1].chart.Name != "alloy" || helm.installs[1].chart.Version != DefaultAlloyChartVersion {
		t.Fatalf("Alloy chart = %#v", helm.installs[1].chart)
	}
	if got := valueAt(helm.installs[0].values, "loki", "limits_config", "retention_period"); got != "48h" {
		t.Fatalf("retention = %#v", got)
	}
	if got := valueAt(helm.installs[0].values, "singleBinary", "persistence", "storageClass"); got != "longhorn" {
		t.Fatalf("storage class = %#v", got)
	}
	alloyConfig, _ := valueAt(helm.installs[1].values, "alloy", "configMap", "content").(string)
	if !strings.Contains(alloyConfig, "logging-loki-gateway.logging.svc.cluster.local") || !strings.Contains(alloyConfig, `cluster = "lab"`) {
		t.Fatalf("Alloy config = %s", alloyConfig)
	}
	datasource, err := client.CoreV1().ConfigMaps("monitoring").Get(context.Background(), grafanaDatasourceName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Grafana datasource: %v", err)
	}
	if datasource.Labels["grafana_datasource"] != "1" || !strings.Contains(datasource.Data["loki.yaml"], "logging-loki-gateway.logging") {
		t.Fatalf("Grafana datasource = %#v", datasource)
	}
	if result.Status != "loki=deployed alloy=deployed" {
		t.Fatalf("result = %#v", result)
	}
}

func TestInstallWithoutGrafanaReturnsActionableWarning(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(readyNode("one"))
	helm := &fakeHelm{}
	installer, _ := New(client, &fakeNamespaceEnsurer{}, helm)
	result, err := installer.Install(context.Background(), addons.InstallOptions{Settings: map[string]string{}})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Grafana was not found") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
}

func TestInstallRejectsUnhealthyClusterBeforeHelm(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "not-ready"}})
	helm := &fakeHelm{}
	installer, _ := New(client, &fakeNamespaceEnsurer{}, helm)
	_, err := installer.Install(context.Background(), addons.InstallOptions{Settings: map[string]string{}})
	if err == nil || !strings.Contains(err.Error(), "not Ready") {
		t.Fatalf("Install() error = %v", err)
	}
	if len(helm.installs) != 0 {
		t.Fatal("Helm ran after failed cluster health check")
	}
}

func TestUninstallRemovesCollectorFirstAndPreservesPVC(t *testing.T) {
	t.Parallel()
	client := clientfake.NewSimpleClientset(
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "storage-logging-loki-0", Namespace: "logging"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: grafanaDatasourceName, Namespace: "monitoring", Labels: map[string]string{managedByLabel: managedByValue}}},
	)
	helm := &fakeHelm{}
	installer, _ := New(client, &fakeNamespaceEnsurer{}, helm)
	result, err := installer.Uninstall(context.Background(), addons.UninstallOptions{Namespace: "logging", Timeout: time.Minute, Settings: map[string]string{"grafana-namespace": "monitoring"}})
	if err != nil {
		t.Fatalf("Uninstall() error = %v", err)
	}
	if len(helm.uninstalls) != 2 || helm.uninstalls[0] != DefaultAlloyRelease || helm.uninstalls[1] != DefaultLokiRelease {
		t.Fatalf("uninstall order = %v", helm.uninstalls)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "storage-logging-loki-0") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
	if _, err := client.CoreV1().PersistentVolumeClaims("logging").Get(context.Background(), "storage-logging-loki-0", metav1.GetOptions{}); err != nil {
		t.Fatalf("PVC was removed: %v", err)
	}
	if _, err := client.CoreV1().ConfigMaps("monitoring").Get(context.Background(), grafanaDatasourceName, metav1.GetOptions{}); err == nil {
		t.Fatal("managed Grafana datasource still exists")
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
