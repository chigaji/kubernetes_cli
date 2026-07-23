package deployer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic/fake"
	clientfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestEnsureNamespace_ExistingActive(t *testing.T) {
	t.Parallel()

	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "demo"}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}}
	engine := newTestEngine(t, clientfake.NewSimpleClientset(namespace))
	if err := engine.EnsureNamespace(context.Background(), "demo", Options{}); err != nil {
		t.Fatalf("EnsureNamespace() error = %v", err)
	}
	if len(engine.typed.(*clientfake.Clientset).Actions()) != 1 {
		t.Fatalf("actions = %#v", engine.typed.(*clientfake.Clientset).Actions())
	}
}

func TestEnsureNamespace_CreatesAbsentNamespace(t *testing.T) {
	t.Parallel()

	typed := clientfake.NewSimpleClientset()
	typed.PrependReactor("create", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
		created := action.(k8stesting.CreateAction).GetObject().(*corev1.Namespace).DeepCopy()
		created.Status.Phase = corev1.NamespaceActive
		return true, created, nil
	})
	engine := newTestEngine(t, typed)
	if err := engine.EnsureNamespace(context.Background(), "demo", Options{}); err != nil {
		t.Fatalf("EnsureNamespace() error = %v", err)
	}
	if len(typed.Actions()) != 2 || typed.Actions()[1].GetVerb() != "create" {
		t.Fatalf("actions = %#v", typed.Actions())
	}
}

func TestEnsureNamespace_ServerDryRunRequiresExistingNamespace(t *testing.T) {
	t.Parallel()

	typed := clientfake.NewSimpleClientset()
	typed.PrependReactor("create", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, action.(k8stesting.CreateAction).GetObject(), nil
	})
	engine := newTestEngine(t, typed)
	err := engine.EnsureNamespace(context.Background(), "demo", Options{DryRun: DryRunServer})
	var dryRunError *NamespaceDryRunError
	if !errors.As(err, &dryRunError) {
		t.Fatalf("EnsureNamespace() error = %v, want NamespaceDryRunError", err)
	}
	if len(typed.Actions()) != 2 || typed.Actions()[1].GetVerb() != "create" {
		t.Fatalf("actions = %#v", typed.Actions())
	}
}

func TestEnsureNamespace_RejectsTerminatingNamespace(t *testing.T) {
	t.Parallel()

	now := metav1.Now()
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "demo", DeletionTimestamp: &now}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceTerminating}}
	engine := newTestEngine(t, clientfake.NewSimpleClientset(namespace))
	if err := engine.EnsureNamespace(context.Background(), "demo", Options{}); err == nil || !strings.Contains(err.Error(), "terminating") {
		t.Fatalf("EnsureNamespace() error = %v", err)
	}
}

func TestEnsureNamespace_TimesOutWaitingForActive(t *testing.T) {
	t.Parallel()

	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "demo"}}
	engine := newTestEngine(t, clientfake.NewSimpleClientset(namespace))
	err := engine.EnsureNamespace(context.Background(), "demo", Options{NamespaceTimeout: 5 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("EnsureNamespace() error = %v", err)
	}
}

func TestPreflight_ValidatesEveryResourceInDeterministicOrder(t *testing.T) {
	t.Parallel()

	engine, dynamicClient := newApplyEngine(t)
	var names []string
	dynamicClient.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchAction)
		if patch.GetPatchType() != types.ApplyPatchType {
			t.Fatalf("patch type = %s", patch.GetPatchType())
		}
		names = append(names, patch.GetName())
		if patch.GetName() == "bad" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "bad", errors.New("denied"))
		}
		return true, appliedObject(action), nil
	})
	resources := []projectresource.Resource{configMapResource(t, "late", 30, false), configMapResource(t, "bad", 10, false), configMapResource(t, "middle", 20, false)}
	result, err := engine.Preflight(context.Background(), resources, Options{Namespace: "demo"})
	var preflightError *PreflightError
	if !errors.As(err, &preflightError) {
		t.Fatalf("Preflight() error = %v, want PreflightError", err)
	}
	if got := strings.Join(names, ","); got != "bad,middle,late" {
		t.Fatalf("patch order = %q", got)
	}
	if len(result.Results) != 3 || result.Completed || !result.DryRun || len(preflightError.Failures) != 1 {
		t.Fatalf("result = %#v, failure = %#v", result, preflightError)
	}
}

