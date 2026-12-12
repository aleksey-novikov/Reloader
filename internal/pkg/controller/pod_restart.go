package controller

import (
	"context"
	"encoding/json"
	"errors"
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
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/stakater/Reloader/internal/pkg/alerting"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/internal/pkg/workload"
	"github.com/stakater/Reloader/pkg/matcher"
)

// restartMarker is one entry of the JSON object stored in the
// config.Config.Annotations.LastRestartedFrom annotation, which records, on the
// workload itself, the source resources its pods were last restarted for. Deleting
// pods is not idempotent the way patching a pod template is, so the marker keeps a
// replayed event (a resync after a restart, a retried reconcile) from deleting the
// same pods again.
//
// The marker key identifies the source, so the value carries only what the key cannot
// express.
type restartMarker struct {
	Hash        string    `json:"hash"`
	RestartedAt time.Time `json:"restartedAt"`
}

// restartBatch carries the state one reconcile shares across every workload it
// restarts, keeping the helpers' parameter lists short.
type restartBatch struct {
	ResourceType matcher.ResourceType
	ResourceName string
	// NodeList holds the cluster nodes, and is nil unless the source resource
	// restricts the restart to a subset of them.
	NodeList *corev1.NodeList
}

// restartOutcome reports what restarting one workload's pods achieved.
type restartOutcome struct {
	// restarted is the number of pods deleted.
	restarted int
	// remaining is the number of pods left alone because the rolling restart stopped
	// early. It is non-zero only for a partial restart, which is deliberately not
	// recorded as done.
	remaining int
	// waitErr is the error that stopped the rolling restart, if any.
	waitErr error
}

// partial reports whether some, but not all, of the workload's pods were restarted.
func (o restartOutcome) partial() bool {
	return o.remaining > 0
}

