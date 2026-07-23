package cli

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/chigaji/kubernetes-cli/pkg/deployer"
	"github.com/chigaji/kubernetes-cli/pkg/diagnostic"
	"github.com/chigaji/kubernetes-cli/pkg/pipeline"
)

func newPipelineHandler(streams Streams) Handler {
	return func(ctx context.Context, options Options) error {
		level := slog.LevelInfo
		if options.Verbose {
			level = slog.LevelDebug
		}
		logger := slog.New(slog.NewTextHandler(streams.ErrOut, &slog.HandlerOptions{Level: level}))
		observer := &terminalObserver{streams: streams}
		runner, err := pipeline.NewDefault(observer, logger)
		if err != nil {
			return err
		}
		replicas, err := ParseReplicaOverrides(options.ReplicaOverrides)
		if err != nil {
			return err
		}
		result, err := runner.Run(ctx, pipeline.Options{
			ComposePath: options.ComposePath, OutputDirectory: options.OutputDirectory,
			Namespace: options.Namespace, Domain: options.Domain, Kubeconfig: options.Kubeconfig,
			ReplicaOverrides: replicas, DryRun: pipeline.DryRunMode(options.DryRun), Deploy: options.Deploy,
			Redact: options.Redact, ForceConflicts: options.ForceConflicts,
			Timeout: options.Timeout, NamespaceTimeout: options.NamespaceTimeout,
		})
		if result != nil && result.Render != nil {
			for _, file := range result.Render.Files {
				fmt.Fprintf(streams.Out, "rendered %d resources to %s\n", len(file.Resources), file.Path)
				if file.Redacted {
					fmt.Fprintln(streams.Out, "rendered Secret values are redacted; the on-disk manifest is for review only")
				}
			}
		}
		if err != nil {
			return err
		}
		if result.Preflight != nil {
			fmt.Fprintf(streams.Out, "server-side preflight validated %d resources\n", len(result.Preflight.Results))
		}
		if result.Apply != nil {
			fmt.Fprintf(streams.Out, "applied %d resources\n", len(result.Apply.Results))
		}
		return nil
	}
}

type terminalObserver struct {
	streams Streams
}

func (o *terminalObserver) Diagnostic(item diagnostic.Diagnostic) {
	location := item.FieldPath
	if item.File != "" && item.Line > 0 {
		location = fmt.Sprintf("%s:%d:%d", item.File, item.Line, item.Column)
	}
	fmt.Fprintf(o.streams.ErrOut, "%s %s: %s", item.Severity, item.Code, item.Message)
	if location != "" {
		fmt.Fprintf(o.streams.ErrOut, " (%s)", location)
	}
	if item.Suggestion != "" {
		fmt.Fprintf(o.streams.ErrOut, "; %s", item.Suggestion)
	}
	fmt.Fprintln(o.streams.ErrOut)
}

func (o *terminalObserver) Status(event deployer.StatusEvent) {
	fmt.Fprintf(o.streams.Out, "%s %s/%s %s", event.Identity.Kind, event.Identity.Namespace, event.Identity.Name, event.Phase)
	if event.Desired > 0 {
		fmt.Fprintf(o.streams.Out, " (%d/%d ready)", event.Ready, event.Desired)
	}
	if event.Reason != "" {
		fmt.Fprintf(o.streams.Out, ": %s", event.Reason)
	}
	fmt.Fprintln(o.streams.Out)
}
