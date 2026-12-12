package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/stakater/Reloader/internal/pkg/alerting"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/internal/pkg/workload"
	"github.com/stakater/Reloader/pkg/matcher"
)

// annotationLastRestartedFrom records, on the workload itself, the source resources
// its pods were last restarted for. Deleting pods is not idempotent the way patching
// a pod template is, so the marker keeps a replayed event (a resync after a restart,
// a retried reconcile) from deleting the same pods again.
const annotationLastRestartedFrom = "reloader.stakater.com/last-restarted-from"

// restartMarker is one entry of the JSON object stored in annotationLastRestartedFrom.
type restartMarker struct {
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Namespace   string    `json:"namespace"`
	Hash        string    `json:"hash"`
	RestartedAt time.Time `json:"restartedAt"`
}

// restartPods reloads workloads by deleting their pods instead of changing the pod
// template. It is used for Cilium CiliumNodeConfig resources: a CiliumNodeConfig
// applies to nodes, so only the pods of matched workloads that run on a node the
// resource selects are restarted.
func (h *ReloadHandler) restartPods(
	ctx context.Context,
	resourceName, resourceNamespace string,
	resourceType matcher.ResourceType,
	decisions []reload.ReloadDecision,
	log logr.Logger,
) {
	reader := h.reader()

	// Nodes only matter when a CiliumNodeConfig restricts itself to a subset of them.
	nodeList, nodeErr := h.listNodesIfNeeded(ctx, reader, decisions, log)

	for _, decision := range decisions {
		w := decision.Workload

		log.Info(
			"restarting pods of workload",
			"workload", w.GetName(),
			"kind", w.Kind(),
			"reason", decision.Reason,
		)

		actionStartTime := time.Now()
		restarted, err := h.restartWorkloadPods(ctx, reader, decision, nodeList, nodeErr, resourceName, resourceNamespace, resourceType, log)
		actionLatency := time.Since(actionStartTime)

		if err != nil {
			h.recordRestartFailure(decision, resourceType, resourceName, err, log)

			continue
		}

		if restarted == 0 {
			h.Collectors.RecordAction(string(w.Kind()), "no_change", actionLatency)
			log.Info(
				"no pods of workload needed restarting",
				"workload", w.GetName(),
				"kind", w.Kind(),
			)

			continue
		}

		h.EventRecorder.ReloadSuccess(w.GetObject(), resourceType.Kind(), resourceName)
		h.Collectors.RecordReload(true, resourceNamespace)
		h.Collectors.RecordAction(string(w.Kind()), "success", actionLatency)
		log.Info(
			"pods of workload restarted",
			"workload", w.GetName(),
			"kind", w.Kind(),
			"pods", restarted,
		)

		if err := h.Alerter.Send(
			ctx, alerting.AlertMessage{
				WorkloadKind:      string(w.Kind()),
				WorkloadName:      w.GetName(),
				WorkloadNamespace: w.GetNamespace(),
				ResourceKind:      resourceType.Kind(),
				ResourceName:      resourceName,
				ResourceNamespace: resourceNamespace,
				Timestamp:         time.Now().UTC(),
			},
		); err != nil {
			log.Error(err, "failed to send alert")
		}
	}
}

// listNodesIfNeeded lists the cluster nodes, but only when at least one decision is
// restricted by a node selector. Without a selector every node matches and no node
// read is needed, which keeps namespace-scoped installs working without node RBAC.
func (h *ReloadHandler) listNodesIfNeeded(
	ctx context.Context,
	reader client.Reader,
	decisions []reload.ReloadDecision,
	log logr.Logger,
) (*corev1.NodeList, error) {
	restricted := false
	for _, decision := range decisions {
		if decision.NodeSelector != nil {
			restricted = true

			break
		}
	}

	if !restricted {
		return nil, nil
	}

	nodeList := &corev1.NodeList{}
	if err := reader.List(ctx, nodeList); err != nil {
		log.Error(err, "failed to list nodes")
		h.Collectors.RecordError("list_nodes")

		return nil, err
	}

	return nodeList, nil
}

