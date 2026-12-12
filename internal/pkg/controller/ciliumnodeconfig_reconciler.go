package controller

import (
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/stakater/Reloader/internal/pkg/cilium"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/pkg/config"
	"github.com/stakater/Reloader/pkg/matcher"
)

// CiliumNodeConfigReconciler watches CiliumNodeConfigs and triggers workload reloads.
type CiliumNodeConfigReconciler = ResourceReconciler[*cilium.CiliumNodeConfig]

// NewCiliumNodeConfigReconciler creates a new CiliumNodeConfigReconciler with the given dependencies.
func NewCiliumNodeConfigReconciler(deps ResourceReconcilerDeps) *CiliumNodeConfigReconciler {
	return NewResourceReconciler(
		deps,
		ResourceConfig[*cilium.CiliumNodeConfig]{
			ResourceType: matcher.ResourceTypeCiliumNodeConfig,
			NewResource:  func() *cilium.CiliumNodeConfig { return &cilium.CiliumNodeConfig{} },
			CreateChange: func(cnc *cilium.CiliumNodeConfig, eventType reload.EventType) reload.ResourceChange {
				return reload.CiliumNodeConfigChange{
					Name:        cnc.Name,
					Namespace:   cnc.Namespace,
					Annotations: cnc.Annotations,
					// Deep copy: cnc may be the object the informer cache holds, and
					// the spec value alone still shares the defaults map and the
					// node selector pointer with it.
					Spec:      *cnc.Spec.DeepCopy(),
					EventType: eventType,
				}
			},
			CreatePredicates: func(cfg *config.Config, hasher *reload.Hasher) predicate.Predicate {
				return reload.CiliumNodeConfigPredicates(cfg, hasher)
			},
			// A deleted CiliumNodeConfig is reported to the reconciler as a missing
			// object, so its spec - including the node selector saying which nodes it
			// applied to - is unknown. Restarting on delete would therefore have to
			// delete the pods of every annotated workload in the namespace, on every
			// node, which is far wider than the change the user made. Cilium reverts
			// the agent config on its own when the resource goes away, so the delete
			// is skipped; a workload that needs to pick the reverted config up should
			// be restarted by editing the resource before removing it.
			SkipOnNotFound: true,
		},
	)
}

// SetupCiliumNodeConfigReconciler sets up a CiliumNodeConfig reconciler with the manager.
func SetupCiliumNodeConfigReconciler(mgr ctrl.Manager, r *CiliumNodeConfigReconciler) error {
	return r.SetupWithManager(mgr, &cilium.CiliumNodeConfig{})
}

var _ reconcile.Reconciler = &CiliumNodeConfigReconciler{}
