package cli

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chigaji/kubernetes-cli/pkg/addons"
	"github.com/chigaji/kubernetes-cli/pkg/addons/helmclient"
	"github.com/chigaji/kubernetes-cli/pkg/addons/logging"
	"github.com/chigaji/kubernetes-cli/pkg/addons/monitoring"
	"github.com/chigaji/kubernetes-cli/pkg/config"
	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"
)

// AddonOperation identifies the requested lifecycle action.
type AddonOperation string

const (
	AddonInstall   AddonOperation = "install"
	AddonUninstall AddonOperation = "uninstall"
	AddonStatus    AddonOperation = "status"
)

// AddonOptions contains one monitoring add-on CLI invocation.
type AddonOptions struct {
	Operation             AddonOperation
	Name                  string
	Namespace             string
	Kubeconfig            string
	ValuesFile            string
	StorageClass          string
	GrafanaHost           string
	IngressClass          string
	ConfirmIngressWorking bool
	GrafanaAdminPassword  string
	ChartVersion          string
	CollectorChartVersion string
	CollectorValuesFile   string
	Retention             time.Duration
	ClusterName           string
	GrafanaNamespace      string
	SkipGrafanaDatasource bool
	Timeout               time.Duration
	Verbose               bool
}

// Validate rejects malformed or contradictory add-on options.
func (o AddonOptions) Validate() error {
	if o.Name != monitoring.Name && o.Name != logging.Name {
		return fmt.Errorf("unsupported add-on %q", o.Name)
	}
	if strings.TrimSpace(o.Namespace) == "" {
		return fmt.Errorf("namespace must not be empty")
	}
	if o.Timeout <= 0 {
		return fmt.Errorf("timeout must be greater than zero")
	}
	if o.GrafanaHost != "" && !o.ConfirmIngressWorking {
		return fmt.Errorf("--grafana-host requires --confirm-ingress-working")
	}
	if o.Name == logging.Name && (o.GrafanaHost != "" || o.GrafanaAdminPassword != "" || o.ConfirmIngressWorking) {
		return fmt.Errorf("Grafana ingress and admin password options apply only to the monitoring add-on")
	}
	if o.Retention < time.Hour || o.Retention%time.Hour != 0 {
		return fmt.Errorf("retention must be a whole number of hours and at least 1h")
	}
	if o.Operation != AddonInstall && (o.ValuesFile != "" || o.StorageClass != "" || o.GrafanaHost != "" || o.GrafanaAdminPassword != "" || o.CollectorValuesFile != "") {
		return fmt.Errorf("values, storage, ingress, and admin password options are install-only")
	}
	return nil
}

func newAddonsCommand(handler AddonHandler) *cobra.Command {
	command := &cobra.Command{Use: "addons", Short: "Manage independent day-2 cluster add-ons"}
	command.AddCommand(newAddonOperationCommand(AddonInstall, handler))
	command.AddCommand(newAddonOperationCommand(AddonUninstall, handler))
	command.AddCommand(newAddonOperationCommand(AddonStatus, handler))
	return command
}

func newAddonOperationCommand(operation AddonOperation, handler AddonHandler) *cobra.Command {
	opts := AddonOptions{Operation: operation, IngressClass: "traefik", Timeout: 15 * time.Minute, Retention: 72 * time.Hour, ClusterName: "local-k3s", GrafanaNamespace: logging.DefaultGrafanaNamespace}
	command := &cobra.Command{
		Use:   string(operation) + " NAME",
		Short: strings.ToUpper(string(operation[:1])) + string(operation[1:]) + " a day-2 add-on",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			if opts.Namespace == "" {
				if opts.Name == logging.Name {
					opts.Namespace = logging.DefaultNamespace
				} else {
					opts.Namespace = monitoring.DefaultNamespace
				}
			}
			if err := opts.Validate(); err != nil {
				return fmt.Errorf("validate add-on options: %w", err)
			}
			if handler == nil {
				return ErrAddonUnavailable
			}
			return handler(cmd.Context(), opts)
		},
	}
	flags := command.Flags()
	flags.StringVarP(&opts.Namespace, "namespace", "n", "", "dedicated add-on namespace (monitoring or logging by default)")
	flags.StringVar(&opts.Kubeconfig, "kubeconfig", "", "path to the kubeconfig file")
	flags.DurationVar(&opts.Timeout, "timeout", 15*time.Minute, "Helm operation and readiness timeout")
	flags.BoolVar(&opts.Verbose, "verbose", false, "enable verbose structured logging")
	flags.StringVar(&opts.GrafanaNamespace, "grafana-namespace", logging.DefaultGrafanaNamespace, "namespace in which the Loki Grafana datasource is managed")
	flags.BoolVar(&opts.SkipGrafanaDatasource, "skip-grafana-datasource", false, "do not manage the Loki datasource in Grafana")
	if operation == AddonInstall {
		flags.StringVarP(&opts.ValuesFile, "values", "f", "", "values file merged over low-footprint K3s defaults")
		flags.StringVar(&opts.StorageClass, "storage-class", "", "StorageClass for add-on PVCs (default cluster class if empty)")
		flags.StringVar(&opts.GrafanaHost, "grafana-host", "", "hostname for external Grafana ingress")
		flags.StringVar(&opts.IngressClass, "ingress-class", "traefik", "validated ingress class for Grafana")
		flags.BoolVar(&opts.ConfirmIngressWorking, "confirm-ingress-working", false, "confirm external ingress is intended; Traefik readiness is also checked")
		flags.StringVar(&opts.GrafanaAdminPassword, "grafana-admin-password", "", "Grafana admin password (randomly generated when empty; never printed)")
		flags.StringVar(&opts.ChartVersion, "chart-version", "", "override the primary monitoring or Loki chart version")
		flags.StringVar(&opts.CollectorChartVersion, "collector-chart-version", "", "override the Grafana Alloy chart version for logging")
		flags.StringVar(&opts.CollectorValuesFile, "collector-values", "", "Alloy values file merged over low-footprint defaults")
		flags.DurationVar(&opts.Retention, "retention", 72*time.Hour, "Loki log retention as a whole number of hours")
		flags.StringVar(&opts.ClusterName, "cluster-name", "local-k3s", "cluster label attached to logs by Alloy")
	}
	return command
}