func (h *ReloadHandler) recordRestartFailure(
	decision reload.ReloadDecision,
	resourceType matcher.ResourceType,
	resourceName string,
	err error,
	log logr.Logger,
) {
	w := decision.Workload
	log.Error(err, "failed to restart pods of workload", "workload", w.GetName(), "kind", w.Kind())
	h.EventRecorder.ReloadFailed(w.GetObject(), resourceType.Kind(), resourceName, err)
	h.Collectors.RecordReload(false, w.GetNamespace())
	h.Collectors.RecordAction(string(w.Kind()), "error", 0)
	h.Collectors.RecordError("restart_pods")
}

// restartWorkloadPods deletes the pods of a single workload that run on a node the
// source resource selects, and returns how many pods were deleted.
func (h *ReloadHandler) restartWorkloadPods(
	ctx context.Context,
	reader client.Reader,
	decision reload.ReloadDecision,
	nodeList *corev1.NodeList,
	nodeErr error,
	resourceName, resourceNamespace string,
	resourceType matcher.ResourceType,
	log logr.Logger,
) (int, error) {
	w := decision.Workload

	if nodeErr != nil {
		return 0, nodeErr
	}

	if alreadyRestarted(w, resourceType, resourceName, decision.Hash) {
		h.Collectors.RecordSkipped("already_restarted")
		log.V(1).Info(
			"pods already restarted for this change",
			"workload", w.GetName(),
			"resource", resourceName,
		)

		return 0, nil
	}

	nodeSelector, err := nodeSelectorFor(decision.NodeSelector)
	if err != nil {
		return 0, err
	}

	pods, ownerUIDs, err := h.podsToRestart(ctx, reader, w, nodeList, nodeSelector, log)
	if err != nil {
		return 0, err
	}

	if len(pods) == 0 {
		// Nothing to delete: no pod of this workload runs on a selected node. The
		// change is still recorded so a replay does not rescan the workload.
		return 0, markRestarted(ctx, h.Client, w, resourceType, resourceName, resourceNamespace, decision.Hash)
	}

	// UIDs of the pods about to be restarted. A pod that is already on the list is
	// not evidence that a restart took effect, so the wait only accepts a pod that
	// appeared after the deletion.
	pendingUIDs := make(map[types.UID]struct{}, len(pods))
	for _, pod := range pods {
		pendingUIDs[pod.GetUID()] = struct{}{}
	}

	deleted := 0
	for i := range pods {
		pod := pods[i]
		log.Info(
			"deleting pod to restart it",
			"pod", pod.Name,
			"namespace", pod.Namespace,
			"node", pod.Spec.NodeName,
		)

		if err := h.Client.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return deleted, fmt.Errorf("unable to delete pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}

		deleted++

		// The last pod needs no wait: there is no next pod whose restart could be
		// started before this one takes effect.
		if i == len(pods)-1 {
			break
		}

		if err := h.waitForReplacementReady(ctx, reader, pod, ownerUIDs, pendingUIDs, log); err != nil {
			h.Collectors.RecordError("wait_pod_ready")
			log.Error(
				err,
				"restarted pod was not replaced by a ready pod, leaving the remaining pods of the workload alone",
				"pod", pod.Name,
				"workload", w.GetName(),
				"timeout", h.PodRestartTimeout,
			)

			break
		}
	}

	return deleted, markRestarted(ctx, h.Client, w, resourceType, resourceName, resourceNamespace, decision.Hash)
}

// waitForReplacementReady waits until the owner of a deleted pod has replaced it with
// a pod that is ready. Restarting one pod at a time keeps the workload available: the
// next pod is only deleted once the previous restart actually took effect.
func (h *ReloadHandler) waitForReplacementReady(
	ctx context.Context,
	reader client.Reader,
	deleted *corev1.Pod,
	ownerUIDs, pendingUIDs map[types.UID]struct{},
	log logr.Logger,
) error {
	if h.PodRestartTimeout <= 0 {
		return nil
	}

	interval := h.PodRestartPollInterval
	if interval <= 0 {
		interval = time.Second
	}

	return wait.PollUntilContextTimeout(ctx, interval, h.PodRestartTimeout, true, func(ctx context.Context) (bool, error) {
		podList := &corev1.PodList{}
		if err := reader.List(ctx, podList, client.InNamespace(deleted.Namespace)); err != nil {
			return false, fmt.Errorf("unable to list pods in namespace %s: %w", deleted.Namespace, err)
		}

		for i := range podList.Items {
			pod := &podList.Items[i]

			// Only a pod the workload created after the deletion counts as evidence
			// that this restart took effect.
			if _, pending := pendingUIDs[pod.GetUID()]; pending {
				continue
			}

			if !isOwnedByAny(pod.GetOwnerReferences(), ownerUIDs) {
				continue
			}

			if pod.GetDeletionTimestamp() != nil || isPodFinished(pod) || !isPodReady(pod) {
				continue
			}

			log.V(1).Info(
				"restarted pod has been replaced by a ready pod",
				"deletedPod", deleted.Name,
				"replacement", pod.Name,
			)

			return true, nil
		}

		return false, nil
	})
}

// podsToRestart returns the pods owned by the workload that run on a node matched by
// nodeSelector, together with the UIDs its pods can be owned by. Pods already
// terminating, and pods that finished on their own, are skipped: deleting a completed
// job pod would only destroy the record of a run.
func (h *ReloadHandler) podsToRestart(
	ctx context.Context,
	reader client.Reader,
	w workload.Workload,
	nodeList *corev1.NodeList,
	nodeSelector labels.Selector,
	log logr.Logger,
) ([]*corev1.Pod, map[types.UID]struct{}, error) {
	ownerUIDs, err := podOwnerUIDs(ctx, reader, w)
	if err != nil {
		return nil, nil, err
	}

	podList := &corev1.PodList{}
	if err := reader.List(ctx, podList, client.InNamespace(w.GetNamespace())); err != nil {
		return nil, nil, fmt.Errorf("unable to list pods in namespace %s: %w", w.GetNamespace(), err)
	}

	var pods []*corev1.Pod
	for i := range podList.Items {
		pod := &podList.Items[i]

		if !isOwnedByAny(pod.GetOwnerReferences(), ownerUIDs) {
			continue
		}

		if pod.GetDeletionTimestamp() != nil || isPodFinished(pod) {
			continue
		}

		if !nodeSelector.Matches(labels.Set(nodeLabelsFor(nodeList, pod.Spec.NodeName))) {
			log.V(1).Info(
				"skipping pod on a node the source resource does not apply to",
				"pod", pod.Name,
				"node", pod.Spec.NodeName,
			)

			continue
		}

		pods = append(pods, pod)
	}

	return pods, ownerUIDs, nil
}

// podOwnerUIDs returns the UIDs a pod of the workload can be owned by. Deployments
// and Rollouts own their pods through ReplicaSets, DeploymentConfigs through
// ReplicationControllers and CronJobs through Jobs, so those intermediates are
// resolved first.
func podOwnerUIDs(ctx context.Context, reader client.Reader, w workload.Workload) (map[types.UID]struct{}, error) {
	uids := map[types.UID]struct{}{w.GetObject().GetUID(): {}}

	switch w.Kind() {
	case workload.KindDeployment, workload.KindArgoRollout:
		rsList := &appsv1.ReplicaSetList{}
		if err := reader.List(ctx, rsList, client.InNamespace(w.GetNamespace())); err != nil {
			return nil, fmt.Errorf("unable to list replicasets in namespace %s: %w", w.GetNamespace(), err)
		}

		for i := range rsList.Items {
			if isOwnedByAny(rsList.Items[i].GetOwnerReferences(), uids) {
				uids[rsList.Items[i].GetUID()] = struct{}{}
			}
		}
	case workload.KindDeploymentConfig:
		rcList := &corev1.ReplicationControllerList{}
		if err := reader.List(ctx, rcList, client.InNamespace(w.GetNamespace())); err != nil {
			return nil, fmt.Errorf("unable to list replicationcontrollers in namespace %s: %w", w.GetNamespace(), err)
		}

		for i := range rcList.Items {
			if isOwnedByAny(rcList.Items[i].GetOwnerReferences(), uids) {
				uids[rcList.Items[i].GetUID()] = struct{}{}
			}
		}
	case workload.KindCronJob:
		jobList := &batchv1.JobList{}
		if err := reader.List(ctx, jobList, client.InNamespace(w.GetNamespace())); err != nil {
			return nil, fmt.Errorf("unable to list jobs in namespace %s: %w", w.GetNamespace(), err)
		}

		for i := range jobList.Items {
			if isOwnedByAny(jobList.Items[i].GetOwnerReferences(), uids) {
				uids[jobList.Items[i].GetUID()] = struct{}{}
			}
		}
	}

	return uids, nil
}

func isOwnedByAny(refs []metav1.OwnerReference, uids map[types.UID]struct{}) bool {
	for _, ref := range refs {
		if _, ok := uids[ref.UID]; ok {
			return true
		}
	}

	return false
}

func isPodFinished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

// isPodReady reports whether the pod's Ready condition is true.
func isPodReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}

