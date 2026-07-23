package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DryRunMode controls whether conversion may contact or mutate a cluster.
type DryRunMode string

const (
	DryRunNone   DryRunMode = "none"
	DryRunClient DryRunMode = "client"
	DryRunServer DryRunMode = "server"
)

// Options contains the user-configurable values for converting one Compose file.
type Options struct {
	ComposePath      string
	OutputDirectory  string
	Namespace        string
	ReplicaOverrides []string
	DryRun           DryRunMode
	Deploy           bool
	Kubeconfig       string
	Verbose          bool
	Redact           bool
	Domain           string
	ForceConflicts   bool
	Timeout          time.Duration
	NamespaceTimeout time.Duration
}

// Validate rejects contradictory or malformed CLI options before work begins.
func (o Options) Validate() error {
	if strings.TrimSpace(o.ComposePath) == "" {
		return fmt.Errorf("compose file path must not be empty")
	}
	if strings.TrimSpace(o.OutputDirectory) == "" {
		return fmt.Errorf("output directory must not be empty")
	}
	if strings.TrimSpace(o.Namespace) == "" {
		return fmt.Errorf("namespace must not be empty")
	}

	switch o.DryRun {
	case DryRunNone, DryRunClient, DryRunServer:
	default:
		return fmt.Errorf("invalid dry-run mode %q: must be none, client, or server", o.DryRun)
	}

	if o.Deploy && o.DryRun == DryRunClient {
		return fmt.Errorf("--deploy cannot be combined with --dry-run=client")
	}
	if o.ForceConflicts && !o.Deploy {
		return fmt.Errorf("--force-conflicts requires --deploy")
	}
	if o.Timeout <= 0 {
		return fmt.Errorf("timeout must be greater than zero")
	}
	if o.NamespaceTimeout <= 0 {
		return fmt.Errorf("namespace timeout must be greater than zero")
	}

	if _, err := ParseReplicaOverrides(o.ReplicaOverrides); err != nil {
		return err
	}

	return nil
}

// ParseReplicaOverrides parses repeatable service=count replica settings.
func ParseReplicaOverrides(values []string) (map[string]int32, error) {
	overrides := make(map[string]int32, len(values))
	for _, value := range values {
		service, countText, ok := strings.Cut(value, "=")
		service = strings.TrimSpace(service)
		countText = strings.TrimSpace(countText)
		if !ok || service == "" || countText == "" {
			return nil, fmt.Errorf("invalid replica override %q: expected service=count", value)
		}
		if _, exists := overrides[service]; exists {
			return nil, fmt.Errorf("replica override for service %q was provided more than once", service)
		}

		count, err := strconv.ParseInt(countText, 10, 32)
		if err != nil || count < 0 {
			return nil, fmt.Errorf("invalid replica count %q for service %q: expected a non-negative integer", countText, service)
		}
		overrides[service] = int32(count)
	}

	return overrides, nil
}
