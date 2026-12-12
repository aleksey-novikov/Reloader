package controller

import (
	"context"
	"slices"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/stakater/Reloader/internal/pkg/alerting"
	"github.com/stakater/Reloader/internal/pkg/events"
	"github.com/stakater/Reloader/internal/pkg/metrics"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/internal/pkg/webhook"
	"github.com/stakater/Reloader/internal/pkg/workload"
	"github.com/stakater/Reloader/pkg/matcher"
)

// ReloadHandler handles the common reload workflow.
type ReloadHandler struct {
	Client        client.Client
	APIReader     client.Reader
	Lister        *workload.Lister
	ReloadService *reload.Service
	WebhookClient *webhook.Client
	Collectors    *metrics.Collectors
	EventRecorder *events.Recorder
	Alerter       alerting.Alerter
	PauseHandler  *reload.PauseHandler

	// PodRestartTimeout bounds how long a restarted pod is waited for to be replaced
	// by a ready pod before the next pod of the same workload is restarted. A value
	// of zero or less disables the wait, restarting all pods at once.
	PodRestartTimeout time.Duration

	// PodRestartPollInterval is how often readiness is checked while waiting.
	PodRestartPollInterval time.Duration

	// LastRestartedFromAnnotation is the annotation, on the workload itself, holding
	// the restart markers written by the pod-deletion reload path. It is the
	// config.Config.Annotations.LastRestartedFrom key, so a custom annotation set can
	// rename it like every other Reloader annotation.
	LastRestartedFromAnnotation string
}

// Process handles the reload workflow: list workloads, get decisions, webhook or apply.
func (h *ReloadHandler) Process(
	ctx context.Context,
	namespace, resourceName string,
	resourceType matcher.ResourceType,
	getDecisions func([]workload.Workload) []reload.ReloadDecision,
	log logr.Logger,
) (ctrl.Result, error) {
	workloads, err := h.Lister.List(ctx, namespace)
	if err != nil {
		log.Error(err, "failed to list workloads")
		h.Collectors.RecordError("list_workloads")
		return ctrl.Result{}, err
	}

	workloadsByKind := make(map[string]int)
	for _, w := range workloads {
		workloadsByKind[string(w.Kind())]++
	}
	for kind, count := range workloadsByKind {
		h.Collectors.RecordWorkloadsScanned(kind, count)
	}

	all := getDecisions(workloads)
	suspended := slices.ContainsFunc(all, func(d reload.ReloadDecision) bool { return d.Suspended })
	decisions := reload.FilterDecisions(all)

	matchedByKind := make(map[string]int)
	for _, d := range decisions {
		matchedByKind[string(d.Workload.Kind())]++
	}
	for kind, count := range matchedByKind {
		h.Collectors.RecordWorkloadsMatched(kind, count)
	}

	// Like the other skipped_total reasons, this counts the event, with one reason at most. Each
	// suspended workload is still named in the "skipping reload of suspended workload" log line.
	switch {
	case len(decisions) == 0 && suspended:
		h.Collectors.RecordSkipped("suspended")
	case len(decisions) == 0:
		h.Collectors.RecordSkipped("no_match")
	}

	if h.WebhookClient.IsConfigured() && len(decisions) > 0 {
		return h.sendWebhook(ctx, resourceName, namespace, resourceType, decisions, log)
	}

	return h.applyReloads(ctx, resourceName, namespace, resourceType, decisions, log)
}

// reloadAction returns the mechanism a resource type's reload uses, so a webhook
// receiver can tell a rollout from a pod restart.
func reloadAction(resourceType matcher.ResourceType) string {
	if resourceType == matcher.ResourceTypeCiliumNodeConfig {
		return webhook.ActionPodRestart
	}
	return webhook.ActionRollout
}

// renderNodeSelector renders a node selector for a webhook payload. An absent or
// empty selector matches every node and is reported as an empty string.
func renderNodeSelector(selector *metav1.LabelSelector) string {
	if selector == nil {
		return ""
	}
	// The selector has already been through the reload path's validation, so a
	// conversion error here can only come from a payload built for another reason.
	converted, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return ""
	}
	if converted.Empty() {
		return ""
	}
	return converted.String()
}

