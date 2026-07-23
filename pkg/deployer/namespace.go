package deployer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// NamespaceDryRunError means server dry-run cannot continue because its
// namespace creation was intentionally not persisted.
type NamespaceDryRunError struct {
	Namespace string
}

func (e *NamespaceDryRunError) Error() string {
	return fmt.Sprintf("namespace %q does not exist; its creation validated successfully but server dry-run cannot validate namespaced resources against a non-persisted namespace", e.Namespace)
}

// EnsureNamespace creates an absent namespace for real deployment and waits
// for it to become Active within a bounded timeout.
func (e *Engine) EnsureNamespace(ctx context.Context, namespace string, opts Options) error {
	opts = normalizeOptions(opts)
	if namespace == "" {
		return errors.New("namespace must not be empty")
	}
	if problems := validation.IsDNS1123Label(namespace); len(problems) > 0 {
		return fmt.Errorf("invalid namespace %q: %s", namespace, strings.Join(problems, "; "))
	}
	namespaces := e.typed.CoreV1().Namespaces()
	current, err := namespaces.Get(ctx, namespace, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("get namespace %q: %w", namespace, err)
	}
	if apierrors.IsNotFound(err) {
		createOptions := metav1.CreateOptions{}
		if opts.DryRun == DryRunServer {
			createOptions.DryRun = []string{metav1.DryRunAll}
		}
		current, err = namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, createOptions)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create namespace %q: %w", namespace, err)
		}
		if opts.DryRun == DryRunServer {
			if apierrors.IsAlreadyExists(err) {
				current, err = namespaces.Get(ctx, namespace, metav1.GetOptions{})
				if err != nil {
					return fmt.Errorf("get namespace %q after dry-run create race: %w", namespace, err)
				}
				return namespaceStateError(current)
			}
			return &NamespaceDryRunError{Namespace: namespace}
		}
		if apierrors.IsAlreadyExists(err) {
			current, err = namespaces.Get(ctx, namespace, metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("get namespace %q after create race: %w", namespace, err)
			}
		}
	}
	if err := namespaceStateError(current); err == nil {
		return nil
	} else if !errors.Is(err, errNamespacePending) {
		return err
	}

	waitCtx, cancel := context.WithTimeout(ctx, opts.NamespaceTimeout)
	defer cancel()
	ticker := time.NewTicker(e.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("wait for namespace %q to become Active: timed out after %s", namespace, opts.NamespaceTimeout)
			}
			return waitCtx.Err()
		case <-ticker.C:
			current, err = namespaces.Get(waitCtx, namespace, metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("get namespace %q while waiting for Active: %w", namespace, err)
			}
			if stateErr := namespaceStateError(current); stateErr == nil {
				return nil
			} else if !errors.Is(stateErr, errNamespacePending) {
				return stateErr
			}
		}
	}
}

var errNamespacePending = errors.New("namespace is not Active yet")

func namespaceStateError(namespace *corev1.Namespace) error {
	if namespace == nil {
		return errNamespacePending
	}
	if namespace.DeletionTimestamp != nil || namespace.Status.Phase == corev1.NamespaceTerminating {
		return fmt.Errorf("namespace %q is terminating", namespace.Name)
	}
	if namespace.Status.Phase == corev1.NamespaceActive {
		return nil
	}
	return errNamespacePending
}