func TestApply_StopsOnFirstFailureAndReportsPartialResult(t *testing.T) {
	t.Parallel()

	engine, dynamicClient := newApplyEngine(t)
	var names []string
	dynamicClient.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.PatchAction).GetName()
		names = append(names, name)
		if name == "second" {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, name, errors.New("owned by another manager"))
		}
		return true, appliedObject(action), nil
	})
	resources := []projectresource.Resource{configMapResource(t, "first", 10, false), configMapResource(t, "second", 20, false), configMapResource(t, "third", 30, false)}
	result, err := engine.Apply(context.Background(), resources, Options{Namespace: "demo"})
	var partial *PartialApplyError
	if !errors.As(err, &partial) {
		t.Fatalf("Apply() error = %v, want PartialApplyError", err)
	}
	if got := strings.Join(names, ","); got != "first,second" {
		t.Fatalf("patches = %q", got)
	}
	if result.Completed || len(result.Results) != 2 || partial.Succeeded != 1 || result.Results[1].Action != ActionFailed {
		t.Fatalf("result = %#v, partial = %#v", result, partial)
	}
}

func TestApply_RetriesTransientFailure(t *testing.T) {
	t.Parallel()

	engine, dynamicClient := newApplyEngine(t)
	attempts := 0
	dynamicClient.PrependReactor("patch", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		attempts++
		if attempts == 1 {
			return true, nil, apierrors.NewTooManyRequests("busy", 0)
		}
		return true, appliedObject(action), nil
	})
	result, err := engine.Apply(context.Background(), []projectresource.Resource{configMapResource(t, "settings", 10, false)}, Options{Namespace: "demo"})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if attempts != 2 || result.Results[0].Attempts != 2 || !result.Completed {
		t.Fatalf("attempts = %d, result = %#v", attempts, result)
	}
}

func TestApply_SanitizesSecretError(t *testing.T) {
	t.Parallel()

	engine, dynamicClient := newApplyEngine(t)
	dynamicClient.PrependReactor("patch", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("admission rejected value super-secret-value")
	})
	secret := secretResource(t, "credentials")
	result, err := engine.Apply(context.Background(), []projectresource.Resource{secret}, Options{Namespace: "demo", RetryLimit: 1})
	if err == nil {
		t.Fatal("Apply() error = nil")
	}
	if strings.Contains(err.Error(), "super-secret-value") || strings.Contains(result.Results[0].Error.Error(), "super-secret-value") {
		t.Fatalf("Secret error leaked value: %v / %v", err, result.Results[0].Error)
	}
}

func TestApply_RejectsDuplicateIdentityBeforePatch(t *testing.T) {
	t.Parallel()

	engine, dynamicClient := newApplyEngine(t)
	item := configMapResource(t, "settings", 10, false)
	_, err := engine.Apply(context.Background(), []projectresource.Resource{item, item}, Options{Namespace: "demo"})
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(dynamicClient.Actions()) != 0 {
		t.Fatalf("dynamic actions = %#v", dynamicClient.Actions())
	}
}

func TestServerSideApplyOptions(t *testing.T) {
	t.Parallel()

	options := serverSideApplyOptions(Options{FieldManager: "custom-manager", ForceConflicts: true}, true)
	if options.FieldManager != "custom-manager" || options.Force == nil || !*options.Force {
		t.Fatalf("PatchOptions = %#v", options)
	}
	if len(options.DryRun) != 1 || options.DryRun[0] != metav1.DryRunAll {
		t.Fatalf("PatchOptions.DryRun = %#v", options.DryRun)
	}
}

func TestWatchStatus_StreamsDeploymentReadyTransition(t *testing.T) {
	t.Parallel()

	replicas := int32(1)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-web", Namespace: "demo", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
	}
	typed := clientfake.NewSimpleClientset(deployment)
	deploymentWatch := watch.NewFake()
	podWatch := watch.NewFake()
	typed.PrependWatchReactor("deployments", func(k8stesting.Action) (bool, watch.Interface, error) { return true, deploymentWatch, nil })
	typed.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, podWatch, nil })
	engine := newTestEngine(t, typed)
	status, err := engine.WatchStatus(context.Background(), []projectresource.Resource{deploymentResource(t, deployment)}, WatchOptions{Namespace: "demo", Timeout: time.Second})
	if err != nil {
		t.Fatalf("WatchStatus() error = %v", err)
	}
	first := <-status
	if first.Phase != StatusProgressing {
		t.Fatalf("initial status = %#v", first)
	}
	updated := deployment.DeepCopy()
	updated.Status.ObservedGeneration = 1
	updated.Status.UpdatedReplicas = 1
	updated.Status.AvailableReplicas = 1
	deploymentWatch.Modify(updated)
	second := <-status
	if second.Phase != StatusReady || second.Ready != 1 || second.Desired != 1 {
		t.Fatalf("ready status = %#v", second)
	}
	if _, open := <-status; open {
		t.Fatal("status channel remained open after readiness")
	}
}

