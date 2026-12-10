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

func TestHasCiliumSupportV2(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2",
			APIResources: []metav1.APIResource{
				{Name: "ciliumnodes"},
				{Name: "ciliumnodeconfigs"},
			},
		},
	})
	if !HasCiliumSupport(d, logr.Discard()) {
		t.Fatal("expected Cilium support detected via cilium.io/v2")
	}
}

func TestHasCiliumSupportV2Alpha1Fallback(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2alpha1",
			APIResources: []metav1.APIResource{
				{Name: "ciliumnodeconfigs"},
			},
		},
	})
	if !HasCiliumSupport(d, logr.Discard()) {
		t.Fatal("expected Cilium support detected via cilium.io/v2alpha1")
	}
}

func TestHasCiliumSupportFalseWhenResourceMissing(t *testing.T) {
	d := newFakeDiscovery([]*metav1.APIResourceList{
		{
			GroupVersion: "cilium.io/v2",
			APIResources: []metav1.APIResource{
				{Name: "ciliumnodes"},
			},
		},
	})
	if HasCiliumSupport(d, logr.Discard()) {
		t.Fatal("expected Cilium support not detected without ciliumnodeconfigs")
	}
}

func TestHasCiliumSupportFalseWithoutCilium(t *testing.T) {
	d := newFakeDiscovery(nil)
	if HasCiliumSupport(d, logr.Discard()) {
		t.Fatal("expected Cilium support not detected without Cilium CRDs")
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