// nodeSelectorFor converts a source resource's node selector. A missing selector
// selects every node, matching how Cilium treats an empty spec.nodeSelector.
func nodeSelectorFor(selector *metav1.LabelSelector) (labels.Selector, error) {
	if selector == nil {
		return labels.Everything(), nil
	}

	converted, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return nil, fmt.Errorf("invalid node selector: %w", err)
	}

	return converted, nil
}

// nodeLabelsFor looks the node up among the nodes already listed. An unknown node
// has no labels, so its pods match no selector and are left alone. The list is nil
// when no decision has a node selector, in which case no lookup is needed.
func nodeLabelsFor(nodeList *corev1.NodeList, name string) map[string]string {
	if nodeList == nil {
		return nil
	}

	for i := range nodeList.Items {
		if nodeList.Items[i].Name == name {
			return nodeList.Items[i].Labels
		}
	}

	return nil
}

// reader prefers the uncached reader: pods and nodes are only needed when a reload
// is actually happening, and keeping an informer for every pod in the cluster would
// cost far more than the occasional list.
func (h *ReloadHandler) reader() client.Reader {
	if h.APIReader != nil {
		return h.APIReader
	}

	return h.Client
}

func alreadyRestarted(w workload.Workload, resourceType matcher.ResourceType, resourceName, hash string) bool {
	marker, ok := readRestartMarkers(w)[restartMarkerKey(resourceType, resourceName)]

	return ok && marker.Hash == hash
}

