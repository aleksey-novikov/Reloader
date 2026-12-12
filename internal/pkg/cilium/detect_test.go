package cilium

import (
	"testing"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fake "k8s.io/client-go/discovery/fake"
	clienttesting "k8s.io/client-go/testing"
)

func newFakeDiscovery(resources []*metav1.APIResourceList) *fake.FakeDiscovery {
	return &fake.FakeDiscovery{
		Fake: &clienttesting.Fake{Resources: resources},
	}
}

func TestDetectAPIVersionPrefersV2(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2alpha1",
			APIResources: []metav1.APIResource{{Name: "ciliumnodeconfigs"}},
		},
		{
			GroupVersion: "cilium.io/v2",
			APIResources: []metav1.APIResource{{Name: "ciliumnodeconfigs"}},
		},
	})
	version, ok := DetectAPIVersion(d, logr.Discard())
	if !ok || version != APIVersionV2 {
		t.Fatalf("DetectAPIVersion = (%q, %v), want (%q, true)", version, ok, APIVersionV2)
	}
}

func TestDetectAPIVersionFallsBackToV2Alpha1(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2alpha1",
			APIResources: []metav1.APIResource{{Name: "ciliumnodeconfigs"}},
		},
	})
	version, ok := DetectAPIVersion(d, logr.Discard())
	if !ok || version != APIVersionV2Alpha1 {
		t.Fatalf("DetectAPIVersion = (%q, %v), want (%q, true)", version, ok, APIVersionV2Alpha1)
	}
}

func TestDetectAPIVersionNotFound(t *testing.T) {
	version, ok := DetectAPIVersion(newFakeDiscovery(nil), logr.Discard())
	if ok || version != "" {
		t.Fatalf("DetectAPIVersion = (%q, %v), want (\"\", false)", version, ok)
	}
}

// A cluster running Cilium but without the CiliumNodeConfig CRD must not enable the
// integration, otherwise the informer would fail on every list.
func TestDetectAPIVersionOtherCiliumResourcesOnly(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2",
			APIResources: []metav1.APIResource{{Name: "ciliumnodes"}},
		},
	})
	version, ok := DetectAPIVersion(d, logr.Discard())
	if ok || version != "" {
		t.Fatalf("DetectAPIVersion = (%q, %v), want (\"\", false)", version, ok)
	}
}
