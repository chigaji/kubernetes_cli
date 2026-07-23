// Package addons defines the extension point for independently managed,
// day-2 cluster add-ons.
package addons

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// InstallOptions contains settings shared by all add-on installers.
type InstallOptions struct {
	Namespace  string
	Timeout    time.Duration
	ValuesFile string
	Settings   map[string]string
}

// UninstallOptions contains settings shared by all add-on uninstallers.
type UninstallOptions struct {
	Namespace string
	Timeout   time.Duration
	Settings  map[string]string
}

// Result describes a completed add-on operation without exposing credentials.
type Result struct {
	Name      string
	Namespace string
	Release   string
	Revision  int
	Status    string
	Warnings  []string
}

// Status describes the currently recorded Helm release state for an add-on.
type Status struct {
	Name      string
	Namespace string
	Release   string
	Revision  int
	State     string
}

// Installer manages one named cluster add-on.
type Installer interface {
	Install(ctx context.Context, opts InstallOptions) (*Result, error)
	Uninstall(ctx context.Context, opts UninstallOptions) (*Result, error)
	Status(ctx context.Context, namespace string) (*Status, error)
}

// Registry makes add-on command dispatch extensible without coupling add-ons
// to the Compose conversion pipeline.
type Registry struct {
	installers map[string]Installer
}

// NewRegistry creates a registry from named installers.
func NewRegistry(installers map[string]Installer) (*Registry, error) {
	if len(installers) == 0 {
		return nil, errors.New("at least one add-on installer is required")
	}
	copyOf := make(map[string]Installer, len(installers))
	for name, installer := range installers {
		if name == "" || installer == nil {
			return nil, errors.New("add-on names and installers must not be empty")
		}
		copyOf[name] = installer
	}
	return &Registry{installers: copyOf}, nil
}

// Installer returns the registered implementation for name.
func (r *Registry) Installer(name string) (Installer, error) {
	if r == nil {
		return nil, errors.New("add-on registry is not configured")
	}
	installer, ok := r.installers[name]
	if !ok {
		return nil, fmt.Errorf("unsupported add-on %q (available: %v)", name, r.Names())
	}
	return installer, nil
}

// Names returns registered add-on names in deterministic order.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.installers))
	for name := range r.installers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
