package helmclient

import (
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"k8s.io/client-go/rest"
)

func TestInstallActionDoesNotIncludePreinstalledCRDsInReleaseManifest(t *testing.T) {
	t.Parallel()
	configuration := &action.Configuration{}
	opts := Options{ReleaseName: "monitoring", Timeout: 15 * time.Minute, Atomic: true}
	install := newInstallAction(configuration, "monitoring", opts)

	if install.IncludeCRDs {
		t.Fatal("IncludeCRDs = true; Helm would try to adopt CRDs it already installed through its special CRD path")
	}
	if install.ReleaseName != "monitoring" || install.Namespace != "monitoring" || !install.Atomic || !install.Wait || !install.WaitForJobs {
		t.Fatalf("install action = %#v", install)
	}
}

func TestRESTClientGetterReusesDiscoveryAndMapperCaches(t *testing.T) {
	t.Parallel()
	getter := newRESTClientGetter(&rest.Config{Host: "https://127.0.0.1:6443"}, "monitoring")

	discoveryOne, err := getter.ToDiscoveryClient()
	if err != nil {
		t.Fatalf("first ToDiscoveryClient() error = %v", err)
	}
	discoveryTwo, err := getter.ToDiscoveryClient()
	if err != nil {
		t.Fatalf("second ToDiscoveryClient() error = %v", err)
	}
	if discoveryOne != discoveryTwo {
		t.Fatal("ToDiscoveryClient() returned different caches; Helm invalidation would not reach its active cache")
	}

	mapperOne, err := getter.ToRESTMapper()
	if err != nil {
		t.Fatalf("first ToRESTMapper() error = %v", err)
	}
	mapperTwo, err := getter.ToRESTMapper()
	if err != nil {
		t.Fatalf("second ToRESTMapper() error = %v", err)
	}
	if mapperOne != mapperTwo {
		t.Fatal("ToRESTMapper() returned different mappers; Helm reset would not reach its active mapper")
	}
}
