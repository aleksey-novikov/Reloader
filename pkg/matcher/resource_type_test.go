package matcher

import (
	"testing"

	"github.com/stakater/Reloader/pkg/config"
)

func TestResourceType_Kind(t *testing.T) {
	tests := []struct {
		resourceType ResourceType
		want         string
	}{
		{ResourceTypeConfigMap, "ConfigMap"},
		{ResourceTypeSecret, "Secret"},
		{ResourceType("unknown"), "unknown"},
		{ResourceType("custom"), "custom"},
	}

	for _, tt := range tests {
		t.Run(
			string(tt.resourceType), func(t *testing.T) {
				got := tt.resourceType.Kind()
				if got != tt.want {
					t.Errorf("ResourceType(%q).Kind() = %v, want %v", tt.resourceType, got, tt.want)
				}
			},
		)
	}
}

func TestResourceTypeSecretProviderClassKind(t *testing.T) {
	if got := ResourceTypeSecretProviderClass.Kind(); got != "SecretProviderClass" {
		t.Fatalf("Kind() = %q, want SecretProviderClass", got)
	}
	if string(ResourceTypeSecretProviderClass) != "secretproviderclass" {
		t.Fatalf("value = %q, want secretproviderclass", ResourceTypeSecretProviderClass)
	}
}

func TestResourceTypeCiliumNodeConfigKind(t *testing.T) {
	if got := ResourceTypeCiliumNodeConfig.Kind(); got != "CiliumNodeConfig" {
		t.Fatalf("Kind() = %q, want CiliumNodeConfig", got)
	}
	if string(ResourceTypeCiliumNodeConfig) != "ciliumnodeconfig" {
		t.Fatalf("value = %q, want ciliumnodeconfig", ResourceTypeCiliumNodeConfig)
	}
}

func TestResourceType_Plural(t *testing.T) {
	tests := []struct {
		name         string
		resourceType ResourceType
		want         string
	}{
		{"configmap", ResourceTypeConfigMap, "configmaps"},
		{"secret", ResourceTypeSecret, "secrets"},
		{"secretproviderclass", ResourceTypeSecretProviderClass, "secretproviderclasses"},
		{"ciliumnodeconfig", ResourceTypeCiliumNodeConfig, "ciliumnodeconfigs"},
		{"unknown", ResourceType("unknown"), "unknowns"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.resourceType.Plural(); got != tt.want {
				t.Errorf("ResourceType(%q).Plural() = %q, want %q", tt.resourceType, got, tt.want)
			}
		})
	}
}

// Every ResourceType must be spellable in --resources-to-ignore, which validates its
// values against config.KnownResources.
func TestResourceTypePluralsAreKnownResources(t *testing.T) {
	known := config.KnownResources()
	for _, resourceType := range []ResourceType{
		ResourceTypeConfigMap,
		ResourceTypeSecret,
		ResourceTypeSecretProviderClass,
		ResourceTypeCiliumNodeConfig,
	} {
		plural := resourceType.Plural()
		found := false
		for _, name := range known {
			if name == plural {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Plural() = %q is not accepted by --resources-to-ignore (known: %v)", plural, known)
		}
	}
}
