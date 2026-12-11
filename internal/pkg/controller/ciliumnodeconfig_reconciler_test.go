package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
			APIReader:     cl,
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

// newTestCiliumNodeConfig creates a CiliumNodeConfig named "my-cnc" in the given
// namespace. A nil nodeSelector means the resource applies to every node.
func newTestCiliumNodeConfig(
	namespace string,
	defaults map[string]string,
	nodeSelector *metav1.LabelSelector,
) *cilium.CiliumNodeConfig {
	return &cilium.CiliumNodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "my-cnc", Namespace: namespace},
		Spec: cilium.CiliumNodeConfigSpec{
			Defaults:     defaults,
			NodeSelector: nodeSelector,
		},
	}
}

func ciliumNodeSelector() *metav1.LabelSelector {
	return &metav1.LabelSelector{MatchLabels: map[string]string{"pool": "cilium"}}
}

// newTestNode creates a node carrying the given labels.
func newTestNode(name string, nodeLabels map[string]string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: nodeLabels},
	}
}

// newOwnedPod creates a running "default"-namespace pod on a node, owned by the given owner.
func newOwnedPod(name, node string, owner metav1.OwnerReference) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{owner},
		},
		Spec:   corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "main", Image: "nginx"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func ownerRef(kind, name string, uid types.UID) metav1.OwnerReference {
	return metav1.OwnerReference{APIVersion: "apps/v1", Kind: kind, Name: name, UID: uid}
}

// TestCiliumNodeConfigReconciler_NotFound ensures reconciling a nonexistent
// CiliumNodeConfig returns cleanly without error.
func TestCiliumNodeConfigReconciler_NotFound(t *testing.T) {
	cfg := config.NewDefault()
	reconciler, _ := newCiliumNodeConfigReconciler(t, cfg)
	assertReconcileSuccess(t, reconciler, reconcileRequest("nonexistent", "default"))
}

// TestCiliumNodeConfigReconciler_MatchingDeployment_AutoAnnotation tests the happy
// path: a CiliumNodeConfig update restarts the pods of a deployment annotated with
// the CiliumNodeConfig auto annotation, without touching its pod template.
func TestCiliumNodeConfigReconciler_MatchingDeployment_AutoAnnotation(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "test-deployment-abc",
			Namespace:       "default",
			UID:             "rs-1",
			OwnerReferences: []metav1.OwnerReference{ownerRef("Deployment", "test-deployment", "deploy-1")},
		},
	}
	pod := newOwnedPod(
		"test-deployment-abc-1",
		"node-1",
		ownerRef("ReplicaSet", "test-deployment-abc", "rs-1"),
	)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-bgp-control-plane": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, rs, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "test-deployment-abc-1") {
		t.Error("expected pod of matched deployment to be deleted")
	}
	if deploymentHasPodTemplateAnnotation(t, cl, "test-deployment", cfg.Annotations.LastReloadedFrom) {
		t.Error("expected pod template of deployment not to be changed")
	}
	if !workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected restart marker on deployment")
	}
}

// TestCiliumNodeConfigReconciler_MatchingDeployment_NamedAnnotation verifies the
// explicit name-based annotation restarts only the annotated workload.
func TestCiliumNodeConfigReconciler_MatchingDeployment_NamedAnnotation(t *testing.T) {
	cfg := config.NewDefault()

	annotated := testutil.NewDeployment("annotated", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigReload: "my-cnc",
	})
	annotated.UID = "deploy-annotated"
	unannotated := testutil.NewDeployment("unannotated", "default", nil)
	unannotated.UID = "deploy-unannotated"

	annotatedPod := newOwnedPod(
		"annotated-1", "node-1", ownerRef("Deployment", "annotated", "deploy-annotated"),
	)
	unannotatedPod := newOwnedPod(
		"unannotated-1", "node-1", ownerRef("Deployment", "unannotated", "deploy-unannotated"),
	)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, annotated, unannotated, annotatedPod, unannotatedPod,
		newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "annotated-1") {
		t.Error("expected pod of annotated deployment to be deleted")
	}
	if !podStillExists(t, cl, "unannotated-1") {
		t.Error("expected pod of unannotated deployment not to be deleted")
	}
}

