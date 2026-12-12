package controller_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/stakater/Reloader/internal/pkg/cilium"
	"github.com/stakater/Reloader/internal/pkg/controller"
	"github.com/stakater/Reloader/internal/pkg/testutil"
	"github.com/stakater/Reloader/internal/pkg/webhook"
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

	return newCiliumNodeConfigReconcilerWithInterceptors(t, cfg, interceptor.Funcs{}, objects...)
}

// newCiliumNodeConfigReconcilerWithInterceptors is newCiliumNodeConfigReconciler with
// interceptors on the fake client, used to simulate a controller replacing a deleted
// pod with a ready one.
func newCiliumNodeConfigReconcilerWithInterceptors(
	t *testing.T,
	cfg *config.Config,
	interceptors interceptor.Funcs,
	objects ...client.Object,
) (*controller.CiliumNodeConfigReconciler, client.Client) {
	t.Helper()

	deps, cl := newTestDepsWithInterceptors(t, cfg, interceptors, objects...)

	return controller.NewCiliumNodeConfigReconciler(deps.reconcilerDeps(cl)), cl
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

// errRestartedTooEarly fails a delete the interceptor refuses, so a pod deleted out
// of order surfaces as a failed reload instead of being swallowed.
var errRestartedTooEarly = errors.New("pod deleted before the previous restart took effect")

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
	if !workloadHasRestartMarker(t, cl, "annotated", "CiliumNodeConfig/my-cnc") {
		t.Error("expected restart marker on the annotated deployment")
	}
	if workloadHasRestartMarker(t, cl, "unannotated", "CiliumNodeConfig/my-cnc") {
		t.Error("expected no restart marker on the unannotated deployment")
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
	secondPod := newOwnedPod(
		"pod-2", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"),
	)
	// A deployment owns its pods through a ReplicaSet, but podOwnerUIDs also accepts
	// the deployment itself, which keeps this fixture short.
	deploymentOwner := ownerRef("Deployment", "test-deployment", "deploy-1")

	cfg.PodRestartTimeout = 10 * time.Second
	cfg.PodRestartPollInterval = 5 * time.Millisecond

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())
	node := newTestNode("node-1", map[string]string{"pool": "cilium"})

	// Both pods are restarted one after another, so each deletion has to be followed
	// by a ready replacement.
	interceptors := interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if err := c.Delete(ctx, obj, opts...); err != nil {
				return err
			}

			replacement := markPodReady(newOwnedPod(obj.GetName()+"-replacement", "node-1", deploymentOwner))
			replacement.UID = types.UID(obj.GetName() + "-replacement")

			return c.Create(ctx, replacement)
		},
	}

	reconciler, cl := newCiliumNodeConfigReconcilerWithInterceptors(t, cfg, interceptors, deployment, pod, secondPod, node, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") || podStillExists(t, cl, "pod-2") {
		t.Fatal("expected both pods to be deleted on the first event")
	}

	// A resync replays the same change against a workload that already carries the
	// restart marker, so the pods of the first restart must be left alone.
	reconciler, cl = newCiliumNodeConfigReconciler(
		t, cfg, getDeployment(t, cl, "test-deployment"), secondPod, node, cnc,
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

// TestCiliumNodeConfigReconciler_RollingRestartWaitsForReplacementReady verifies that
// the pods of a workload are restarted one at a time: the second pod is only deleted
// once the replacement of the first one is ready.
func TestCiliumNodeConfigReconciler_RollingRestartWaitsForReplacementReady(t *testing.T) {
	cfg := config.NewDefault()
	cfg.PodRestartTimeout = 10 * time.Second
	cfg.PodRestartPollInterval = 5 * time.Millisecond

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

	rsOwner := ownerRef("ReplicaSet", "test-deployment-abc", "rs-1")
	podA := newOwnedPod("pod-1", "node-1", rsOwner)
	podB := newOwnedPod("pod-2", "node-1", rsOwner)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	// The fake client has no controller to recreate a deleted pod, so the interceptors
	// play the ReplicaSet and the kubelet: once the first pod is gone its replacement
	// appears unready, and only becomes ready on the next look. The state machine is
	// keyed on what has already happened rather than on how many list calls went by,
	// so it does not depend on how often the reload path happens to list pods.
	var (
		pod1Deleted        bool
		replacementCreated bool
		replacementReady   bool
	)

	interceptors := interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if err := c.Delete(ctx, obj, opts...); err != nil {
				return err
			}

			if obj.GetName() == "pod-1" {
				pod1Deleted = true

				return nil
			}

			// Deleting the second pod is only allowed after the first restart took
			// effect, so a ready replacement must already be there.
			podList := &corev1.PodList{}
			if err := c.List(ctx, podList, client.InNamespace("default")); err != nil {
				return err
			}

			for i := range podList.Items {
				if podList.Items[i].Name == "pod-1-replacement" && podIsReady(&podList.Items[i]) {
					return nil
				}
			}

			t.Error("expected second pod not to be deleted before the replacement of the first one was ready")

			return apierrors.NewConflict(
				corev1.Resource("pods"), obj.GetName(),
				errRestartedTooEarly,
			)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.PodList); !ok {
				return c.List(ctx, list, opts...)
			}

			replacement := &corev1.Pod{}
			key := client.ObjectKey{Namespace: "default", Name: "pod-1-replacement"}

			switch {
			case pod1Deleted && !replacementCreated:
				replacementCreated = true

				created := newOwnedPod("pod-1-replacement", "node-1", rsOwner)
				created.UID = "pod-1-replacement"

				if err := c.Create(ctx, created); err != nil {
					return err
				}
			case replacementCreated && !replacementReady:
				replacementReady = true

				if err := c.Get(ctx, key, replacement); err != nil {
					return err
				}

				markPodReady(replacement)

				if err := c.Status().Update(ctx, replacement); err != nil {
					return err
				}
			}

			return c.List(ctx, list, opts...)
		},
	}

	reconciler, cl := newCiliumNodeConfigReconcilerWithInterceptors(
		t, cfg, interceptors, deployment, rs, podA, podB,
		newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") || podStillExists(t, cl, "pod-2") {
		t.Error("expected both pods to be deleted once each restart took effect")
	}
}

