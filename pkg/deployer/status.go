package deployer

import (
	"context"
	"fmt"
	"sync"
	"time"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/watch"
)

const defaultWatchTimeout = 5 * time.Minute

// WatchOptions controls workload and pod readiness observation.
type WatchOptions struct {
	Namespace string
	Timeout   time.Duration
}

// StatusPhase identifies a readiness transition.
type StatusPhase string

const (
	StatusPending     StatusPhase = "pending"
	StatusProgressing StatusPhase = "progressing"
	StatusReady       StatusPhase = "ready"
	StatusFailed      StatusPhase = "failed"
	StatusTimedOut    StatusPhase = "timed-out"
)

// StatusEvent is one sanitized workload or pod transition.
type StatusEvent struct {
	Identity   projectresource.Identity
	Phase      StatusPhase
	Reason     string
	Message    string
	Ready      int32
	Desired    int32
	ObservedAt time.Time
}

type statusUpdate struct {
	event    StatusEvent
	workload string
	ready    bool
	terminal bool
}

type workloadWatch struct {
	identity projectresource.Identity
	watcher  watch.Interface
}

// WatchStatus streams sanitized transitions until all workloads are ready,
// one reaches a terminal failure, the timeout expires, or the context ends.
func (e *Engine) WatchStatus(ctx context.Context, resources []projectresource.Resource, opts WatchOptions) (<-chan StatusEvent, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultWatchTimeout
	}
	tracked := make(map[string]projectresource.Identity)
	ready := make(map[string]bool)
	initial := make([]statusUpdate, 0)
	watches := make([]workloadWatch, 0)
	for _, item := range resources {
		identity := item.Identity
		if identity.Kind != "Deployment" && identity.Kind != "StatefulSet" {
			continue
		}
		if opts.Namespace != "" && identity.Namespace != opts.Namespace {
			return nil, fmt.Errorf("watch %s %s: namespace %q does not match %q", identity.Kind, identity.Name, identity.Namespace, opts.Namespace)
		}
		instance := identity.Name
		tracked[instance] = identity
		update, err := e.initialWorkloadStatus(ctx, identity)
		if err != nil {
			return nil, err
		}
		initial = append(initial, update)
		ready[instance] = update.ready
	}
	output := make(chan StatusEvent, max(1, len(initial)+8))
	if len(tracked) == 0 {
		close(output)
		return output, nil
	}
	if allWorkloadsReady(ready) {
		for _, update := range initial {
			output <- update.event
		}
		close(output)
		return output, nil
	}

	for instance, identity := range tracked {
		if ready[instance] {
			continue
		}
		watcher, err := e.watchWorkload(ctx, identity)
		if err != nil {
			stopWatches(watches)
			return nil, err
		}
		watches = append(watches, workloadWatch{identity: identity, watcher: watcher})
	}
	podSelector := labels.SelectorFromSet(labels.Set{"app.kubernetes.io/managed-by": "kubernetes-cli"}).String()
	podWatcher, err := e.typed.CoreV1().Pods(opts.Namespace).Watch(ctx, metav1.ListOptions{LabelSelector: podSelector})
	if err != nil {
		stopWatches(watches)
		return nil, fmt.Errorf("watch pods in namespace %q: %w", opts.Namespace, err)
	}

	watchCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	updates := make(chan statusUpdate, 32)
	var group sync.WaitGroup
	for _, item := range watches {
		group.Add(1)
		go func(item workloadWatch) {
			defer group.Done()
			forwardWorkloadWatch(watchCtx, item, updates)
		}(item)
	}
	group.Add(1)
	go func() {
		defer group.Done()
		forwardPodWatch(watchCtx, podWatcher, tracked, updates)
	}()
	go func() {
		group.Wait()
		close(updates)
	}()
	go coordinateStatus(watchCtx, cancel, output, updates, initial, ready, opts.Timeout)
	return output, nil
}

