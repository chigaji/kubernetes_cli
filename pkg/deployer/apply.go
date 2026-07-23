package deployer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	projectresource "github.com/chigaji/kubernetes-cli/pkg/resource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// PreflightError reports one or more resources rejected during server dry-run.
type PreflightError struct {
	Failures []ResourceResult
}

func (e *PreflightError) Error() string {
	return fmt.Sprintf("server-side preflight failed for %d resource(s)", len(e.Failures))
}

// PartialApplyError reports the first failed real apply and preserves the
// successful results in ApplyResult.
type PartialApplyError struct {
	Failed    projectresource.Identity
	Succeeded int
	Cause     error
}

func (e *PartialApplyError) Error() string {
	return fmt.Sprintf("apply stopped at %s %s/%s after %d successful resource(s): %v", e.Failed.Kind, e.Failed.Namespace, e.Failed.Name, e.Succeeded, e.Cause)
}

func (e *PartialApplyError) Unwrap() error { return e.Cause }

type preparedResource struct {
	resource projectresource.Resource
	object   *unstructured.Unstructured
	mapping  *meta.RESTMapping
	data     []byte
}

// Preflight validates the full resource set through SSA dry-run and persists nothing.
func (e *Engine) Preflight(ctx context.Context, resources []projectresource.Resource, opts Options) (*ApplyResult, error) {
	opts = normalizeOptions(opts)
	prepared, err := e.prepareAll(resources, opts)
	if err != nil {
		return nil, err
	}
	result := &ApplyResult{DryRun: true}
	var failures []ResourceResult
	for _, item := range prepared {
		attempts, applyErr := e.patchWithRetry(ctx, item, opts, true)
		resourceResult := ResourceResult{Identity: item.resource.Identity, Action: ActionValidated, Attempts: attempts}
		if applyErr != nil {
			resourceResult.Action = ActionFailed
			resourceResult.Error = safeApplyError(item.resource, applyErr)
			failures = append(failures, resourceResult)
		}
		result.Results = append(result.Results, resourceResult)
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}
	if len(failures) > 0 {
		return result, &PreflightError{Failures: failures}
	}
	result.Completed = true
	return result, nil
}

// Apply performs deterministic fail-fast SSA. It does not roll back successful resources.
func (e *Engine) Apply(ctx context.Context, resources []projectresource.Resource, opts Options) (*ApplyResult, error) {
	opts = normalizeOptions(opts)
	prepared, err := e.prepareAll(resources, opts)
	if err != nil {
		return nil, err
	}
	dryRun := opts.DryRun == DryRunServer
	result := &ApplyResult{DryRun: dryRun}
	succeeded := 0
	for _, item := range prepared {
		attempts, applyErr := e.patchWithRetry(ctx, item, opts, dryRun)
		action := ActionApplied
		if dryRun {
			action = ActionValidated
		}
		resourceResult := ResourceResult{Identity: item.resource.Identity, Action: action, Attempts: attempts}
		if applyErr != nil {
			resourceResult.Action = ActionFailed
			resourceResult.Error = safeApplyError(item.resource, applyErr)
			result.Results = append(result.Results, resourceResult)
			return result, &PartialApplyError{Failed: item.resource.Identity, Succeeded: succeeded, Cause: resourceResult.Error}
		}
		result.Results = append(result.Results, resourceResult)
		succeeded++
	}
	result.Completed = true
	return result, nil
}

func (e *Engine) prepareAll(resources []projectresource.Resource, opts Options) ([]preparedResource, error) {
	ordered := append([]projectresource.Resource(nil), resources...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Order != ordered[j].Order {
			return ordered[i].Order < ordered[j].Order
		}
		left, right := ordered[i].Identity, ordered[j].Identity
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.Namespace != right.Namespace {
			return left.Namespace < right.Namespace
		}
		return left.Name < right.Name
	})
	seen := make(map[string]struct{}, len(ordered))
	prepared := make([]preparedResource, 0, len(ordered))
	for _, item := range ordered {
		converted, err := e.prepare(item, opts)
		if err != nil {
			return nil, err
		}
		key := identityKey(converted.resource.Identity)
		if _, duplicate := seen[key]; duplicate {
			return nil, fmt.Errorf("duplicate Kubernetes resource identity %s", key)
		}
		seen[key] = struct{}{}
		prepared = append(prepared, converted)
	}
	return prepared, nil
}