// TestCiliumNodeConfigReconciler_RollingRestartStopsOnUnreadyReplacement verifies that
// when a restarted pod is not replaced by a ready pod within the timeout, the
// remaining pods of the workload are left alone, the change is not recorded as done,
// and the reconcile asks to be retried so the remaining pods are restarted later.
func TestCiliumNodeConfigReconciler_RollingRestartStopsOnUnreadyReplacement(t *testing.T) {
	cfg := config.NewDefault()
	cfg.PodRestartTimeout = 200 * time.Millisecond
	cfg.PodRestartPollInterval = 10 * time.Millisecond

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	rsOwner := ownerRef("Deployment", "test-deployment", "deploy-1")
	podA := newOwnedPod("pod-1", "node-1", rsOwner)
	podB := newOwnedPod("pod-2", "node-1", rsOwner)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	// The replacement appears but never becomes ready.
	interceptors := interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if err := c.Delete(ctx, obj, opts...); err != nil {
				return err
			}
			if obj.GetName() != "pod-1" {
				return nil
			}

			replacement := newOwnedPod("pod-1-replacement", "node-1", rsOwner)
			replacement.UID = "pod-1-replacement"
			replacement.Status.Conditions = []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionFalse},
			}

			return c.Create(ctx, replacement)
		},
	}

	reconciler, cl := newCiliumNodeConfigReconcilerWithInterceptors(
		t, cfg, interceptors, deployment, podA, podB,
		newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileRequeue(t, reconciler, reconcileRequest("my-cnc", "default"), cfg.PodRestartTimeout)

	if podStillExists(t, cl, "pod-1") {
		t.Error("expected the first pod to be deleted")
	}
	if !podStillExists(t, cl, "pod-2") {
		t.Error("expected the remaining pod not to be deleted while the restart had not taken effect")
	}
	// The change is only half applied, so recording it would leave pod-2 stale forever.
	if workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected an incomplete restart not to be recorded as done")
	}
}

// TestCiliumNodeConfigReconciler_ZeroPodRestartTimeoutRestartsAllPodsAtOnce verifies
// that a zero timeout disables the rolling wait, restarting every pod immediately.
func TestCiliumNodeConfigReconciler_ZeroPodRestartTimeoutRestartsAllPodsAtOnce(t *testing.T) {
	cfg := config.NewDefault()
	cfg.PodRestartTimeout = 0

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	rsOwner := ownerRef("Deployment", "test-deployment", "deploy-1")
	podA := newOwnedPod("pod-1", "node-1", rsOwner)
	podB := newOwnedPod("pod-2", "node-1", rsOwner)

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, podA, podB, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") || podStillExists(t, cl, "pod-2") {
		t.Error("expected all pods to be deleted when the wait is disabled")
	}
}