// restartPods reloads workloads by deleting their pods instead of changing the pod
// template. It is used for Cilium CiliumNodeConfig resources: a CiliumNodeConfig
// applies to nodes, so only the pods of matched workloads that run on a node the
// resource selects are restarted.
//
// Only a failure to read the cluster's nodes is returned as an error. Nothing has
// been restarted when that happens, so the caller can requeue and try again;
// fanning one cluster-wide read failure into a failure per workload would report the
// same problem as many. Per-workload failures are recorded and skipped instead,
// matching the pod-template path, where one broken workload does not stop the others.
func (h *ReloadHandler) restartPods(
	ctx context.Context,
	resourceName, resourceNamespace string,
	resourceType matcher.ResourceType,
	decisions []reload.ReloadDecision,
	log logr.Logger,
) (ctrl.Result, error) {
	reader := h.reader()

	// Every decision of a reconcile comes from the same source resource and so carries
	// the same node selector. Resolve it once, before anything is restarted: Cilium
	// rejects an unusable selector too, and finding out per workload would report one
	// bad resource as many failures.
	restricted, nodeSelector, err := nodeSelectorForDecisions(decisions, resourceType, resourceName, log)
	if err != nil {
		h.recordSelectorFailure(err, log)

		return ctrl.Result{}, nil
	}

	// Nodes only matter when the source resource restricts itself to a subset of them,
	// which is also what keeps namespace-scoped installs working without node RBAC.
	var nodeList *corev1.NodeList

	if restricted {
		nodeList = &corev1.NodeList{}
		if err := reader.List(ctx, nodeList); err != nil {
			h.Collectors.RecordError("list_nodes")

			// Nodes are cluster-scoped, so a namespace-scoped install - a Role from
			// --watch-namespace, or the chart's namespaced RBAC - can never grant this.
			// Say so, since the API server's own message only names the verb.
			if apierrors.IsForbidden(err) {
				err = fmt.Errorf(
					"%w; %s %s selects nodes, which Reloader can only read with a cluster-scoped grant on nodes. "+
						"Add one, or drop spec.nodeSelector from the resource to have it apply to every node",
					err, resourceType.Kind(), resourceName,
				)
			}

			return ctrl.Result{}, fmt.Errorf("unable to list nodes for %s %s: %w", resourceType.Kind(), resourceName, err)
		}
	}

	batch := restartBatch{
		ResourceType: resourceType,
		ResourceName: resourceName,
		NodeList:     nodeList,
	}

	// The longest wait any workload asked for, used to retry a partial restart.
	var requeueAfter time.Duration

	for _, decision := range decisions {
		w := decision.Workload

		log.Info(
			"restarting pods of workload",
			"workload", w.GetName(),
			"kind", w.Kind(),
			"reason", decision.Reason,
		)

		actionStartTime := time.Now()
		outcome, err := h.restartWorkloadPods(ctx, reader, batch, decision, restricted, nodeSelector, log)
		actionLatency := time.Since(actionStartTime)

		if err != nil {
			if outcome.restarted > 0 {
				// The pods are already gone, so this is not the same as a reload that
				// never happened. It is not retried either: without a marker there is
				// nothing to stop a retry from deleting the replacements too.
				h.recordUnrecordedRestart(decision, batch, outcome, err, log)
			} else {
				h.recordRestartFailure(decision, batch, err, log)
			}

			continue
		}

		if outcome.partial() {
			h.recordPartialRestart(decision, batch, outcome, log)
			requeueAfter = max(requeueAfter, h.PodRestartTimeout)

			continue
		}

		if outcome.restarted == 0 {
			h.Collectors.RecordAction(string(w.Kind()), "no_change", actionLatency)
			log.Info(
				"no pods of workload needed restarting",
				"workload", w.GetName(),
				"kind", w.Kind(),
			)

			continue
		}

		h.EventRecorder.ReloadSuccess(w.GetObject(), resourceType.Kind(), resourceName)
		h.Collectors.RecordReload(true, w.GetNamespace())
		h.Collectors.RecordAction(string(w.Kind()), "success", actionLatency)
		log.Info(
			"pods of workload restarted",
			"workload", w.GetName(),
			"kind", w.Kind(),
			"pods", outcome.restarted,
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

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// nodeSelectorForDecisions resolves the node selector the decisions share. restricted
// reports whether the source resource narrows the restart to some nodes; when it does
// not, nodeSelector matches everything and no node read or label match is needed.
func nodeSelectorForDecisions(
	decisions []reload.ReloadDecision,
	resourceType matcher.ResourceType,
	resourceName string,
	log logr.Logger,
) (bool, labels.Selector, error) {
	for _, decision := range decisions {
		if decision.NodeSelector == nil {
			continue
		}

		selector, err := metav1.LabelSelectorAsSelector(decision.NodeSelector)
		if err != nil {
			return false, nil, fmt.Errorf("invalid node selector on %s %s: %w", resourceType.Kind(), resourceName, err)
		}

		// An empty selector matches every node, exactly as Cilium treats it, so it
		// needs no node read either.
		if selector.Empty() {
			continue
		}

		log.V(1).Info("restricting the restart to the selected nodes", "nodeSelector", selector.String())

		return true, selector, nil
	}

	return false, labels.Everything(), nil
}

// recordSelectorFailure reports a source resource whose node selector cannot be used.
// The resource has to be fixed by whoever owns it, so this is not retried: it is
// logged, counted, and left for the next change to the resource.
func (h *ReloadHandler) recordSelectorFailure(err error, log logr.Logger) {
	log.Error(err, "skipping reload of every matched workload, the source resource is unusable")
	h.Collectors.RecordError("node_selector")
}

func (h *ReloadHandler) recordRestartFailure(
	decision reload.ReloadDecision,
	batch restartBatch,
	err error,
	log logr.Logger,
) {
	w := decision.Workload
	log.Error(err, "failed to restart pods of workload", "workload", w.GetName(), "kind", w.Kind())
	h.EventRecorder.ReloadFailed(w.GetObject(), batch.ResourceType.Kind(), batch.ResourceName, err)
	h.Collectors.RecordReload(false, w.GetNamespace())
	h.Collectors.RecordAction(string(w.Kind()), "error", 0)
	h.Collectors.RecordError("restart_pods")
}

// recordUnrecordedRestart reports a reload whose pods were deleted but whose marker
// could not be written. The change did take effect, but Reloader cannot prove it, so
// a repeated event for the same change is expected to restart the workload again.
func (h *ReloadHandler) recordUnrecordedRestart(
	decision reload.ReloadDecision,
	batch restartBatch,
	outcome restartOutcome,
	err error,
	log logr.Logger,
) {
	w := decision.Workload
	log.Error(
		err,
		"pods were restarted but the restart could not be recorded, a repeated event may restart them again",
		"workload", w.GetName(),
		"kind", w.Kind(),
		"restarted", outcome.restarted,
	)
	h.EventRecorder.ReloadFailed(w.GetObject(), batch.ResourceType.Kind(), batch.ResourceName, err)
	h.Collectors.RecordReload(false, w.GetNamespace())
	h.Collectors.RecordAction(string(w.Kind()), "marker_error", 0)
	h.Collectors.RecordError("record_marker")
}

// recordPartialRestart reports a rolling restart that stopped before every pod was
// restarted. The pods already gone make this a real, if incomplete, reload, so it is
// reported as a failure rather than a success: the workload is not fully up to date,
// and the marker for the change was deliberately not written.
func (h *ReloadHandler) recordPartialRestart(
	decision reload.ReloadDecision,
	batch restartBatch,
	outcome restartOutcome,
	log logr.Logger,
) {
	w := decision.Workload
	log.Error(
		outcome.waitErr,
		"restarted pod was not replaced by a ready pod, leaving the remaining pods of the workload alone",
		"workload", w.GetName(),
		"kind", w.Kind(),
		"restarted", outcome.restarted,
		"remaining", outcome.remaining,
		"timeout", h.PodRestartTimeout,
	)
	h.EventRecorder.ReloadFailed(w.GetObject(), batch.ResourceType.Kind(), batch.ResourceName, outcome.waitErr)
	h.Collectors.RecordReload(false, w.GetNamespace())
	h.Collectors.RecordAction(string(w.Kind()), "partial", 0)
	h.Collectors.RecordError("restart_pods")
}

// restartWorkloadPods deletes the pods of one workload that the source resource
// applies to, one at a time, and records the change on the workload once every one of
// them has been restarted.
func (h *ReloadHandler) restartWorkloadPods(
	ctx context.Context,
	reader client.Reader,
	batch restartBatch,
	decision reload.ReloadDecision,
	restricted bool,
	nodeSelector labels.Selector,
	log logr.Logger,
) (restartOutcome, error) {
	w := decision.Workload

	if alreadyRestarted(w, h.LastRestartedFromAnnotation, batch.ResourceType, batch.ResourceName, decision.Hash) {
		h.Collectors.RecordSkipped("already_restarted")
		log.V(1).Info(
			"pods already restarted for this change",
			"workload", w.GetName(),
			"resource", batch.ResourceName,
		)

		return restartOutcome{}, nil
	}

	pods, ownerUIDs, err := h.podsToRestart(ctx, reader, w, batch.NodeList, restricted, nodeSelector, log)
	if err != nil {
		return restartOutcome{}, err
	}

	if len(pods) == 0 {
		// Nothing to delete: no pod of this workload runs on a selected node. The
		// change is still recorded so a replay does not rescan the workload.
		return restartOutcome{}, h.recordRestart(ctx, w, batch, decision.Hash)
	}

	// UIDs of the pods about to be restarted. A pod that is already on the list is
	// not evidence that a restart took effect, so the wait only accepts a pod that
	// appeared after the deletion.
	pendingUIDs := make(map[types.UID]struct{}, len(pods))
	for _, pod := range pods {
		pendingUIDs[pod.GetUID()] = struct{}{}
	}

	outcome := restartOutcome{}
	for i := range pods {
		pod := pods[i]
		log.Info(
			"deleting pod to restart it",
			"pod", pod.Name,
			"namespace", pod.Namespace,
			"node", pod.Spec.NodeName,
		)

		if err := h.Client.Delete(ctx, pod); err != nil && !apierrors.IsNotFound(err) {
			return outcome, fmt.Errorf("unable to delete pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}

		outcome.restarted++

		// The last pod needs no wait: there is no next pod whose restart could be
		// started before this one takes effect.
		if i == len(pods)-1 {
			break
		}

		if err := h.waitForReplacementReady(ctx, reader, pod, ownerUIDs, pendingUIDs, log); err != nil {
			outcome.waitErr = err
			outcome.remaining = len(pods) - outcome.restarted
			if errors.Is(err, context.DeadlineExceeded) {
				h.Collectors.RecordError("wait_pod_ready_timeout")
			} else {
				h.Collectors.RecordError("wait_pod_ready")
			}

			break
		}
	}

	// A restart that stopped early is not recorded: the pods still running have not
	// picked the change up, and recording it would leave them stale forever. The
	// caller requeues, and the pods already restarted are not deleted again because
	// they are gone.
	if outcome.partial() {
		return outcome, nil
	}

	return outcome, h.recordRestart(ctx, w, batch, decision.Hash)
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

	return wait.PollUntilContextTimeout(ctx, h.PodRestartPollInterval, h.PodRestartTimeout, true, func(ctx context.Context) (bool, error) {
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
	restricted bool,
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

		// Only a resource that selects nodes needs the node lookup. Without a
		// selector every pod of the workload is restarted, including one whose node
		// is unknown to the cluster.
		if restricted && !nodeSelector.Matches(labels.Set(nodeLabelsFor(nodeList, pod.Spec.NodeName))) {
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

// nodeLabelsFor looks the node up among the nodes already listed. An unknown node has
// no labels, so its pods match no selector and are left alone. Only called when the
// source resource selects nodes, which is also when the node list was read.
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

func alreadyRestarted(w workload.Workload, annotationKey string, resourceType matcher.ResourceType, resourceName, hash string) bool {
	marker, ok := readRestartMarkers(w.GetObject(), annotationKey)[restartMarkerKey(resourceType, resourceName)]

	return ok && marker.Hash == hash
}

// readRestartMarkers decodes the marker annotation. A missing or unparseable value is
// treated as no markers, so a hand-edited annotation can never wedge the reload.
func readRestartMarkers(obj client.Object, annotationKey string) map[string]restartMarker {
	raw := obj.GetAnnotations()[annotationKey]
	if raw == "" {
		return map[string]restartMarker{}
	}

	markers := map[string]restartMarker{}
	if err := json.Unmarshal([]byte(raw), &markers); err != nil {
		return map[string]restartMarker{}
	}

	return markers
}

// restartMarkerKey identifies the source resource whose change the marker records.
// The annotation itself lives on a workload, and a workload is only ever matched by a
// source resource in its own namespace, so the kind and name are enough to name the
// source unambiguously.
func restartMarkerKey(resourceType matcher.ResourceType, resourceName string) string {
	return resourceType.Kind() + "/" + resourceName
}

// recordRestart records the source hash on the workload, so a replayed event does not
// delete the same pods again. The annotation is on the workload, not its pod template,
// so it triggers no rollout.
//
// The marker holds one entry per source resource, so it is merged with what the
// workload already carries: two CiliumNodeConfigs matched by the same workload must
// not overwrite each other's entry. Merging is only correct against the current
// object, so the workload is read again immediately before the patch and the patch
// carries that read's resource version, which makes the API server reject it if the
// workload changed in the meantime. A rejection is retried against a fresh read, the
// same way an Update is retried.
func (h *ReloadHandler) recordRestart(ctx context.Context, w workload.Workload, batch restartBatch, hash string) error {
	key := client.ObjectKeyFromObject(w.GetObject())

	// A deep copy to read into: w's object may be the one the manager's cache holds,
	// and writing annotations onto it would leak an unapplied change into every later
	// read of that workload.
	live, ok := copyAsObject(w.GetObject())
	if !ok {
		return fmt.Errorf("unable to record restart of %s/%s: unexpected object type %T", key.Namespace, key.Name, w.GetObject())
	}

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		if err := h.Client.Get(ctx, key, live); err != nil {
			return fmt.Errorf("unable to read workload %s/%s to record its restart: %w", key.Namespace, key.Name, err)
		}

		patched, ok := copyAsObject(live)
		if !ok {
			return fmt.Errorf("unable to record restart of %s/%s: unexpected object type %T", key.Namespace, key.Name, live)
		}

		markers := readRestartMarkers(patched, h.LastRestartedFromAnnotation)
		markers[restartMarkerKey(batch.ResourceType, batch.ResourceName)] = restartMarker{Hash: hash, RestartedAt: time.Now().UTC()}

		value, err := json.Marshal(markers)
		if err != nil {
			return fmt.Errorf("failed to marshal restart markers: %w", err)
		}

		annotations := patched.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}

		annotations[h.LastRestartedFromAnnotation] = string(value)
		patched.SetAnnotations(annotations)

		// The resource version of the read above goes into the patch, so the API
		// server rejects it - and the retry starts over from a fresh read - if the
		// workload changed while the pods were being deleted.
		if err := h.Client.Patch(ctx, patched, client.MergeFromWithOptions(live, client.MergeFromWithOptimisticLock{}), client.FieldOwner(workload.FieldManager)); err != nil {
			return fmt.Errorf("unable to record restart of %s/%s: %w", key.Namespace, key.Name, err)
		}

		return nil
	})

	return err
}

// copyAsObject deep-copies a workload object into a value the client can read into or
// patch.
func copyAsObject(obj client.Object) (client.Object, bool) {
	copied, ok := obj.DeepCopyObject().(client.Object)

	return copied, ok
}