func (e *Engine) prepare(item projectresource.Resource, opts Options) (preparedResource, error) {
	identity := item.Identity
	if item.Object == nil {
		return preparedResource{}, fmt.Errorf("%s: typed object must not be nil", identityKey(identity))
	}
	if identity.Kind == "" || identity.Version == "" || identity.Name == "" {
		return preparedResource{}, fmt.Errorf("resource identity must include version, kind, and name")
	}
	accessor, err := meta.Accessor(item.Object)
	if err != nil {
		return preparedResource{}, fmt.Errorf("access %s %s metadata: %w", identity.Kind, identity.Name, err)
	}
	if accessor.GetName() != identity.Name {
		return preparedResource{}, fmt.Errorf("%s identity name %q does not match object name %q", identity.Kind, identity.Name, accessor.GetName())
	}
	gvk := schema.GroupVersionKind{Group: identity.Group, Version: identity.Version, Kind: identity.Kind}
	mapping, err := e.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return preparedResource{}, fmt.Errorf("map %s %s: %w", identity.Kind, identity.Name, err)
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(item.Object)
	if err != nil {
		return preparedResource{}, fmt.Errorf("convert %s %s to unstructured: %w", identity.Kind, identity.Name, err)
	}
	object := &unstructured.Unstructured{Object: content}
	object.SetGroupVersionKind(gvk)
	object.SetName(identity.Name)
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		namespace := identity.Namespace
		if namespace == "" {
			namespace = opts.Namespace
		}
		if namespace == "" {
			return preparedResource{}, fmt.Errorf("%s %s requires a namespace", identity.Kind, identity.Name)
		}
		if opts.Namespace != "" && namespace != opts.Namespace {
			return preparedResource{}, fmt.Errorf("%s %s namespace %q does not match target namespace %q", identity.Kind, identity.Name, namespace, opts.Namespace)
		}
		object.SetNamespace(namespace)
		item.Identity.Namespace = namespace
	} else {
		object.SetNamespace("")
		item.Identity.Namespace = ""
	}
	data, err := json.Marshal(object.Object)
	if err != nil {
		return preparedResource{}, fmt.Errorf("encode %s %s apply document: %w", identity.Kind, identity.Name, err)
	}
	return preparedResource{resource: item, object: object, mapping: mapping, data: data}, nil
}

func (e *Engine) patchWithRetry(ctx context.Context, item preparedResource, opts Options, dryRun bool) (int, error) {
	var lastErr error
	for attempt := 1; attempt <= opts.RetryLimit; attempt++ {
		_, lastErr = e.patch(ctx, item, opts, dryRun)
		if lastErr == nil {
			return attempt, nil
		}
		if !isTransient(lastErr) || attempt == opts.RetryLimit {
			return attempt, lastErr
		}
		delay := e.retryDelay(attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return attempt, ctx.Err()
		case <-timer.C:
		}
	}
	return opts.RetryLimit, lastErr
}

func (e *Engine) patch(ctx context.Context, item preparedResource, opts Options, dryRun bool) (*unstructured.Unstructured, error) {
	patchOptions := serverSideApplyOptions(opts, dryRun)
	var client dynamic.ResourceInterface
	resourceClient := e.dynamic.Resource(item.mapping.Resource)
	if item.mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		client = resourceClient.Namespace(item.resource.Identity.Namespace)
	} else {
		client = resourceClient
	}
	return client.Patch(ctx, item.resource.Identity.Name, types.ApplyPatchType, item.data, patchOptions)
}

func serverSideApplyOptions(opts Options, dryRun bool) metav1.PatchOptions {
	force := opts.ForceConflicts
	patchOptions := metav1.PatchOptions{FieldManager: opts.FieldManager, Force: &force}
	if dryRun {
		patchOptions.DryRun = []string{metav1.DryRunAll}
	}
	return patchOptions
}

func safeApplyError(item projectresource.Resource, err error) error {
	if !item.Sensitive && item.Identity.Kind != "Secret" {
		return fmt.Errorf("apply %s %s/%s: %w", item.Identity.Kind, item.Identity.Namespace, item.Identity.Name, err)
	}
	reason := "request rejected"
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		apiStatus := status.Status()
		parts := make([]string, 0, 2)
		if apiStatus.Reason != "" {
			parts = append(parts, string(apiStatus.Reason))
		}
		if apiStatus.Code != 0 {
			parts = append(parts, fmt.Sprintf("HTTP %d", apiStatus.Code))
		}
		if len(parts) > 0 {
			reason = strings.Join(parts, ", ")
		}
	}
	return fmt.Errorf("apply Secret %s/%s: API request failed (%s)", item.Identity.Namespace, item.Identity.Name, reason)
}

func isTransient(err error) bool {
	if apierrors.IsTooManyRequests(err) || apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) || apierrors.IsServiceUnavailable(err) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())
}

func identityKey(identity projectresource.Identity) string {
	return strings.Join([]string{identity.Group, identity.Version, identity.Kind, identity.Namespace, identity.Name}, "/")
}
