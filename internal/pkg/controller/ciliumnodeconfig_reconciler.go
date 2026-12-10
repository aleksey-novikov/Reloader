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
					Spec:        cnc.Spec,
					EventType:   eventType,
				}
			},
			CreatePredicates: func(cfg *config.Config, hasher *reload.Hasher) predicate.Predicate {
				return reload.CiliumNodeConfigPredicates(cfg, hasher)
			},
		},
	)
}

// SetupCiliumNodeConfigReconciler sets up a CiliumNodeConfig reconciler with the manager.
func SetupCiliumNodeConfigReconciler(mgr ctrl.Manager, r *CiliumNodeConfigReconciler) error {
	return r.SetupWithManager(mgr, &cilium.CiliumNodeConfig{})
}

var _ reconcile.Reconciler = &CiliumNodeConfigReconciler{}