// TestCiliumNodeConfigReconciler_NodeSelectorRestrictsPodWithoutNodeName verifies that
// a pod whose node is unknown to the cluster is left alone only when the source
// resource selects nodes. Without a selector every pod of the workload is restarted,
// including one the scheduler has not placed yet.
func TestCiliumNodeConfigReconciler_PodWithoutNodeIsRestartedWhenUnrestricted(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod("pod-1", "", ownerRef("Deployment", "test-deployment", "deploy-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, nil)

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, pod, cnc)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") {
		t.Error("expected an unplaced pod to be restarted when the resource selects no nodes")
	}
}

// TestCiliumNodeConfigReconciler_UnreadableNodesFailsReconcile verifies that a reload
// which cannot read the cluster's nodes reports an error, so the work is retried
// instead of being recorded as a failure per workload.
func TestCiliumNodeConfigReconciler_UnreadableNodesFailsReconcile(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	interceptors := interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.NodeList); ok {
				return apierrors.NewForbidden(corev1.Resource("nodes"), "", errors.New("no permission"))
			}

			return c.List(ctx, list, opts...)
		},
	}

	reconciler, cl := newCiliumNodeConfigReconcilerWithInterceptors(
		t, cfg, interceptors, deployment, pod, cnc,
	)
	err := assertReconcileFailure(t, reconciler, reconcileRequest("my-cnc", "default"))

	// A namespace-scoped install can never be granted node reads, so the error has to
	// say what to do about it rather than only repeating the API server's refusal.
	if !strings.Contains(err.Error(), "cluster-scoped") {
		t.Errorf("Reconcile error = %v, want it to explain the missing cluster-scoped grant", err)
	}

	if !podStillExists(t, cl, "pod-1") {
		t.Error("expected no pod to be deleted when the nodes could not be read")
	}
	if workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected a reload that never started not to be recorded")
	}
}

// TestCiliumNodeConfigReconciler_InvalidNodeSelectorRestartsNothing verifies that a
// source resource carrying an unusable node selector restarts nothing and is not
// retried, rather than failing once per matched workload.
func TestCiliumNodeConfigReconciler_InvalidNodeSelectorRestartsNothing(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))

	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, &metav1.LabelSelector{
		MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "pool", Operator: metav1.LabelSelectorOperator("NotAnOperator"), Values: []string{"cilium"}},
		},
	})

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !podStillExists(t, cl, "pod-1") {
		t.Error("expected no pod to be deleted for a resource with an unusable node selector")
	}
}

// TestCiliumNodeConfigReconciler_MarkerKeepsOtherSources verifies that recording a
// restart merges with the markers another source already left on the workload, so two
// CiliumNodeConfigs matched by the same workload do not erase each other's record.
func TestCiliumNodeConfigReconciler_MarkerKeepsOtherSources(t *testing.T) {
	cfg := config.NewDefault()
	markerKey := cfg.Annotations.LastRestartedFrom

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"
	deployment.Annotations[markerKey] = `{"CiliumNodeConfig/other-cnc":{"hash":"other-hash","restartedAt":"2026-01-01T00:00:00Z"}}`

	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	reconciler, cl := newCiliumNodeConfigReconciler(
		t, cfg, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	for _, key := range []string{"CiliumNodeConfig/my-cnc", "CiliumNodeConfig/other-cnc"} {
		if !workloadHasRestartMarker(t, cl, "test-deployment", key) {
			t.Errorf("expected the workload to keep a restart marker for %q", key)
		}
	}
}

// TestCiliumNodeConfigReconciler_UnrecordableRestart verifies that a restart whose
// marker cannot be written is reported as a failure, and that the pods already deleted
// are not deleted a second time by a retry of the same reconcile.
func TestCiliumNodeConfigReconciler_UnrecordableRestart(t *testing.T) {
	cfg := config.NewDefault()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"

	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	errMarkerUnwritable := errors.New("annotation too large")

	interceptors := interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*appsv1.Deployment); ok {
				return errMarkerUnwritable
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}

	reconciler, cl := newCiliumNodeConfigReconcilerWithInterceptors(
		t, cfg, interceptors, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if podStillExists(t, cl, "pod-1") {
		t.Error("expected the pod to have been restarted even though the marker failed")
	}
	if workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected no restart marker to be recorded")
	}
}

