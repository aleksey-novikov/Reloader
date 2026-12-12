<p align="center">
  <img src="assets/web/reloader.jpg" alt="Reloader" width="40%"/>
</p>

[![💖 Sponsor Our Work](https://img.shields.io/badge/Sponsor%20Our%20Work-FF8C00?style=flat-square&logo=github-sponsors&logoColor=white)](https://github.com/sponsors/stakater?utm_source=github&utm_medium=readme&utm_campaign=reloader)
[![🚀 We're Hiring](https://img.shields.io/badge/We%27re%20Hiring-2EA44F?style=flat-square&logo=rocket&logoColor=white)](https://www.stakater.com/careers/?utm_source=github&utm_medium=readme&utm_campaign=reloader)
[![Go Report Card](https://goreportcard.com/badge/github.com/stakater/reloader?style=flat-square)](https://goreportcard.com/report/github.com/stakater/reloader)
[![Go Doc](https://img.shields.io/badge/godoc-reference-blue.svg?style=flat-square)](https://godoc.org/github.com/stakater/reloader)
[![Release](https://img.shields.io/github/release/stakater/reloader.svg?style=flat-square)](https://github.com/stakater/reloader/releases/latest)
[![GitHub tag](https://img.shields.io/github/tag/stakater/reloader.svg?style=flat-square)](https://github.com/stakater/reloader/releases/latest)
[![Docker Pulls](https://img.shields.io/docker/pulls/stakater/reloader.svg?style=flat-square)](https://hub.docker.com/r/stakater/reloader/)
[![GitHub Stars](https://img.shields.io/github/stars/stakater/Reloader.svg?style=flat-square)](https://github.com/stakater/Reloader)
[![license](https://img.shields.io/github/license/stakater/reloader.svg?style=flat-square)](LICENSE)

## 📢 Reloader v2 is here

Reloader v2, rebuilt on the [Operator SDK](https://sdk.operatorframework.io/), has been released. All new development happens on the [`v2`](https://github.com/stakater/Reloader/tree/v2) branch.

The `master` branch (Reloader v1) is **feature-frozen** and will only receive security and critical bug fixes. Please open new feature requests and pull requests against `v2`, and see the [contribution guide](#contributing) for branch and PR title rules.

## 🔁 What is Reloader?

Reloader is a Kubernetes controller that automatically triggers rollouts of workloads (like Deployments, StatefulSets, and more) whenever referenced `Secrets`, `ConfigMaps` or **optionally CSI-mounted secrets** are updated.

In a traditional Kubernetes setup, updating a `Secret` or `ConfigMap` does not automatically restart or redeploy your workloads. This can lead to stale configurations running in production, especially when dealing with dynamic values like credentials, feature flags, or environment configs.

Reloader bridges that gap by ensuring your workloads stay in sync with configuration changes — automatically and safely.

📚 Full documentation is available at [Stakater documentation site](https://docs.stakater.com/reloader/)

## 🚀 Why Reloader?

- ✅ **Zero manual restarts**: No need to manually rollout workloads after config/secret changes.
- 🔒 **Secure by design**: Ensure your apps always use the most up-to-date credentials or tokens.
- 🛠️ **Flexible**: Works with all major workload types — Deployment, StatefulSet, Daemonset, ArgoRollout, and more.
- ⚡ **Fast feedback loop**: Ideal for CI/CD pipelines where secrets/configs change frequently.
- 🔄 **Out-of-the-box integration**: Just label your workloads and let Reloader do the rest.

## 🔧 How It Works?

```mermaid
flowchart LR
  ExternalSecret -->|Creates| Secret
  SealedSecret -->|Creates| Secret
  Certificate -->|Creates| Secret
  Secret -->|Watched by| Reloader
  ConfigMap -->|Watched by| Reloader

  Reloader -->|Triggers Rollout| Deployment
  Reloader -->|Triggers Rollout| DeploymentConfig
  Reloader -->|Triggers Rollout| Daemonset
  Reloader -->|Triggers Rollout| Statefulset
  Reloader -->|Triggers Rollout| ArgoRollout
  Reloader -->|Triggers Job| CronJob
  Reloader -->|Sends Notification| Slack,Teams,Webhook
```

- Sources like `ExternalSecret`, `SealedSecret`, or `Certificate` from `cert-manager` can create or manage Kubernetes `Secrets` — but they can also be created manually or delivered through GitOps workflows.
- `Secrets` and `ConfigMaps` are watched by Reloader.
- When changes are detected, Reloader automatically triggers a rollout of the associated workloads, ensuring your app always runs with the latest configuration.

## 🏢 Reloader Enterprise

Reloader OSS is free and production-proven with 24B+ downloads.

For teams with stricter requirements:

| Need | Enterprise |
|------|-----------|
| CVE-free, signed images with SBOM | ✅ |
| SLA-backed support from Kubernetes experts | ✅ |
| Artifact provenance for compliance audits | ✅ |
| Dedicated escalation path | ✅ |

→ [Contact Sales](mailto:sales@stakater.com) for info about Reloader Enterprise.

## ⚡ Quick Start

### 1. Install Reloader

Follow any of this [installation options](#-installation).

### 2. Annotate Your Workload

To enable automatic reload for a Deployment:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: my-app
  annotations:
    reloader.stakater.com/auto: "true"
spec:
  template:
    metadata:
      labels:
        app: my-app
    spec:
      containers:
        - name: app
          image: your-image
          envFrom:
            - configMapRef:
                name: my-config
            - secretRef:
                name: my-secret
```

This tells Reloader to watch the `ConfigMap` and `Secret` referenced in this deployment. When either is updated, it will trigger a rollout.

## 🧩 Usage

Reloader supports multiple annotation-based controls to let you **customize when and how your Kubernetes workloads are reloaded** upon changes in `Secrets` or `ConfigMaps`.

Kubernetes does not trigger pod restarts when a referenced `Secret` or `ConfigMap` is updated. Reloader bridges this gap by watching for changes and automatically performing rollouts — but it gives you full control via annotations, so you can:

- Reload **all** resources by default
- Restrict reloads to only **Secrets** or only **ConfigMaps**
- Watch only **specific resources**
- Use **opt-in via tagging** (`search` + `match`)
- Exclude workloads you don’t want to reload

### 1. 🔁 Automatic Reload (Default)

Use these annotations to automatically restart the workload when referenced `Secrets` or `ConfigMaps` change.

| Annotation                                 | Description                                                          |
|--------------------------------------------|----------------------------------------------------------------------|
| `reloader.stakater.com/auto: "true"`       | Reloads workload when any referenced ConfigMap or Secret changes     |
| `secret.reloader.stakater.com/auto: "true"`| Reloads only when referenced Secret(s) change                        |
| `configmap.reloader.stakater.com/auto: "true"`| Reloads only when referenced ConfigMap(s) change                  |

### 2. 📛 Named Resource Reload (Specific Resource Annotations)

These annotations allow you to manually define which ConfigMaps or Secrets should trigger a reload, regardless of whether they're used in the pod spec.

| Annotation                                          | Description                                                                          |
|-----------------------------------------------------|--------------------------------------------------------------------------------------|
| `secret.reloader.stakater.com/reload: "my-secret"`  | Reloads when specific Secret(s) change, regardless of how they're used              |
| `configmap.reloader.stakater.com/reload: "my-config"`| Reloads when specific ConfigMap(s) change, regardless of how they're used         |

#### Use when

1. ✅ This is useful in tightly scoped scenarios where config is shared but reloads are only relevant in certain cases.
1. ✅ Use this when you know exactly which resource(s) matter and want to avoid auto-discovery or searching altogether.

### 3. 🎯 Targeted Reload (Match + Search Annotations)

This pattern allows fine-grained reload control — workloads only restart if the Secret/ConfigMap is both:

1. Referenced by the workload
1. Explicitly annotated with `match: true`

| Annotation                                | Applies To   | Description                                                                 |
|-------------------------------------------|--------------|-----------------------------------------------------------------------------|
| `reloader.stakater.com/search: "true"`    | Workload     | Enables search mode (only reloads if matching secrets/configMaps are found) |
| `reloader.stakater.com/match: "true"`     | ConfigMap/Secret | Marks the config/secret as eligible for reload in search mode              |

#### How it works

1. The workload must have: `reloader.stakater.com/search: "true"`
1. The ConfigMap or Secret must have: `reloader.stakater.com/match: "true"`
1. The resource (ConfigMap or Secret) must also be referenced in the workload (via env, `volumeMount`, etc.)

#### Use when

1. ✅ You want to reload a workload only if it references a ConfigMap or Secret that has been explicitly tagged with `reloader.stakater.com/match: "true"`.
1. ✅ Use this when you want full control over which shared or system-wide resources trigger reloads. Great in multi-tenant clusters or shared configs.

### ⛔ Resource-Level Ignore Annotation

When you need to prevent specific ConfigMaps or Secrets from triggering any reloads, use the ignore annotation on the resource itself:

```yaml
apiVersion: v1
kind: ConfigMap  # or Secret
metadata:
  name: my-config
  annotations:
    reloader.stakater.com/ignore: "true"
```

This instructs Reloader to skip all reload logic for that resource across all workloads.

### 4. ⚙️ Workload-Specific Rollout Strategy (Argo Rollouts Only)

Note: This is only applicable when using [Argo Rollouts](https://argoproj.github.io/argo-rollouts/). It is ignored for standard Kubernetes `Deployments`, `StatefulSets`, or `DaemonSets`. To use this feature, Argo Rollouts support must be enabled in Reloader (for example via --is-argo-rollouts=true).

By default, Reloader triggers the Argo Rollout controller to perform a standard rollout by updating the pod template. This works well in most cases, however, because this modifies the workload spec, GitOps tools like ArgoCD will detect this as "Configuration Drift" and mark your application as OutOfSync.

To avoid that, you can switch to the **restart** strategy, which simply restarts the pod without changing the pod template.

```yaml
metadata:
  annotations:
    reloader.stakater.com/rollout-strategy: "restart"
```

| Value              | Behavior                                                        |
|--------------------|-----------------------------------------------------------------|
| `rollout` (default) | Updates pod template metadata to trigger a rollout             |
| `restart`           | Deletes the pod to restart it without patching the template    |

✅ Use `restart` if:

1. You're using GitOps and want to avoid drift
1. You want a quick restart without changing the workload spec
1. Your platform restricts metadata changes

This setting affects Argo Rollouts behavior, not Argo CD sync settings.

### 5. ❗ Annotation Behavior Rules & Compatibility

- `reloader.stakater.com/auto` and `reloader.stakater.com/search` **cannot be used together** — the `auto` annotation takes precedence.
- If both `auto` and its typed versions (`secret.reloader.stakater.com/auto`, `configmap.reloader.stakater.com/auto`) are used, **only one needs to be true** to trigger a reload.
- Setting `reloader.stakater.com/auto: "false"` explicitly disables reload for that workload.
- If `--auto-reload-all` is enabled on the controller:
    - All workloads are treated as if they have `auto: "true"` unless they explicitly set it to `"false"`.
    - Missing or unrecognized annotation values are treated as `"false"`.

### 6. 🔔 Alerting on Reload

Reloader can optionally **send alerts** whenever it triggers a rolling upgrade for a workload (e.g., `Deployment`, `StatefulSet`, etc.).

These alerts are sent to a configured **webhook endpoint**, which can be a generic receiver or services like Slack, Microsoft Teams, Google Chat or Webex.

To enable this feature, update the `reloader.env.secret` section in your `values.yaml` (when installing via Helm):

```yaml
reloader:
  deployment:
    env:
      secret:
        ALERT_ON_RELOAD: "true"                    # Enable alerting (default: false)
        ALERT_SINK: "slack"                        # Options: slack, teams, gchat, webex or webhook (default: webhook)
        ALERT_WEBHOOK_URL: "<your-webhook-url>"    # Required if ALERT_ON_RELOAD is true
        ALERT_ADDITIONAL_INFO: "Triggered by Reloader in staging environment"
```

### 7. ⏸️ Pause Deployments

This feature allows you to pause rollouts for a deployment for a specified duration, helping to prevent multiple restarts when several ConfigMaps or Secrets are updated in quick succession.

| Annotation                                              | Applies To   | Description                                                                 |
|---------------------------------------------------------|--------------|-----------------------------------------------------------------------------|
| `deployment.reloader.stakater.com/pause-period: "5m"`   | Deployment   | Pauses reloads for the specified period (e.g., `5m`, `1h`)                  |

#### How it works

1. Add the `deployment.reloader.stakater.com/pause-period` annotation to your Deployment, specifying the pause duration (e.g., `"5m"` for five minutes).
1. When a watched ConfigMap or Secret changes, Reloader will still trigger a reload event, but if the deployment is paused, the rollout will have no effect until the pause period has elapsed.
1. This avoids repeated restarts if multiple resources are updated close together.

#### Use when

1. ✅ Your deployment references multiple ConfigMaps or Secrets that may be updated at the same time.
1. ✅ You want to minimize unnecessary rollouts and reduce downtime caused by back-to-back configuration changes.

### 8. 🔐 CSI Secret Provider Support

Reloader supports the [Secrets Store CSI Driver](https://secrets-store-csi-driver.sigs.k8s.io/), which allows mounting secrets from external secret stores (like AWS Secrets Manager, Azure Key Vault, HashiCorp Vault) directly into pods.
Unlike Kubernetes Secret objects, CSI-mounted secrets do not always trigger native Kubernetes update events. Reloader solves this by watching CSI status resources and restarting affected workloads when mounted secret versions change.

#### How it works

When secret rotation is enabled, the Secrets Store CSI Driver updates a Kubernetes resource called: `SecretProviderClassPodStatus`

This resource reflects the currently mounted secret versions for a pod.
Reloader watches these updates and triggers a rollout when a change is detected.

#### Prerequisites

- Secrets Store CSI Driver must be installed in your cluster
- Secret rotation enabled in the CSI driver.
- Enable CSI integration in Reloader: `--enable-csi-integration=true`

#### Annotations for CSI-mounted Secrets

| Annotation                                                                   | Description                                                                                                                 |
|------------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------|
| `reloader.stakater.com/auto: "true"`                                         | Global Discovery: Automatically discovers and reloads the workload when any mounted ConfigMap or Secret is updated.         |
| `secretproviderclass.reloader.stakater.com/auto: 'true'`                     | CSI Discovery: Specifically watches for updates to all SecretProviderClasses used by the workload (CSI driver integration). |
| `secretproviderclass.reloader.stakater.com/reload: "my-secretproviderclass"` | Targeted Reload: Only reloads the workload when the specifically named SecretProviderClass(es) are updated.                 |

Reloader monitors changes at the **per-secret level** by watching the `SecretProviderClassPodStatus`. Make sure each secret you want to monitor is properly defined with a `secretKey` in your `SecretProviderClass`:

```yaml
apiVersion: secrets-store.csi.x-k8s.io/v1
kind: SecretProviderClass
metadata:
  name: vault-reloader-demo
  namespace: test
spec:
  provider: vault
  parameters:
    vaultAddress: "http://vault.vault.svc:8200"
    vaultSkipTLSVerify: "true"
    roleName: "demo-role"
    objects: |
      - objectName: "password"
        secretPath: "secret/data/reloader-demo"
        secretKey: "password"
```

***Important***: Reloader tracks changes to individual secrets (identified by `secretKey`). If your SecretProviderClass doesn't specify `secretKey` for each object, Reloader may not detect updates correctly.

#### Notes & Limitations

Reloader reacts to CSI status changes, not direct updates to external secret stores
Secret rotation must be enabled in the CSI driver for updates to be detected
CSI limitations (such as `subPath` mounts) still apply and may require pod restarts
If secrets are synced to Kubernetes Secret objects, standard Reloader behavior applies and CSI support may not be required
`--resource-label-selector` is not applied to CSI watches: it scopes ConfigMaps/Secrets only, since `SecretProviderClassPodStatus` objects are managed by the CSI driver and cannot carry user labels. CSI reloads continue to work when a label selector is configured

### 9. 🌱 Cilium `CiliumNodeConfig` Support

Reloader supports [Cilium](https://cilium.io) [`CiliumNodeConfig`](https://docs.cilium.io/en/stable/operations/upgrade/#ciliumnodeconfig) resources, the CRD Cilium uses to override agent configuration (`spec.defaults`) for the nodes matched by `spec.nodeSelector`.

A `CiliumNodeConfig` change is applied by the Cilium agent, but workloads that talk to Cilium (CNI plugins, agents-sidecar setups, network debug tools, DaemonSets reading agent config, etc.) often need a restart of their own to pick the new values up. Reloader watches `CiliumNodeConfig` objects and **deletes the pods** of the annotated workloads that run on a node the resource selects.

#### How it works

Reloader hashes the meaningful parts of a `CiliumNodeConfig` — every `spec.defaults` key/value pair plus the rendered `spec.nodeSelector` (`matchLabels` and `matchExpressions`) — and compares it with the hash of the previous version. When the hash changes, for every workload annotated for that `CiliumNodeConfig` Reloader:

1. matches the nodes of the cluster against `spec.nodeSelector` (an absent or empty selector matches every node, and then no node is read at all);
2. finds the pods the workload owns (directly, or through its ReplicaSets, ReplicationControllers or Jobs) that are scheduled on one of those nodes;
3. deletes those pods one at a time, letting the workload controller recreate them with the new agent configuration in place.

The pods are deleted **one at a time**: after deleting a pod, Reloader waits until the workload has replaced it with a pod that is `Ready` before deleting the next one, so the workload keeps serving traffic while it restarts. `--pod-restart-timeout` (default `300s`) bounds that wait and `--pod-restart-poll-interval` (default `2s`) sets how often readiness is checked. Set `--pod-restart-timeout=0` to delete every matching pod at once. If a replacement never becomes ready, Reloader logs an error, records the `wait_pod_ready_timeout` error metric and leaves the remaining pods of that workload alone; the restart is reported as incomplete, the change is *not* recorded as done, and Reloader looks at the resource again after `--pod-restart-timeout`.

The pod template is **not** touched: `--reload-strategy` is ignored for `CiliumNodeConfig`, no `STAKATER_*` env var is injected and no `reloader.stakater.com/last-reloaded-from` annotation is written, so no rollout is triggered beyond the pods that actually run on a selected node. Pods that are already terminating, and pods that already finished (completed job pods), are left alone.

Because deleting pods is not idempotent the way patching a pod template is, Reloader records the hash of the change on the workload itself, in the `reloader.stakater.com/last-restarted-from` annotation. A replayed event for the same hash does not delete the pods again; a later change to the `CiliumNodeConfig` does.

#### Prerequisites

- Cilium must be installed in your cluster (Reloader auto-detects the `cilium.io` CRDs and prefers `cilium.io/v2`, falling back to `cilium.io/v2alpha1`; if no Cilium CRDs are found the integration is disabled with a log line)
- Enable Cilium integration in Reloader: `--enable-cilium-node-config-integration=true`
- Reloader's ServiceAccount needs:
  - `get`, `list`, `watch` on `cilium.io/ciliumnodeconfigs`
  - `get`, `list`, `watch`, `delete` on `pods`
  - `get`, `list`, `watch` on `nodes`, but only when a `CiliumNodeConfig` actually sets `spec.nodeSelector` (nodes are cluster-scoped, so only a ClusterRole can grant this. In namespace-scoped mode — `--watch-namespace`, or the Helm chart's `reloader.watchGlobally=false` — Reloader renders no ClusterRole and reports that it cannot read nodes for such a resource; a `CiliumNodeConfig` without `spec.nodeSelector` needs no node access at all)

The Helm chart grants all three automatically when `enableCiliumNodeConfigIntegration` is set.

#### Annotations for `CiliumNodeConfig`

| Annotation | Description |
|------------------------------------------------------------------------------|----------------------------------------------------------------------------------------|
| `reloader.stakater.com/auto: "true"` | Global discovery: reload the workload when any watched resource (ConfigMap, Secret, …) changes. |
| `ciliumnodeconfig.reloader.stakater.com/auto: "true"` | Cilium discovery: restart the pods of the workload when any `CiliumNodeConfig` in its namespace changes. |
| `ciliumnodeconfig.reloader.stakater.com/reload: "my-ciliumnodeconfig"` | Targeted restart: only restart the pods when the specifically named `CiliumNodeConfig`(s) change. |
| `ciliumnodeconfigs.exclude.reloader.stakater.com/reload: "noisy-cnc"` | Exclude the named `CiliumNodeConfig`s from triggering restarts of this workload. |

`CiliumNodeConfig` is not mounted into pods, so matching is **annotation-only**: a workload is restarted only if it carries one of the annotations above.

```yaml
apiVersion: cilium.io/v2
kind: CiliumNodeConfig
metadata:
  name: reloader-demo
  namespace: kube-system
spec:
  nodeSelector:
    matchLabels:
      kubernetes.io/os: linux
  defaults:
    enable-l7-proxy: "true"
    bpf-map-dynamic-size-ratio: "0.0025"
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: my-network-agent
  namespace: kube-system
  annotations:
    ciliumnodeconfig.reloader.stakater.com/reload: "reloader-demo"
spec:
  # ...
```

#### Notes & Limitations

- `CiliumNodeConfig` is a **namespaced** resource: only workloads in the same namespace as the `CiliumNodeConfig` can be matched by it.
- Reloader reacts to `CiliumNodeConfig` changes, not to Cilium agent restarts. Cilium itself reloads agent config without a pod restart; Reloader only restarts the pods of the workloads *you* annotate.
- Only pods already scheduled on a node matched by `spec.nodeSelector` are deleted, so a workload pod that has not been placed yet, or that is placed on a node the `CiliumNodeConfig` does not select, is left alone.
- Deleting a `CiliumNodeConfig` never restarts pods, even with `--reload-on-delete=true`. A delete event carries no `spec`, so Reloader cannot know which nodes the resource used to select, and restarting every annotated pod in the namespace would be much wider than the change you made. Cilium reverts the agent config by itself when the resource is removed; if your workloads must pick the reverted config up, change the `CiliumNodeConfig` first and let Reloader restart them, then delete it.
- Deleting pods is disruptive in the same way a rollout is: use a `PodDisruptionBudget` on the workload if the restart needs to be rate-limited.
- `--reload-strategy` has no effect on `CiliumNodeConfig`; the pod template is never modified.
- `--resource-label-selector` is not applied to `CiliumNodeConfig` watches, since Cilium-managed CRDs typically cannot carry user labels.
- `--resources-to-ignore=ciliumnodeconfigs` disables the watches even when the integration flag is on.
- Annotation keys can be overridden with `--ciliumnodeconfig-auto-annotation`, `--ciliumnodeconfig-annotation` and `--ciliumnodeconfig-exclude-annotation`. The restart marker is written to the key set by `--last-restarted-from-annotation`.

## 🚀 Installation

### 1. 📦 Helm

Reloader can be installed in multiple ways depending on your Kubernetes setup and preference. Below are the supported methods:

```bash
helm repo add stakater https://stakater.github.io/stakater-charts
helm repo update
helm install reloader stakater/reloader
```

➡️ See full Helm configuration in the [chart README](./deployments/kubernetes/chart/reloader/README.md).

### 2. 📄 Vanilla Manifests

Apply raw Kubernetes manifests directly:

```bash
kubectl apply -f https://raw.githubusercontent.com/stakater/Reloader/master/deployments/kubernetes/reloader.yaml
```

### 3. 🧱 Vanilla Kustomize

Use the built-in Kustomize support:

```bash
kubectl apply -k https://github.com/stakater/Reloader/deployments/kubernetes
```

### 4. 🛠️ Custom Kustomize Setup

You can create your own `kustomization.yaml` and use Reloader’s as a base:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization

resources:
  - https://github.com/stakater/Reloader/deployments/kubernetes

namespace: reloader
```

### 5. ⚖️ Default Resource Requests and Limits

By default, Reloader is deployed with the following resource requests and limits:

```yaml
resources:
  limits:
    cpu: 150m
    memory: 512Mi
  requests:
    cpu: 10m
    memory: 128Mi
```

### 6. ⚙️ Optional runtime configurations

These flags let you customize Reloader's behavior globally, at the Reloader controller level.

#### 1. 🔁 Reload Behavior

| Flag | Description |
|------|-------------|
| `--reload-on-create=true` | Reload workloads when a watched ConfigMap or Secret is created |
| `--reload-on-delete=true` | Reload workloads when a watched ConfigMap or Secret is deleted |
| `--auto-reload-all=true` | Automatically reload all workloads unless opted out (`auto: "false"`) |
| `--reload-strategy=env-vars` | Strategy to use for triggering reload (`env-vars` or `annotations`) |
| `--pod-restart-timeout=300s` | How long a restarted pod has to be replaced by a ready pod before the next pod of the same workload is restarted. Set to `0` to restart all pods at once |
| `--pod-restart-poll-interval=2s` | How often readiness of a restarted pod is checked |
| `--log-format=json` | Enable JSON-formatted logs for better machine readability |

##### Reload Strategies

Reloader supports multiple strategies for triggering rolling updates when a watched `ConfigMap` or `Secret` changes. You can configure the strategy using the `--reload-strategy` flag.

| Strategy     | Description |
|--------------|-------------|
| `env-vars` (default) | Adds a dummy environment variable to any container referencing the changed resource (e.g., `Deployment`, `StatefulSet`, etc.). This forces Kubernetes to perform a rolling update. |
| `annotations` | Adds a `reloader.stakater.com/last-reloaded-from` annotation to the pod template metadata. Ideal for GitOps tools like ArgoCD, as it avoids triggering unwanted sync diffs. |

- The `env-vars` strategy is the default and works in most setups.
- The `annotations` strategy is preferred in **GitOps environments** to prevent config drift in tools like ArgoCD or Flux.
- In `annotations` mode, a `ConfigMap` or `Secret` that is deleted and re-created will still trigger a reload (since previous state is not tracked).

#### 2. 🚫 Resource Filtering

| Flag | Description |
|------|-------------|
| `--resources-to-ignore=configmaps` | Ignore ConfigMaps |
| `--resources-to-ignore=secrets` | Ignore Secrets |
| `--resources-to-ignore=secretproviderclasses` | Ignore `SecretProviderClass`es, even when the CSI integration is enabled |
| `--resources-to-ignore=ciliumnodeconfigs` | Ignore `CiliumNodeConfig`s, even when the Cilium integration is enabled |
| `--ignored-workload-types=jobs,cronjobs` | Ignore specific workload types from reload monitoring |
| `--resource-label-selector=key=value` | Only watch ConfigMaps/Secrets with matching labels |

> **⚠️ Note:**
>
> Several resource types can be ignored at once, e.g. `--resources-to-ignore=configmaps,secrets`.
> Names are matched case-insensitively, and a name Reloader cannot watch is rejected at startup.
> ✅ **Workaround:** Scale the Reloader deployment to `0` replicas if you want to disable it completely.

**💡 Workload Type Examples:**

```bash
# Ignore only Jobs
--ignored-workload-types=jobs

# Ignore only CronJobs
--ignored-workload-types=cronjobs

# Ignore both (comma-separated)
--ignored-workload-types=jobs,cronjobs
```

> **🔧 Use Case:** Ignoring workload types is useful when you don't want certain types of workloads to be automatically reloaded.

#### 3. 🧩 Namespace Filtering

| Flag | Description |
|------|-------------|
| `--namespace-selector='key=value'` <br /> <br />`--namespace-selector='key1=value1,key2=value2'` <br /> <br />`--namespace-selector='key in (value1,value2)'`| Watch only namespaces with matching labels. See [LIST and WATCH filtering](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/#list-and-watch-filtering) for more details on label selectors |
| `--namespaces-to-ignore=ns1,ns2` | Skip specific namespaces from being watched |

#### 4. 📝 Annotation Key Overrides

These flags allow you to redefine annotation keys used in your workloads or resources:

| Flag | Overrides |
|------|-----------|
| `--auto-annotation` | Overrides `reloader.stakater.com/auto` |
| `--secret-auto-annotation` | Overrides `secret.reloader.stakater.com/auto` |
| `--configmap-auto-annotation` | Overrides `configmap.reloader.stakater.com/auto` |
| `--auto-search-annotation` | Overrides `reloader.stakater.com/search` |
| `--search-match-annotation` | Overrides `reloader.stakater.com/match` |
| `--secret-annotation` | Overrides `secret.reloader.stakater.com/reload` |
| `--configmap-annotation` | Overrides `configmap.reloader.stakater.com/reload` |
| `--configmap-exclude-annotation` | Overrides `configmaps.exclude.reloader.stakater.com/reload` |
| `--secret-exclude-annotation` | Overrides `secrets.exclude.reloader.stakater.com/reload` |
| `--secretproviderclass-auto-annotation` | Overrides `secretproviderclass.reloader.stakater.com/auto` |
| `--secretproviderclass-annotation` | Overrides `secretproviderclass.reloader.stakater.com/reload` |
| `--secretproviderclass-exclude-annotation` | Overrides `secretproviderclasses.exclude.reloader.stakater.com/reload` |
| `--ciliumnodeconfig-auto-annotation` | Overrides `ciliumnodeconfig.reloader.stakater.com/auto` |
| `--ciliumnodeconfig-annotation` | Overrides `ciliumnodeconfig.reloader.stakater.com/reload` |
| `--ciliumnodeconfig-exclude-annotation` | Overrides `ciliumnodeconfigs.exclude.reloader.stakater.com/reload` |
| `--ignore-annotation` | Overrides `reloader.stakater.com/ignore` |
| `--pause-deployment-annotation` | Overrides `deployment.reloader.stakater.com/pause-period` |
| `--pause-deployment-time-annotation` | Overrides `deployment.reloader.stakater.com/paused-at` |
| `--last-restarted-from-annotation` | Overrides `reloader.stakater.com/last-restarted-from` |

### 5. 🕷️ Debugging

| Flag | Description |
|---  |-------------|
| `--enable-pprof` | Enables `pprof` for profiling |
| `--pprof-addr` | Address to start `pprof` server on. Default is `:6060` |

## Compatibility

Reloader is compatible with Kubernetes >= 1.19

## 🏢 Adopters

Reloader has **24B+ Docker pulls** across thousands of Kubernetes clusters worldwide.

If you're running Reloader in production, we'd love to hear from you:

- 💬 **Share your story** → [Show & Tell Discussion](https://github.com/stakater/Reloader/discussions/1137)
- 🏷️ **Add your logo** → [ADOPTERS.md](./adopters/ADOPTERS.md)

[See who's using Reloader →](./adopters/ADOPTERS.md)

## Help

### Have a question?

File a GitHub [issue](https://github.com/stakater/Reloader/issues).

### Talk to us on Slack

Join and talk to us on Slack for discussing Reloader:

[![Join Slack](https://stakater.github.io/README/stakater-join-slack-btn.png)](https://slack.stakater.com/)
[![Chat](https://stakater.github.io/README/stakater-chat-btn.png)](https://stakater-community.slack.com/messages/CC5S05S12)

## Contributing

### Branches and PR titles

- `master` is in feature freeze and accepts only bug fixes (`fix:`) and maintenance changes (`chore:`).
- `v2` is the active development branch. Please open pull requests for new features against `v2`.

Pull request titles must follow the [Conventional Commits](https://www.conventionalcommits.org/) format, for example `fix(chart): correct probe port`. The following prefixes are accepted on `v2`: `feat`, `fix`, `chore`, `docs`, `refactor`, `perf`, `test`, `ci`, `build` and `revert`.

### Bug Reports & Feature Requests

Please use the [issue tracker](https://github.com/stakater/Reloader/issues) to report any bugs or file feature requests.

### Developing

1. Deploy Reloader
1. Run `okteto up` to activate your development container
1. `make build`
1. `./Reloader`

PRs are welcome. In general, we follow the "fork-and-pull" Git workflow:

1. **Fork** the repo on GitHub
1. **Clone** the project to your own machine
1. **Commit** changes to your own branch
1. **Push** your work back up to your fork
1. Submit a **Pull request** so that we can review your changes

**NOTE:** Be sure to merge the latest from "upstream" before making a pull request!

## Release Processes

*Repository GitHub releases*: As requested by the community in [issue 685](https://github.com/stakater/Reloader/issues/685), Reloader is now based on a manual release process. Releases are no longer done on every merged PR to the main branch, but manually on request.

To make a GitHub release:

1. Code owners create a release branch `release-vX.Y.Z` from `master`
1. Code owners run [Init Release](https://github.com/stakater/Reloader/actions/workflows/init-branch-release.yaml) workflow to automatically generate version and manifests on the release branch
    - Set the `TARGET_BRANCH` parameter to release branch i.e. `release-vX.Y.Z`
    - Set the `TARGET_VERSION` to release version without 'v' i.e. `X.Y.Z`
1. A PR is created to bump the image version on the release branch, example: [PR-798](https://github.com/stakater/Reloader/pull/798)
1. Code owners create a GitHub release with tag `vX.Y.Z` and target branch `release-vX.Y.Z`, which triggers creation of images
1. Code owners create another branch from `master` and bump the helm chart version as well as Reloader image version.
    - Code owners create a PR with `release/helm-chart` label, example: [PR-846](https://github.com/stakater/Reloader/pull/846)

*Repository git tagging*: Push to the main branch will create a merge-image and merge-tag named `merge-${{ github.event.number }}`, for example `merge-800` when pull request number 800 is merged.

## Changelog

View the [releases page](https://github.com/stakater/Reloader/releases) to see what has changed in each release.

## License

Apache2 © [Stakater][website]

## About Stakater

[![Get started with Stakater](https://stakater.github.io/README/stakater-github-banner.png)](https://stakater.com/?utm_source=Reloader&utm_medium=github)

`Reloader` is maintained by [Stakater][website]. Like it? Please let us know at [hello@stakater.com](hello@stakater.com)

See [our other projects](https://github.com/stakater) or contact us in case of professional services and queries on [hello@stakater.com](hello@stakater.com)

[website]: https://stakater.com