// sendWebhook reports the reload to the configured endpoint instead of carrying it
// out. The endpoint owner decides what to do with it, so nothing in the cluster is
// touched - not even for a resource whose reload Reloader would otherwise perform by
// deleting pods.
func (h *ReloadHandler) sendWebhook(
	ctx context.Context,
	resourceName, namespace string,
	resourceType matcher.ResourceType,
	decisions []reload.ReloadDecision,
	log logr.Logger,
) (ctrl.Result, error) {
	var workloads []webhook.WorkloadInfo
	var hash string
	var nodeSelector *metav1.LabelSelector
	for _, d := range decisions {
		workloads = append(
			workloads, webhook.WorkloadInfo{
				Kind:      string(d.Workload.Kind()),
				Name:      d.Workload.GetName(),
				Namespace: d.Workload.GetNamespace(),
			},
		)
		if hash == "" {
			hash = d.Hash
		}
		if nodeSelector == nil {
			nodeSelector = d.NodeSelector
		}
	}

	payload := webhook.Payload{
		Kind:         string(resourceType),
		Namespace:    namespace,
		ResourceName: resourceName,
		ResourceType: string(resourceType),
		Hash:         hash,
		Timestamp:    time.Now().UTC(),
		Action:       reloadAction(resourceType),
		NodeSelector: renderNodeSelector(nodeSelector),
		Workloads:    workloads,
	}

	actionStartTime := time.Now()
	if err := h.WebhookClient.Send(ctx, payload); err != nil {
		log.Error(err, "failed to send webhook notification")
		h.Collectors.RecordReload(false, namespace)
		h.Collectors.RecordAction("webhook", "error", time.Since(actionStartTime))
		h.Collectors.RecordError("webhook_send")
		return ctrl.Result{}, err
	}

	log.Info(
		"webhook notification sent",
		"resource", resourceName,
		"workloadCount", len(workloads),
	)
	h.Collectors.RecordReload(true, namespace)
	h.Collectors.RecordAction("webhook", "success", time.Since(actionStartTime))
	return ctrl.Result{}, nil
}

// applyReloads carries out the reload of every matched workload. A result is returned
// when a reload needs another look later; an error is returned only when nothing was
// attempted, so the reconcile is retried.
func (h *ReloadHandler) applyReloads(
	ctx context.Context,
	resourceName, resourceNamespace string,
	resourceType matcher.ResourceType,
	decisions []reload.ReloadDecision,
	log logr.Logger,
) (ctrl.Result, error) {
	// Carry this reconcile's logger, and the resource context it already holds, into
	// the update helpers rather than letting them pick up the manager's own logger.
	ctx = logf.IntoContext(ctx, log)

	// CiliumNodeConfig scopes its data to a set of nodes, so reloading it means
	// restarting the pods that run on those nodes instead of editing pod templates.
	// The pause annotations are part of a rollout, so they have no effect here.
	if resourceType == matcher.ResourceTypeCiliumNodeConfig {
		return h.restartPods(ctx, resourceName, resourceNamespace, resourceType, decisions, log)
	}

	for _, decision := range decisions {
		log.Info(
			"reloading workload",
			"workload", decision.Workload.GetName(),
			"kind", decision.Workload.Kind(),
			"reason", decision.Reason,
		)

		actionStartTime := time.Now()
		updated, err := UpdateWorkloadWithRetry(
			ctx,
			h.Client,
			h.ReloadService,
			h.PauseHandler,
			decision.Workload,
			resourceName,
			resourceType,
			resourceNamespace,
			decision.Hash,
			decision.AutoReload,
		)
		actionLatency := time.Since(actionStartTime)

		if err != nil {
			log.Error(
				err, "failed to update workload",
				"workload", decision.Workload.GetName(),
				"kind", decision.Workload.Kind(),
			)
			h.EventRecorder.ReloadFailed(decision.Workload.GetObject(), resourceType.Kind(), resourceName, err)
			h.Collectors.RecordReload(false, resourceNamespace)
			h.Collectors.RecordAction(string(decision.Workload.Kind()), "error", actionLatency)
			h.Collectors.RecordError("update_workload")
			continue
		}

		if updated {
			h.EventRecorder.ReloadSuccess(decision.Workload.GetObject(), resourceType.Kind(), resourceName)
			h.Collectors.RecordReload(true, resourceNamespace)
			h.Collectors.RecordAction(string(decision.Workload.Kind()), "success", actionLatency)
			log.Info(
				"workload reloaded successfully",
				"workload", decision.Workload.GetName(),
				"kind", decision.Workload.Kind(),
			)

			if err := h.Alerter.Send(
				ctx, alerting.AlertMessage{
					WorkloadKind:      string(decision.Workload.Kind()),
					WorkloadName:      decision.Workload.GetName(),
					WorkloadNamespace: decision.Workload.GetNamespace(),
					ResourceKind:      resourceType.Kind(),
					ResourceName:      resourceName,
					ResourceNamespace: resourceNamespace,
					Timestamp:         time.Now().UTC(),
				},
			); err != nil {
				log.Error(err, "failed to send alert")
			}
		} else {
			h.Collectors.RecordAction(string(decision.Workload.Kind()), "no_change", actionLatency)
		}
	}

	return ctrl.Result{}, nil
}