func (e *Engine) initialWorkloadStatus(ctx context.Context, identity projectresource.Identity) (statusUpdate, error) {
	switch identity.Kind {
	case "Deployment":
		object, err := e.typed.AppsV1().Deployments(identity.Namespace).Get(ctx, identity.Name, metav1.GetOptions{})
		if err != nil {
			return statusUpdate{}, fmt.Errorf("get Deployment %s/%s for status: %w", identity.Namespace, identity.Name, err)
		}
		return deploymentUpdate(identity, object), nil
	case "StatefulSet":
		object, err := e.typed.AppsV1().StatefulSets(identity.Namespace).Get(ctx, identity.Name, metav1.GetOptions{})
		if err != nil {
			return statusUpdate{}, fmt.Errorf("get StatefulSet %s/%s for status: %w", identity.Namespace, identity.Name, err)
		}
		return statefulSetUpdate(identity, object), nil
	default:
		return statusUpdate{}, fmt.Errorf("unsupported workload kind %q", identity.Kind)
	}
}

func (e *Engine) watchWorkload(ctx context.Context, identity projectresource.Identity) (watch.Interface, error) {
	options := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("metadata.name", identity.Name).String()}
	switch identity.Kind {
	case "Deployment":
		watcher, err := e.typed.AppsV1().Deployments(identity.Namespace).Watch(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("watch Deployment %s/%s: %w", identity.Namespace, identity.Name, err)
		}
		return watcher, nil
	case "StatefulSet":
		watcher, err := e.typed.AppsV1().StatefulSets(identity.Namespace).Watch(ctx, options)
		if err != nil {
			return nil, fmt.Errorf("watch StatefulSet %s/%s: %w", identity.Namespace, identity.Name, err)
		}
		return watcher, nil
	default:
		return nil, fmt.Errorf("unsupported workload kind %q", identity.Kind)
	}
}

func forwardWorkloadWatch(ctx context.Context, item workloadWatch, output chan<- statusUpdate) {
	defer item.watcher.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-item.watcher.ResultChan():
			if !open {
				return
			}
			var update statusUpdate
			switch object := event.Object.(type) {
			case *appsv1.Deployment:
				update = deploymentUpdate(item.identity, object)
			case *appsv1.StatefulSet:
				update = statefulSetUpdate(item.identity, object)
			case *metav1.Status:
				update = failureUpdate(item.identity, "WatchError", fmt.Sprintf("workload watch failed with reason %s", object.Reason))
			default:
				continue
			}
			if event.Type == watch.Deleted || event.Type == watch.Error {
				update = failureUpdate(item.identity, "WorkloadUnavailable", "workload was deleted or its watch failed")
			}
			select {
			case output <- update:
			case <-ctx.Done():
				return
			}
		}
	}
}

func forwardPodWatch(ctx context.Context, watcher watch.Interface, tracked map[string]projectresource.Identity, output chan<- statusUpdate) {
	defer watcher.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-watcher.ResultChan():
			if !open {
				return
			}
			pod, ok := event.Object.(*corev1.Pod)
			if !ok {
				continue
			}
			instance := pod.Labels["app.kubernetes.io/instance"]
			if _, exists := tracked[instance]; !exists {
				continue
			}
			update := podUpdate(instance, pod)
			select {
			case output <- update:
			case <-ctx.Done():
				return
			}
		}
	}
}

