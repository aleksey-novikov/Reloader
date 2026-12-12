package controller_test

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/stakater/Reloader/internal/pkg/alerting"
	"github.com/stakater/Reloader/internal/pkg/controller"
	"github.com/stakater/Reloader/internal/pkg/events"
	"github.com/stakater/Reloader/internal/pkg/metrics"
	"github.com/stakater/Reloader/internal/pkg/reload"
	"github.com/stakater/Reloader/internal/pkg/testutil"
	"github.com/stakater/Reloader/internal/pkg/webhook"
	"github.com/stakater/Reloader/internal/pkg/workload"
	"github.com/stakater/Reloader/pkg/config"
)

// testDeps holds shared test dependencies.
type testDeps struct {
	client        *fake.ClientBuilder
	log           logr.Logger
	cfg           *config.Config
	reloadService *reload.Service
	registry      *workload.Registry
	collectors    *metrics.Collectors
	eventRecorder *events.Recorder
	webhookClient *webhook.Client
	alerter       alerting.Alerter
}

// newTestDeps creates shared test dependencies for reconciler tests.
func newTestDeps(t *testing.T, cfg *config.Config, objects ...runtime.Object) testDeps {
	t.Helper()
	log := testr.New(t)
	collectors := metrics.NewCollectors()
	return testDeps{
		client: fake.NewClientBuilder().
			WithScheme(testutil.NewScheme()).
			WithRuntimeObjects(objects...),
		log:           log,
		cfg:           cfg,
		reloadService: reload.NewService(cfg, log),
		registry: workload.NewRegistry(
			workload.RegistryOptions{
				ArgoRolloutsEnabled:       cfg.ArgoRolloutsEnabled,
				DeploymentConfigEnabled:   cfg.DeploymentConfigEnabled,
				RolloutStrategyAnnotation: cfg.Annotations.RolloutStrategy,
			},
		),
		collectors:    &collectors,
		eventRecorder: events.NewRecorder(nil),
		webhookClient: webhook.NewClient("", log),
		alerter:       &alerting.NoOpAlerter{},
	}
}

// newTestDepsWithInterceptors is newTestDeps for the objects and client interceptors
// a test needs to simulate behaviour the fake client does not implement, such as a
// controller recreating a deleted pod. The built client is returned alongside the
// dependencies, since interceptors can only be attached once.
func newTestDepsWithInterceptors(
	t *testing.T,
	cfg *config.Config,
	interceptors interceptor.Funcs,
	objects ...client.Object,
) (testDeps, client.Client) {
	t.Helper()

	deps := newTestDeps(t, cfg)
	for _, obj := range objects {
		deps.client = deps.client.WithObjects(obj)
	}

	return deps, deps.client.WithInterceptorFuncs(interceptors).Build()
}

// newTestDepsWithWebhook is newTestDepsWithInterceptors for a test that points
// Reloader at a webhook endpoint instead of letting it change the cluster.
func newTestDepsWithWebhook(t *testing.T, cfg *config.Config, url string, objects ...client.Object) (testDeps, client.Client) {
	t.Helper()

	deps, cl := newTestDepsWithInterceptors(t, cfg, interceptor.Funcs{}, objects...)
	deps.webhookClient = webhook.NewClient(url, deps.log)

	return deps, cl
}

// reconcilerDeps assembles the dependencies shared by the generic resource
// reconcilers, so tests only have to say which client to use.
func (d testDeps) reconcilerDeps(cl client.Client) controller.ResourceReconcilerDeps {
	return controller.ResourceReconcilerDeps{
		Client:        cl,
		APIReader:     cl,
		Log:           d.log,
		Config:        d.cfg,
		ReloadService: d.reloadService,
		Registry:      d.registry,
		Collectors:    d.collectors,
		EventRecorder: d.eventRecorder,
		WebhookClient: d.webhookClient,
		Alerter:       d.alerter,
		PauseHandler:  reload.NewPauseHandler(d.cfg),
	}
}

// newConfigMapReconciler creates a ConfigMapReconciler for testing.
func newConfigMapReconciler(t *testing.T, cfg *config.Config, objects ...runtime.Object) *controller.ConfigMapReconciler {
	t.Helper()
	deps := newTestDeps(t, cfg, objects...)
	return controller.NewConfigMapReconciler(
		deps.client.Build(),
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
}

// newSecretReconciler creates a SecretReconciler for testing.
func newSecretReconciler(t *testing.T, cfg *config.Config, objects ...runtime.Object) *controller.SecretReconciler {
	t.Helper()
	deps := newTestDeps(t, cfg, objects...)
	return controller.NewSecretReconciler(
		deps.client.Build(),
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
}

// newNamespaceReconciler creates a NamespaceReconciler for testing.
func newNamespaceReconciler(t *testing.T, cfg *config.Config, cache *controller.NamespaceCache, objects ...runtime.Object) *controller.NamespaceReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(objects...).
		Build()

	return &controller.NamespaceReconciler{
		Client: fakeClient,
		Log:    testr.New(t),
		Config: cfg,
		Cache:  cache,
	}
}

// reconcileRequest creates a ctrl.Request for the given name and namespace.
func reconcileRequest(name, namespace string) ctrl.Request {
	return ctrl.Request{
		NamespacedName: types.NamespacedName{
			Name:      name,
			Namespace: namespace,
		},
	}
}

// namespaceRequest creates a ctrl.Request for a namespace (no namespace field needed).
func namespaceRequest(name string) ctrl.Request {
	return ctrl.Request{
		NamespacedName: types.NamespacedName{Name: name},
	}
}

// assertReconcileSuccess runs reconcile and asserts no error and no requeue.
func assertReconcileSuccess(t *testing.T, reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}, req ctrl.Request) {
	t.Helper()
	result, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile failed: %v", err)
	}
	if result.RequeueAfter > 0 {
		t.Error("Should not requeue")
	}
}

// assertReconcileRequeue runs reconcile and asserts it asked to be retried after a
// delay, which is how a reload that did not finish reports itself.
func assertReconcileRequeue(t *testing.T, reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}, req ctrl.Request, want time.Duration) {
	t.Helper()
	result, err := reconciler.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("Reconcile failed: %v", err)
	}
	if result.RequeueAfter != want {
		t.Errorf("Reconcile requeue = %v, want %v", result.RequeueAfter, want)
	}
}

// assertReconcileFailure runs reconcile and asserts it failed, which is how a reload
// that could not even start reports itself so the work is retried. The error is
// returned so a test can check what the operator was told to do about it.
func assertReconcileFailure(t *testing.T, reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}, req ctrl.Request) error {
	t.Helper()

	_, err := reconciler.Reconcile(context.Background(), req)
	if err == nil {
		t.Fatal("Reconcile succeeded, want an error so the work is retried")
	}

	return err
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

// markPodReady makes a pod report ready, mirroring what kubelet does once its
// containers pass their probes.
func markPodReady(pod *corev1.Pod) *corev1.Pod {
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}

	return pod
}

// podIsReady reports whether a pod has a ready condition that is true.
func podIsReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}

	return false
}

// getDeployment reads a deployment from the fake client, failing the test if it is gone.
func getDeployment(t *testing.T, cl client.Client, name string) *appsv1.Deployment {
	t.Helper()

	deployment := &appsv1.Deployment{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, deployment); err != nil {
		t.Fatalf("failed to get deployment %s: %v", name, err)
	}

	return deployment
}

// podStillExists reports whether a "default"-namespace pod is still readable.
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