func TestWatchStatus_ReportsTerminalPodFailureWithoutMessageLeak(t *testing.T) {
	t.Parallel()

	replicas := int32(1)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo-web", Namespace: "demo", Generation: 1}, Spec: appsv1.DeploymentSpec{Replicas: &replicas}}
	typed := clientfake.NewSimpleClientset(deployment)
	deploymentWatch := watch.NewFake()
	podWatch := watch.NewFake()
	typed.PrependWatchReactor("deployments", func(k8stesting.Action) (bool, watch.Interface, error) { return true, deploymentWatch, nil })
	typed.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, podWatch, nil })
	engine := newTestEngine(t, typed)
	status, err := engine.WatchStatus(context.Background(), []projectresource.Resource{deploymentResource(t, deployment)}, WatchOptions{Namespace: "demo", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	<-status
	podWatch.Add(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-web-abc", Namespace: "demo", Labels: map[string]string{"app.kubernetes.io/instance": "demo-web"}},
		Status:     corev1.PodStatus{Message: "contains super-secret-value", ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "super-secret-value"}}}}},
	})
	failed := <-status
	if failed.Phase != StatusFailed || failed.Reason != "CrashLoopBackOff" {
		t.Fatalf("failed status = %#v", failed)
	}
	if strings.Contains(failed.Message, "super-secret-value") {
		t.Fatalf("status leaked pod message: %#v", failed)
	}
}

func TestWatchStatus_EmitsTimeout(t *testing.T) {
	t.Parallel()

	replicas := int32(1)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo-web", Namespace: "demo", Generation: 1}, Spec: appsv1.DeploymentSpec{Replicas: &replicas}}
	typed := clientfake.NewSimpleClientset(deployment)
	typed.PrependWatchReactor("deployments", func(k8stesting.Action) (bool, watch.Interface, error) { return true, watch.NewFake(), nil })
	typed.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, watch.NewFake(), nil })
	engine := newTestEngine(t, typed)
	status, err := engine.WatchStatus(context.Background(), []projectresource.Resource{deploymentResource(t, deployment)}, WatchOptions{Namespace: "demo", Timeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	var timedOut bool
	for event := range status {
		if event.Phase == StatusTimedOut {
			timedOut = true
		}
	}
	if !timedOut {
		t.Fatal("status stream did not emit timeout")
	}
}

func TestWatchStatus_ReportsClosedStreamsBeforeReadiness(t *testing.T) {
	t.Parallel()

	replicas := int32(1)
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "demo-web", Namespace: "demo", Generation: 1}, Spec: appsv1.DeploymentSpec{Replicas: &replicas}}
	typed := clientfake.NewSimpleClientset(deployment)
	deploymentWatch := watch.NewFake()
	podWatch := watch.NewFake()
	typed.PrependWatchReactor("deployments", func(k8stesting.Action) (bool, watch.Interface, error) { return true, deploymentWatch, nil })
	typed.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, podWatch, nil })
	engine := newTestEngine(t, typed)
	status, err := engine.WatchStatus(context.Background(), []projectresource.Resource{deploymentResource(t, deployment)}, WatchOptions{Namespace: "demo", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	<-status
	deploymentWatch.Stop()
	podWatch.Stop()
	closed := <-status
	if closed.Phase != StatusFailed || closed.Reason != "WatchClosed" {
		t.Fatalf("closed-watch status = %#v", closed)
	}
}

func newTestEngine(t *testing.T, typed *clientfake.Clientset) *Engine {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	dynamicClient := fake.NewSimpleDynamicClient(scheme)
	engine, err := New(typed, dynamicClient, testMapper())
	if err != nil {
		t.Fatal(err)
	}
	engine.pollInterval = time.Millisecond
	engine.retryDelay = func(int) time.Duration { return 0 }
	return engine
}

func newApplyEngine(t *testing.T) (*Engine, *fake.FakeDynamicClient) {
	t.Helper()
	typed := clientfake.NewSimpleClientset()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	dynamicClient := fake.NewSimpleDynamicClient(scheme)
	engine, err := New(typed, dynamicClient, testMapper())
	if err != nil {
		t.Fatal(err)
	}
	engine.retryDelay = func(int) time.Duration { return 0 }
	return engine, dynamicClient
}

func testMapper() meta.RESTMapper {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Version: "v1"}, {Group: "apps", Version: "v1"}})
	mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	mapper.Add(appsv1.SchemeGroupVersion.WithKind("Deployment"), meta.RESTScopeNamespace)
	return mapper
}

func configMapResource(t *testing.T, name string, order int, sensitive bool) projectresource.Resource {
	t.Helper()
	item, err := projectresource.New(
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo"}, Data: map[string]string{"key": "value"}},
		schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, sensitive, order,
	)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func secretResource(t *testing.T, name string) projectresource.Resource {
	t.Helper()
	item, err := projectresource.New(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo"}, Data: map[string][]byte{"password": []byte("super-secret-value")}},
		schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, true, 10,
	)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func deploymentResource(t *testing.T, deployment *appsv1.Deployment) projectresource.Resource {
	t.Helper()
	item, err := projectresource.New(deployment.DeepCopy(), schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, false, 30)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func appliedObject(action k8stesting.Action) *unstructured.Unstructured {
	patch := action.(k8stesting.PatchAction)
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]interface{}{"name": patch.GetName(), "namespace": patch.GetNamespace()},
	}}
}