// TestCiliumNodeConfigReconciler_NodeSelectorRestrictsPods verifies that only the
// pods running on a node matched by spec.nodeSelector are restarted.
func TestCiliumNodeConfigReconciler_NodeSelectorRestrictsPods(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	matched := newOwnedPod(
		"pod-matched", "node-cilium", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	unmatched := newOwnedPod(
		"pod-unmatched", "node-other", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, matched, unmatched,
		newTestNode("node-cilium", map[string]string{"pool": "cilium"}),
		newTestNode("node-other", map[string]string{"pool": "plain"}),
		cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-matched") {
		t.Error("expected pod on a selected node to be deleted")
	}
	if !podStillExists(t, cl, "pod-unmatched") {
		t.Error("expected pod on a node outside spec.nodeSelector not to be deleted")
	}
}

// TestCiliumNodeConfigReconciler_EmptyNodeSelectorRestartsAllPods verifies that a
// CiliumNodeConfig without spec.nodeSelector restarts every pod of the workload.
func TestCiliumNodeConfigReconciler_EmptyNodeSelectorRestartsAllPods(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod(
		"pod-1", "node-any", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	cnc := newTestCiliumNodeConfig("default", map[string]string{"host-rev": "2"}, nil)

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, pod, newTestNode("node-any", nil), cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") {
		t.Error("expected pod to be deleted when no node selector is set")
	}
}

// TestCiliumNodeConfigReconciler_SkipsFinishedAndTerminatingPods verifies that pods
// that already finished, or are already going away, are left alone.
func TestCiliumNodeConfigReconciler_SkipsFinishedAndTerminatingPods(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	finished := newOwnedPod(
		"pod-finished", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	finished.Status.Phase = corev1.PodSucceeded

	terminating := newOwnedPod(
		"pod-terminating", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	terminating.Finalizers = []string{"reloader.test/keep"}
	terminating.DeletionTimestamp = &metav1.Time{Time: time.Now()}

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, finished, terminating, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !podStillExists(t, cl, "pod-finished") {
		t.Error("expected finished pod not to be deleted")
	}
	if !podStillExists(t, cl, "pod-terminating") {
		t.Error("expected terminating pod not to be deleted")
	}
}

// TestCiliumNodeConfigReconciler_RepeatedEventDoesNotRestartTwice verifies that a
// replay of the same change does not delete the pods again.
func TestCiliumNodeConfigReconciler_RepeatedEventDoesNotRestartTwice(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod(
		"pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	replacement := newOwnedPod(
		"pod-2", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())
	node := newTestNode("node-1", map[string]string{"pool": "cilium"})

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, pod, replacement, node, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") || podStillExists(t, cl, "pod-2") {
		t.Fatal("expected both pods to be deleted on the first event")
	}

	// A resync replays the same change; the replacement pod must survive.
	reconciler, cl = newCiliumNodeConfigReconciler(
		t, cfg, getDeployment(t, cl, "test-deployment"), replacement, node, cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !podStillExists(t, cl, "pod-2") {
		t.Error("expected pods not to be deleted twice for the same change")
	}
}

// TestCiliumNodeConfigReconciler_OtherNamespaceNotMatched verifies that a
// CiliumNodeConfig in another namespace does not restart pods of a workload
// elsewhere that uses the auto annotation.
func TestCiliumNodeConfigReconciler_OtherNamespaceNotMatched(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod(
		"pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	cnc := newTestCiliumNodeConfig("other", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "other"))

	if !podStillExists(t, cl, "pod-1") {
		t.Error("expected pod of workload in another namespace not to be deleted")
	}
}

// TestCiliumNodeConfigReconciler_DaemonSetRestartsPodsOnSelectedNodes verifies the
// pod-deletion path for a DaemonSet, whose pods are owned directly.
func TestCiliumNodeConfigReconciler_DaemonSetRestartsPodsOnSelectedNodes(t *testing.T) {
	cfg := config.NewDefault()

	daemonSet := testutil.NewDaemonSet("test-daemonset", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	daemonSet.UID = "ds-1"

	pod := newOwnedPod("ds-pod", "node-1", ownerRef("DaemonSet", "test-daemonset", "ds-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, daemonSet, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "ds-pod") {
		t.Error("expected pod of matched daemonset to be deleted")
	}
}

func getDeployment(t *testing.T, cl client.Client, name string) *appsv1.Deployment {
	t.Helper()

	deployment := &appsv1.Deployment{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, deployment); err != nil {
		t.Fatalf("failed to get deployment %s: %v", name, err)
	}

	return deployment
}

func podStillExists(t *testing.T, cl client.Client, name string) bool {
	t.Helper()

	err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &corev1.Pod{})
	if err == nil {
		return true
	}
	if !apierrors.IsNotFound(err) {
		t.Fatalf("failed to get pod %s: %v", name, err)
	}

	return false
}

func deploymentHasPodTemplateAnnotation(t *testing.T, cl client.Client, name, annotation string) bool {
	t.Helper()

	deployment := getDeployment(t, cl, name)

	return deployment.Spec.Template.Annotations[annotation] != ""
}

func workloadHasRestartMarker(t *testing.T, cl client.Client, name, key string) bool {
	t.Helper()

	deployment := getDeployment(t, cl, name)

	return strings.Contains(deployment.Annotations["reloader.stakater.com/last-restarted-from"], `"`+key+`"`)
}
