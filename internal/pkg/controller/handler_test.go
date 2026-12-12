package controller_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stakater/Reloader/internal/pkg/alerting"
	"github.com/stakater/Reloader/internal/pkg/controller"
	"github.com/stakater/Reloader/internal/pkg/testutil"
	"github.com/stakater/Reloader/internal/pkg/webhook"
	"github.com/stakater/Reloader/pkg/config"
)

// recordingAlerter keeps every message it is asked to send.
type recordingAlerter struct {
	mu       sync.Mutex
	messages []alerting.AlertMessage
}

func (r *recordingAlerter) Send(_ context.Context, message alerting.AlertMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, message)
	return nil
}

// The alert sinks print the timestamp with a literal "UTC" label, so the
// handler has to hand them a UTC time even when the pod runs in another zone.
func TestReloadHandler_AlertTimestampIsUTC(t *testing.T) {
	original := time.Local
	time.Local = time.FixedZone("TEST", 5*60*60)
	t.Cleanup(func() { time.Local = original })

	cfg := config.NewDefault()
	cm := testutil.NewConfigMap("test-cm", "default")
	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.ConfigmapReload: "test-cm",
	})
	deps := newTestDeps(t, cfg, cm, deployment)
	alerter := &recordingAlerter{}

	reconciler := controller.NewConfigMapReconciler(
		deps.client.Build(),
		deps.log,
		deps.cfg,
		deps.reloadService,
		deps.registry,
		deps.collectors,
		deps.eventRecorder,
		deps.webhookClient,
		alerter,
		nil,
		nil,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("test-cm", "default"))

	if len(alerter.messages) != 1 {
		t.Fatalf("got %d alerts, want 1", len(alerter.messages))
	}
	if got := alerter.messages[0].Timestamp.Location(); got != time.UTC {
		t.Errorf("alert timestamp location = %v, want UTC", got)
	}
}

// TestReloadHandler_WebhookDescribesRollout checks that a resource reloaded through
// its pod template is reported as a rollout, with no node selector attached.
func TestReloadHandler_WebhookDescribesRollout(t *testing.T) {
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

	cm := testutil.NewConfigMap("test-cm", "default")
	deployment := testutil.NewDeployment("test-deployment", "default", map[string]string{
		cfg.Annotations.ConfigmapReload: "test-cm",
	})

	deps, cl := newTestDepsWithWebhook(t, cfg, server.URL, cm, deployment)
	reconciler := controller.NewConfigMapReconciler(
		cl,
		deps.log,
		deps.cfg,
		deps.reloadService,
		deps.registry,
		deps.collectors,
		deps.eventRecorder,
		deps.webhookClient,
		deps.alerter,
		nil,
		nil,
	)
	assertReconcileSuccess(t, reconciler, reconcileRequest("test-cm", "default"))

	if len(payloads) != 1 {
		t.Fatalf("got %d webhook payloads, want 1", len(payloads))
	}
	if got := payloads[0].Action; got != webhook.ActionRollout {
		t.Errorf("payload action = %q, want %q", got, webhook.ActionRollout)
	}
	if payloads[0].NodeSelector != "" {
		t.Errorf("payload node selector = %q, want empty", payloads[0].NodeSelector)
	}

	deploymentAfter := getDeployment(t, cl, "test-deployment")
	if deploymentAfter.Spec.Template.Annotations[cfg.Annotations.LastReloadedFrom] != "" {
		t.Error("expected the pod template not to be changed when a webhook is configured")
	}
}