func readRestartMarkers(w workload.Workload) map[string]restartMarker {
	raw := w.GetAnnotations()[annotationLastRestartedFrom]
	if raw == "" {
		return map[string]restartMarker{}
	}

	markers := map[string]restartMarker{}
	if err := json.Unmarshal([]byte(raw), &markers); err != nil {
		return map[string]restartMarker{}
	}

	return markers
}

func restartMarkerKey(resourceType matcher.ResourceType, resourceName string) string {
	return resourceType.Kind() + "/" + resourceName
}

// markRestarted records the source hash on the workload with a merge patch, so the
// marker cannot overwrite a change made to the workload in the meantime. The
// annotation is on the workload, not its pod template, so it triggers no rollout.
func markRestarted(
	ctx context.Context,
	c client.Client,
	w workload.Workload,
	resourceType matcher.ResourceType,
	resourceName, resourceNamespace, hash string,
) error {
	obj := w.GetObject()
	original, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("unable to record restart of %s/%s: unexpected object type %T", obj.GetNamespace(), obj.GetName(), obj)
	}

	markers := readRestartMarkers(w)
	markers[restartMarkerKey(resourceType, resourceName)] = restartMarker{
		Kind:        resourceType.Kind(),
		Name:        resourceName,
		Namespace:   resourceNamespace,
		Hash:        hash,
		RestartedAt: time.Now().UTC(),
	}

	value, err := json.Marshal(markers)
	if err != nil {
		return fmt.Errorf("failed to marshal restart markers: %w", err)
	}

	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}

	annotations[annotationLastRestartedFrom] = string(value)
	obj.SetAnnotations(annotations)

	if err := c.Patch(ctx, obj, client.MergeFrom(original), client.FieldOwner(workload.FieldManager)); err != nil {
		return fmt.Errorf("unable to record restart of %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
	}

	return nil
}
