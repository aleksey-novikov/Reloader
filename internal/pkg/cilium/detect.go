// Package cilium provides detection of the Cilium CRDs and a minimal local
// type for the CiliumNodeConfig resource.
package cilium

import (
	"github.com/go-logr/logr"
	"k8s.io/client-go/discovery"
)

// DetectAPIVersion returns the Cilium API version that serves
// ciliumnodeconfigs in this cluster. cilium.io/v2 is preferred (it is the
// storage version from Cilium 1.16 on), with cilium.io/v2alpha1 as a fallback
// for older clusters. The second return value reports whether the resource was
// found at all.
func DetectAPIVersion(client discovery.DiscoveryInterface, log logr.Logger) (string, bool) {
	for _, version := range []string{APIVersionV2, APIVersionV2Alpha1} {
		groupVersion := APIGroup + "/" + version
		resources, err := client.ServerResourcesForGroupVersion(groupVersion)
		if err != nil {
			log.V(1).Info("Cilium API not available", "groupVersion", groupVersion, "error", err)
			continue
		}

		for _, r := range resources.APIResources {
			if r.Name == CiliumNodeConfigResource {
				log.Info("Cilium detected, enabling CiliumNodeConfig support", "groupVersion", groupVersion)
				return version, true
			}
		}

		log.V(1).Info("CiliumNodeConfig resource not found", "groupVersion", groupVersion)
	}

	return "", false
}

// HasCiliumSupport reports whether the cluster serves the Cilium
// ciliumnodeconfigs resource.
func HasCiliumSupport(client discovery.DiscoveryInterface, log logr.Logger) bool {
	_, ok := DetectAPIVersion(client, log)
	return ok
}