func newAddonHandler(streams Streams) AddonHandler {
	return func(ctx context.Context, opts AddonOptions) error {
		level := slog.LevelInfo
		if opts.Verbose {
			level = slog.LevelDebug
		}
		logger := slog.New(slog.NewTextHandler(streams.ErrOut, &slog.HandlerOptions{Level: level}))
		resolved, err := config.NewKubeconfigResolver().Resolve(ctx, opts.Kubeconfig)
		if err != nil {
			return fmt.Errorf("add-on configuration: %w", err)
		}
		typed, err := kubernetes.NewForConfig(resolved.Config)
		if err != nil {
			return fmt.Errorf("create Kubernetes client: %w", err)
		}
		namespaceEngine, err := deployer.NewForConfig(resolved.Config)
		if err != nil {
			return fmt.Errorf("create namespace manager: %w", err)
		}
		helm, err := helmclient.New(resolved.Config, opts.Namespace, func(format string, values ...interface{}) {
			logger.DebugContext(ctx, fmt.Sprintf(format, values...), "component", "helm")
		})
		if err != nil {
			return err
		}
		monitoringInstaller, err := monitoring.New(typed, namespaceEngine, helm)
		if err != nil {
			return err
		}
		loggingInstaller, err := logging.New(typed, namespaceEngine, helm)
		if err != nil {
			return err
		}
		registry, err := addons.NewRegistry(map[string]addons.Installer{monitoring.Name: monitoringInstaller, logging.Name: loggingInstaller})
		if err != nil {
			return err
		}
		installer, err := registry.Installer(opts.Name)
		if err != nil {
			return err
		}

		switch opts.Operation {
		case AddonInstall:
			result, runErr := installer.Install(ctx, addons.InstallOptions{Namespace: opts.Namespace, Timeout: opts.Timeout, ValuesFile: opts.ValuesFile, Settings: map[string]string{
				"chart-version": opts.ChartVersion, "storage-class": opts.StorageClass, "grafana-host": opts.GrafanaHost,
				"ingress-class": opts.IngressClass, "confirm-ingress": fmt.Sprintf("%t", opts.ConfirmIngressWorking), "admin-password": opts.GrafanaAdminPassword,
				"collector-chart-version": opts.CollectorChartVersion, "collector-values": opts.CollectorValuesFile,
				"retention": opts.Retention.String(), "cluster-name": opts.ClusterName, "grafana-namespace": opts.GrafanaNamespace,
				"skip-grafana-datasource": fmt.Sprintf("%t", opts.SkipGrafanaDatasource),
			}})
			if runErr != nil {
				return runErr
			}
			printAddonResult(streams, result)
			if opts.Name == monitoring.Name {
				fmt.Fprintf(streams.Out, "retrieve Grafana admin password: %s\n", monitoring.GrafanaSecretRetrievalCommand(opts.Namespace))
			} else {
				fmt.Fprintln(streams.Out, "query logs in Grafana Explore with a selector such as {namespace=\"default\"}")
			}
		case AddonUninstall:
			result, runErr := installer.Uninstall(ctx, addons.UninstallOptions{Namespace: opts.Namespace, Timeout: opts.Timeout, Settings: map[string]string{
				"grafana-namespace": opts.GrafanaNamespace, "skip-grafana-datasource": fmt.Sprintf("%t", opts.SkipGrafanaDatasource),
			}})
			if runErr != nil {
				return runErr
			}
			printAddonResult(streams, result)
		case AddonStatus:
			status, runErr := installer.Status(ctx, opts.Namespace)
			if runErr != nil {
				return runErr
			}
			fmt.Fprintf(streams.Out, "%s release %s/%s revision=%d status=%s\n", status.Name, status.Namespace, status.Release, status.Revision, status.State)
		default:
			return fmt.Errorf("unsupported add-on operation %q", opts.Operation)
		}
		return nil
	}
}

func printAddonResult(streams Streams, result *addons.Result) {
	for _, warning := range result.Warnings {
		fmt.Fprintf(streams.ErrOut, "warning: %s\n", warning)
	}
	fmt.Fprintf(streams.Out, "%s release %s/%s revision=%d status=%s\n", result.Name, result.Namespace, result.Release, result.Revision, result.Status)
}
