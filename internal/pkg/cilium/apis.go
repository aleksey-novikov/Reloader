// Package cilium contains a minimal local mirror of the Cilium CiliumNodeConfig
// API (cilium.io). Only the fields Reloader needs are modelled, so the types can
// be used with a typed client without depending on the Cilium module.
package cilium

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// APIGroup is the API group of every Cilium resource.
	APIGroup = "cilium.io"

	// CiliumNodeConfigKind is the kind of the CiliumNodeConfig resource.
	CiliumNodeConfigKind = "CiliumNodeConfig"

	// CiliumNodeConfigResource is the plural resource name of CiliumNodeConfig.
	CiliumNodeConfigResource = "ciliumnodeconfigs"
)

// API versions CiliumNodeConfig is served by. It was introduced in
// cilium.io/v2alpha1 and moved to cilium.io/v2 (the storage version) in Cilium
// 1.16, where v2alpha1 was deprecated.
const (
	APIVersionV2       = "v2"
	APIVersionV2Alpha1 = "v2alpha1"
)

// SchemeGroupVersion is the group/version of the preferred CiliumNodeConfig
// version. The same types serve both cilium.io/v2 and cilium.io/v2alpha1.
var SchemeGroupVersion = schema.GroupVersion{Group: APIGroup, Version: APIVersionV2}

// Resource returns the pluralized resource name in Cilium's API group.
func Resource(resource string) schema.GroupResource {
	return SchemeGroupVersion.WithResource(resource).GroupResource()
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CiliumNodeConfig is a collection of key-value pairs that Cilium applies as
// agent configuration to the nodes selected by the spec.
type CiliumNodeConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec CiliumNodeConfigSpec `json:"spec,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CiliumNodeConfigList is a list of CiliumNodeConfig resources.
type CiliumNodeConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []CiliumNodeConfig `json:"items"`
}

// CiliumNodeConfigSpec is the specification of a CiliumNodeConfig.
type CiliumNodeConfigSpec struct {
	// Defaults contains the configuration key-value pairs applied to selected nodes.
	Defaults map[string]string `json:"defaults,omitempty"`

	// NodeSelector selects the nodes the configuration is applied to. An empty
	// or missing selector matches every node.
	NodeSelector *metav1.LabelSelector `json:"nodeSelector,omitempty"`
}

func (in *CiliumNodeConfig) DeepCopyInto(out *CiliumNodeConfig) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
}

func (in *CiliumNodeConfig) DeepCopy() *CiliumNodeConfig {
	if in == nil {
		return nil
	}
	out := new(CiliumNodeConfig)
	in.DeepCopyInto(out)
	return out
}

func (in *CiliumNodeConfig) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *CiliumNodeConfigList) DeepCopyInto(out *CiliumNodeConfigList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		in, out := &in.Items, &out.Items
		*out = make([]CiliumNodeConfig, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

func (in *CiliumNodeConfigList) DeepCopy() *CiliumNodeConfigList {
	if in == nil {
		return nil
	}
	out := new(CiliumNodeConfigList)
	in.DeepCopyInto(out)
	return out
}

func (in *CiliumNodeConfigList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

func (in *CiliumNodeConfigSpec) DeepCopyInto(out *CiliumNodeConfigSpec) {
	*out = *in
	if in.Defaults != nil {
		in, out := &in.Defaults, &out.Defaults
		*out = make(map[string]string, len(*in))
		for key, val := range *in {
			(*out)[key] = val
		}
	}
	if in.NodeSelector != nil {
		in, out := &in.NodeSelector, &out.NodeSelector
		*out = new(metav1.LabelSelector)
		(*in).DeepCopyInto(*out)
	}
}

func (in *CiliumNodeConfigSpec) DeepCopy() *CiliumNodeConfigSpec {
	if in == nil {
		return nil
	}
	out := new(CiliumNodeConfigSpec)
	in.DeepCopyInto(out)
	return out
}

// GroupVersionKind returns the GVK CiliumNodeConfig is watched as for the given
// API version.
func GroupVersionKind(version string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: APIGroup, Version: version, Kind: CiliumNodeConfigKind}
}

// AddToScheme registers the Cilium types with a runtime scheme using the
// preferred API version.
func AddToScheme(scheme *runtime.Scheme) error {
	return AddToSchemeForVersion(scheme, APIVersionV2)
}

// AddToSchemeForVersion registers CiliumNodeConfig for a single API version.
// Only one version may be registered per scheme: registering the same Go type
// for several GVKs makes the typed client refuse to guess which one to use.
func AddToSchemeForVersion(scheme *runtime.Scheme, version string) error {
	gv := schema.GroupVersion{Group: APIGroup, Version: version}
	scheme.AddKnownTypes(gv, &CiliumNodeConfig{}, &CiliumNodeConfigList{})
	metav1.AddToGroupVersion(scheme, gv)

	return nil
}
