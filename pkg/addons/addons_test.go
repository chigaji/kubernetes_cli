package addons

import (
	"context"
	"testing"
)

type stubInstaller struct{}

func (stubInstaller) Install(context.Context, InstallOptions) (*Result, error) {
	return &Result{}, nil
}
func (stubInstaller) Uninstall(context.Context, UninstallOptions) (*Result, error) {
	return &Result{}, nil
}
func (stubInstaller) Status(context.Context, string) (*Status, error) { return &Status{}, nil }

func TestRegistryReturnsSortedNamesAndInstaller(t *testing.T) {
	t.Parallel()
	registry, err := NewRegistry(map[string]Installer{"monitoring": stubInstaller{}, "cert-manager": stubInstaller{}})
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	if got := registry.Names(); len(got) != 2 || got[0] != "cert-manager" || got[1] != "monitoring" {
		t.Fatalf("Names() = %v", got)
	}
	if _, err := registry.Installer("monitoring"); err != nil {
		t.Fatalf("Installer() error = %v", err)
	}
	if _, err := registry.Installer("unknown"); err == nil {
		t.Fatal("Installer(unknown) error = nil")
	}
}