func coordinateStatus(ctx context.Context, cancel context.CancelFunc, output chan<- StatusEvent, updates <-chan statusUpdate, initial []statusUpdate, ready map[string]bool, timeout time.Duration) {
	defer close(output)
	defer cancel()
	last := make(map[string]string)
	emit := func(update statusUpdate) bool {
		key := identityKey(update.event.Identity) + "/" + string(update.event.Phase) + "/" + update.event.Reason
		if previous := last[identityKey(update.event.Identity)]; previous == key {
			return true
		}
		last[identityKey(update.event.Identity)] = key
		select {
		case output <- update.event:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for _, update := range initial {
		if !emit(update) {
			return
		}
	}
	for {
		if allWorkloadsReady(ready) {
			return
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				for name, isReady := range ready {
					if !isReady {
						identity := projectresource.Identity{Kind: "Workload", Name: name}
						for _, item := range initial {
							if item.workload == name {
								identity = item.event.Identity
								break
							}
						}
						output <- StatusEvent{Identity: identity, Phase: StatusTimedOut, Reason: "ReadinessTimeout", Message: fmt.Sprintf("workload did not become ready within %s", timeout), ObservedAt: time.Now()}
					}
				}
			}
			return
		case update, open := <-updates:
			if !open {
				for name, isReady := range ready {
					if isReady {
						continue
					}
					identity := identityForWorkload(name, initial)
					output <- StatusEvent{
						Identity: identity, Phase: StatusFailed, Reason: "WatchClosed",
						Message: "Kubernetes watch streams closed before the workload became ready", ObservedAt: time.Now(),
					}
					break
				}
				return
			}
			if update.workload != "" && update.ready {
				ready[update.workload] = true
			}
			if !emit(update) || update.terminal {
				return
			}
		}
	}
}

func identityForWorkload(name string, initial []statusUpdate) projectresource.Identity {
	for _, item := range initial {
		if item.workload == name {
			return item.event.Identity
		}
	}
	return projectresource.Identity{Kind: "Workload", Name: name}
}

func deploymentUpdate(identity projectresource.Identity, object *appsv1.Deployment) statusUpdate {
	desired := int32(1)
	if object.Spec.Replicas != nil {
		desired = *object.Spec.Replicas
	}
	ready := object.Status.ObservedGeneration >= object.Generation && object.Status.UpdatedReplicas >= desired && object.Status.AvailableReplicas >= desired
	phase, reason := StatusProgressing, "DeploymentProgressing"
	if ready {
		phase, reason = StatusReady, "DeploymentAvailable"
	}
	return statusUpdate{workload: identity.Name, ready: ready, event: StatusEvent{
		Identity: identity, Phase: phase, Reason: reason, Ready: object.Status.AvailableReplicas, Desired: desired, ObservedAt: time.Now(),
	}}
}

func statefulSetUpdate(identity projectresource.Identity, object *appsv1.StatefulSet) statusUpdate {
	desired := int32(1)
	if object.Spec.Replicas != nil {
		desired = *object.Spec.Replicas
	}
	revisionsReady := object.Status.CurrentRevision == object.Status.UpdateRevision || object.Status.UpdateRevision == ""
	ready := object.Status.ObservedGeneration >= object.Generation && object.Status.ReadyReplicas >= desired && revisionsReady
	phase, reason := StatusProgressing, "StatefulSetProgressing"
	if ready {
		phase, reason = StatusReady, "StatefulSetReady"
	}
	return statusUpdate{workload: identity.Name, ready: ready, event: StatusEvent{
		Identity: identity, Phase: phase, Reason: reason, Ready: object.Status.ReadyReplicas, Desired: desired, ObservedAt: time.Now(),
	}}
}

func podUpdate(workload string, pod *corev1.Pod) statusUpdate {
	identity := projectresource.Identity{Version: "v1", Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name}
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Waiting != nil && terminalWaitingReason(status.State.Waiting.Reason) {
			return statusUpdate{workload: workload, terminal: true, event: StatusEvent{
				Identity: identity, Phase: StatusFailed, Reason: status.State.Waiting.Reason,
				Message: "pod container cannot start; inspect Kubernetes events for details", ObservedAt: time.Now(),
			}}
		}
	}
	if pod.Status.Phase == corev1.PodFailed {
		return statusUpdate{workload: workload, terminal: true, event: StatusEvent{
			Identity: identity, Phase: StatusFailed, Reason: "PodFailed", Message: "pod entered the Failed phase", ObservedAt: time.Now(),
		}}
	}
	ready := int32(0)
	for _, status := range pod.Status.ContainerStatuses {
		if status.Ready {
			ready++
		}
	}
	return statusUpdate{workload: workload, event: StatusEvent{
		Identity: identity, Phase: StatusProgressing, Reason: "Pod" + string(pod.Status.Phase), Ready: ready,
		Desired: int32(len(pod.Spec.Containers)), ObservedAt: time.Now(),
	}}
}

func terminalWaitingReason(reason string) bool {
	switch reason {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError", "CreateContainerError", "InvalidImageName":
		return true
	default:
		return false
	}
}

func failureUpdate(identity projectresource.Identity, reason, message string) statusUpdate {
	return statusUpdate{workload: identity.Name, terminal: true, event: StatusEvent{
		Identity: identity, Phase: StatusFailed, Reason: reason, Message: message, ObservedAt: time.Now(),
	}}
}

func allWorkloadsReady(ready map[string]bool) bool {
	for _, value := range ready {
		if !value {
			return false
		}
	}
	return true
}

func stopWatches(watches []workloadWatch) {
	for _, item := range watches {
		item.watcher.Stop()
	}
}
