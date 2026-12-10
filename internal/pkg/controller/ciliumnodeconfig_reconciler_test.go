package controller_test

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/stakater/Reloader/internal/pkg/cilium"
	"github.com/stakater/Reloader/internal/pkg/controller"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/internal/pkg/testutil"
	"github.com/stakater/Reloader/pkg/config"
)

// newCiliumNodeConfigReconciler creates a CiliumNodeConfigReconciler for testing
// and returns the fake client alongside it for assertions.
func newCiliumNodeConfigReconciler(
	t *testing.T,
	cfg *config.Config,
	objects ...client.Object,
) (*controller.CiliumNodeConfigReconciler, client.Client) {
	t.Helper()
	deps := newTestDeps(t, cfg)
	for _, obj := range objects {
		deps.client = deps.client.WithObjects(obj)
	}
	cl := deps.client.Build()

	return controller.NewCiliumNodeConfigReconciler(
		controller.ResourceReconcilerDeps{
			Client:        cl,
			Log:           deps.log,
			Config:        deps.cfg,
			ReloadService: deps.reloadService,
			Registry:      deps.registry,
			Collectors:    deps.collectors,
			EventRecorder: deps.eventRecorder,
			WebhookClient: deps.webhookClient,
			Alerter:       deps.alerter,
			PauseHandler:  reload.NewPauseHandler(cfg),
		},
	), cl
}

func newTestCiliumNodeConfig(name, namespace string, defaults map[string]string) *cilium.CiliumNodeConfig {
	return &cilium.CiliumNodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: cilium.CiliumNodeConfigSpec{
			Defaults:     defaults,
			NodeSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"io.cilium.k8s.policy.cluster": "default"}},
		},
	}
}

// TestCiliumNodeConfigReconciler_NotFound ensures reconciling a nonexistent
// CiliumNodeConfig returns cleanly without error.
func TestCiliumNodeConfigReconciler_NotFound(t *testing.T) {
	cfg := config.NewDefault()
	reconciler, _ := newCiliumNodeConfigReconciler(t, cfg)
	assertReconcileSuccess(t, reconciler, reconcileRequest("nonexistent", "default"))
}

// TestCiliumNodeConfigReconciler_MatchingDeployment_AutoAnnotation tests the
// happy path: a CiliumNodeConfig update reloads a deployment annotated with the
// CiliumNodeConfig auto annotation, injecting STAKATER_MY_CNC_CILIUMNODECONFIG.
func TestCiliumNodeConfigReconciler_MatchingDeployment_AutoAnnotation(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	cnc := newTestCiliumNodeConfig("my-cnc", "default", map[string]string{"enable-bgp-control-plane": "true"})

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !deploymentHasEnvVar(t, cl, "test-deployment", "default", "STAKATER_MY_CNC_CILIUMNODECONFIG") {
		t.Error("expected STAKATER_MY_CNC_CILIUMNODECONFIG env var on deployment")
	}
}

// TestCiliumNodeConfigReconciler_MatchingDeployment_NamedAnnotation verifies the
// explicit name-based annotation reloads only the annotated workload.
func TestCiliumNodeConfigReconciler_MatchingDeployment_NamedAnnotation(t *testing.T) {
	cfg := config.NewDefault()

	annotated := testutil.NewDeployment("annotated", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigReload: "my-cnc",
	})
	unannotated := testutil.NewDeployment("unannotated", "default", nil)
	cnc := newTestCiliumNodeConfig("my-cnc", "default", map[string]string{"enable-l7-proxy": "true"})

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, annotated, unannotated, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !deploymentHasEnvVar(t, cl, "annotated", "default", "STAKATER_MY_CNC_CILIUMNODECONFIG") {
		t.Error("expected annotated deployment to be reloaded")
	}
	if deploymentHasEnvVar(t, cl, "unannotated", "default", "STAKATER_MY_CNC_CILIUMNODECONFIG") {
		t.Error("expected unannotated deployment not to be reloaded")
	}
}

// TestCiliumNodeConfigReconciler_OtherNamespaceNotMatched verifies that a
// CiliumNodeConfig in another namespace does not reload a workload elsewhere
// that uses the auto annotation.
func TestCiliumNodeConfigReconciler_OtherNamespaceNotMatched(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	cnc := newTestCiliumNodeConfig("my-cnc", "other", map[string]string{"enable-l7-proxy": "true"})

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "other"))

	if deploymentHasEnvVar(t, cl, "test-deployment", "default", "STAKATER_MY_CNC_CILIUMNODECONFIG") {
		t.Error("expected workload in another namespace not to be reloaded")
	}
}

// deploymentHasEnvVar reports whether the deployment's first container has the env var set.
func deploymentHasEnvVar(t *testing.T, cl client.Client, name, namespace, envName string) bool {
	t.Helper()

	updated := &appsv1.Deployment{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: namespace}, updated); err != nil {
		t.Fatalf("failed to get deployment %s: %v", name, err)
	}
	if len(updated.Spec.Template.Spec.Containers) == 0 {
		t.Fatalf("deployment %s has no containers", name)
	}
	for _, env := range updated.Spec.Template.Spec.Containers[0].Env {
		if env.Name == envName && env.Value != "" {
			return true
		}
	}

	return false
}