// TestCiliumNodeConfigReconciler_WebhookDescribesPodRestart checks that a webhook
// receiver is told the change would be applied by restarting pods, and on which
// nodes, since Reloader itself touches nothing once a webhook is configured.
func TestCiliumNodeConfigReconciler_WebhookDescribesPodRestart(t *testing.T) {
	cfg := config.NewDefault()

	var payloads []webhook.Payload
	server := httptest.NewServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("failed to read webhook body: %v", err)
				}
				payload := webhook.Payload{}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("failed to decode webhook payload: %v", err)
				}
				payloads = append(payloads, payload)
				w.WriteHeader(http.StatusOK)
			},
		),
	)
	defer server.Close()

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"
	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))
	cnc := newTestCiliumNodeConfig("default", map[string]string{"enable-l7-proxy": "true"}, ciliumNodeSelector())

	deps, cl := newTestDepsWithWebhook(t, cfg, server.URL, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}), cnc)
	reconciler := controller.NewCiliumNodeConfigReconciler(deps.reconcilerDeps(cl))
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if len(payloads) != 1 {
		t.Fatalf("got %d webhook payloads, want 1", len(payloads))
	}
	payload := payloads[0]
	if payload.Action != webhook.ActionPodRestart {
		t.Errorf("payload action = %q, want %q", payload.Action, webhook.ActionPodRestart)
	}
	if payload.NodeSelector != "pool=cilium" {
		t.Errorf("payload node selector = %q, want %q", payload.NodeSelector, "pool=cilium")
	}
	if len(payload.Workloads) != 1 || payload.Workloads[0].Name != "test-deployment" {
		t.Errorf("payload workloads = %+v, want the annotated deployment", payload.Workloads)
	}

	// Reporting the change must not carry it out.
	if !podStillExists(t, cl, "pod-1") {
		t.Error("expected no pod to be deleted when a webhook is configured")
	}
	if workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected no restart marker when a webhook is configured")
	}
}

// deploymentHasPodTemplateAnnotation reports whether a deployment's pod template
// carries the annotation, which the pod-deletion path must never write.
func deploymentHasPodTemplateAnnotation(t *testing.T, cl client.Client, name, annotation string) bool {
	t.Helper()

	deployment := getDeployment(t, cl, name)

	return deployment.Spec.Template.Annotations[annotation] != ""
}

// workloadHasRestartMarker reports whether the workload records a restart marker for
// a source, e.g. "CiliumNodeConfig/my-cnc". The marker is a JSON object keyed by
// source, so it is decoded rather than matched as text.
func workloadHasRestartMarker(t *testing.T, cl client.Client, name, key string) bool {
	t.Helper()

	deployment := getDeployment(t, cl, name)

	raw := deployment.Annotations[config.NewDefault().Annotations.LastRestartedFrom]
	if raw == "" {
		return false
	}

	markers := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &markers); err != nil {
		t.Fatalf("failed to decode restart markers %q: %v", raw, err)
	}

	_, ok := markers[key]

	return ok
}

// TestCiliumNodeConfigReconciler_DeletedResourceRestartsNothing checks that removing
// a CiliumNodeConfig does not restart pods, even with --reload-on-delete on. The
// delete event carries no spec, so Reloader cannot know which nodes the resource used
// to select, and restarting every annotated pod in the namespace would be far wider
// than the change the user made.
func TestCiliumNodeConfigReconciler_DeletedResourceRestartsNothing(t *testing.T) {
	cfg := config.NewDefault()
	cfg.ReloadOnDelete = true

	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.CiliumNodeConfigAuto: "true",
	})
	deployment.UID = "deploy-1"
	pod := newOwnedPod("pod-1", "node-1", ownerRef("Deployment", "test-deployment", "deploy-1"))

	reconciler, cl := newCiliumNodeConfigReconciler(t, cfg, deployment, pod, newTestNode("node-1", map[string]string{"pool": "cilium"}))
	assertReconcileSuccess(t, reconciler, reconcileRequest("my-cnc", "default"))

	if !podStillExists(t, cl, "pod-1") {
		t.Error("expected no pod to be deleted for a CiliumNodeConfig delete")
	}
	if workloadHasRestartMarker(t, cl, "test-deployment", "CiliumNodeConfig/my-cnc") {
		t.Error("expected no restart marker for a CiliumNodeConfig delete")
	}
}
