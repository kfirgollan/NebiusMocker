# Applications — Marketplace releases and VM app templates

> Module: `services/applications` · Image: `nebius-mocker-applications` · `NEBIUS_MOCKER_SERVICES=applications`
> M1 tier: **T1** k8s release (Helm install for `nebius/ray-cluster` on the mk8s `k3s` backend, inventory only otherwise) · T0 VM app templates · Endpoints: `deployment-manager.mkt` (K8sRelease), `apps.msp` (VmAppTemplate)

## Implementation status

| Piece | Status |
|---|---|
| `nebius.applications.v1alpha1.K8sReleaseService`: Create, Get, List (paged, by `parent_id` and `cluster_id`), Update, Delete | ✅ T1; installs charts for `nebius/ray-cluster` (k3s backend), inventory only for other products |
| Release lifecycle `status.state`: `CREATED`, `INSTALLING`, then `DEPLOYED` or `FAILED` (with `status.error_message`); `INSTALLING` then `DEPLOYED` on update | ✅ |
| Seeded product catalog (`NEBIUS_MOCKER_APPLICATIONS_PRODUCTS`) | ✅ real slugs `nebius/ray-cluster`, `nebius/grafana-and-prometheus`, `nebius/nvidia-device-plugin`, `nebius/nvidia-gpu-operator`; the rest are *(mock slugs)* |
| `values` and `set` are input-only: kept for updates, never returned | ✅ |
| Releases are deleted with their mk8s cluster (`peer.ClusterReleases`) | ✅ |
| Authorization: `applications.k8sReleases.*` for every release RPC | ✅ |
| `nebius.applications.v1alpha1.VmAppTemplateService`: Get, List | `UNIMPLEMENTED` (registered, open to any authenticated principal) |
| `nebius_applications_v1alpha1_k8s_release` resource and data source with the official provider | ✅ e2e: `test/terraform/applications` |
| `nebius applications v1alpha1 k8s-release` CLI flows | ✅ e2e: `test/cli/mk8s` |
| Installing KubeRay (`nebius/ray-cluster`) into the k3s cluster with Helm, failures in `status.error_message` | ✅ e2e: `test/mk8s` `TestK3sRayClusterRelease` (`make e2e-mk8s`) |
| Charts of the other products | Not yet (inventory only, see below) |
| `List` `filter` | Rejected with `INVALID_ARGUMENT` |

Verified against: nebius/api@4522189, terraform-provider-nebius v0.6.91, gosdk v0.2.100, nebius CLI 0.12.312, kuberay-helm 1.8.0, nebius-solutions-library `modules/kuberay` (product slugs).

Covered by unit tests (`services/applications/{domain,dal,api}`), gosdk contract tests
(`test/contract/applications_release_test.go`: CRUD, validation, cluster-delete cascade, authorization), the Terraform
e2e suite (`test/terraform/applications`) and the CLI e2e suite (`test/cli/mk8s`), all run by `make e2e`.

### Behavior notes

These follow the protos. Where they do not say what happens, the mock's choice is marked *(mock)*.

- **What is installed.** `Create`, `Update`, `Delete`, `Get` and `List` validate and store releases and walk
  `status.state`. With the mk8s `k3s` backend, a release of `nebius/ray-cluster` (or its deprecated mock alias
  `nebius/kuberay`) installs KubeRay *(mock: Nebius does not document what the product installs; its own
  nebius-solutions-library `modules/kuberay` creates the release with `product_slug = "nebius/ray-cluster"`)*; see
  "Ray Cluster product" below. **Every other product is inventory only**: the release is stored and becomes `DEPLOYED`,
  and nothing is installed. So is every release on the `mock` mk8s backend (no Kubernetes).
- **Create** needs `spec.cluster_id` to be an existing mk8s cluster of the same project (`parent_id`) and `RUNNING`
  (`FAILED_PRECONDITION` otherwise), and a different project is `INVALID_ARGUMENT`; the cluster is found through `peer.MK8sClusters`, so the `mk8s` module must be
  enabled. `metadata.id` and `resource_version` must not be set. The release is stored `CREATED`, is `INSTALLING`
  while charts install, and becomes `DEPLOYED` when the operation completes (`NEBIUS_MOCKER_OP_DELAY` makes the `CREATED` state observable).
- **Validation.** `spec.product_slug` must be in the catalog; `spec.namespace` and `spec.application_name` must be
  DNS-1123 labels (at most 63 lowercase alphanumeric characters or `-`); `spec.values` must be valid YAML (the parse
  error is not echoed, since values are sensitive); `spec.set` keys must not be empty. All are `INVALID_ARGUMENT`.
- **Product catalog**: `NEBIUS_MOCKER_APPLICATIONS_PRODUCTS`, comma-separated, default `nebius/soperator`,
  `nebius/nvidia-gpu-operator`, `nebius/nvidia-network-operator`, `nebius/ray-cluster`,
  `nebius/grafana-and-prometheus`, `nebius/nvidia-device-plugin`, `nebius/kuberay`, `nebius/jupyterhub`,
  `nebius/mlflow`. The slugs `nebius/ray-cluster`, `nebius/grafana-and-prometheus`, `nebius/nvidia-device-plugin` and
  `nebius/nvidia-gpu-operator` are the real ones (nebius-solutions-library); the others are *(mock slugs)*. A slug is lowercase letters, digits, `.`, `_`, `-` and `/`.
- **`values` and `set` are input-only.** They are stored for updates and never returned by Get, List or an operation
  (the proto marks them input-only), so Terraform keeps them from its own state.
- **Update** changes `metadata.name`, `labels`, `values` and `set`, bumps `resource_version`, and moves the state to
  `INSTALLING`, then `DEPLOYED`. `cluster_id`, `product_slug`, `namespace`, `application_name` and `parent_id` are
  immutable: sending the stored value again (as Terraform does) is accepted, a different one is `INVALID_ARGUMENT`.
  A `resource_version` that does not match is `FAILED_PRECONDITION`.
- **Install failure.** When Helm fails (a chart error, a Job that fails after 3 attempts, or no result within 10
  minutes per chart), the release is `FAILED`, `status.error_message` carries the failed chart, the Job condition and
  the last Helm log lines, and the operation fails with `FAILED_PRECONDITION`. Updating the release retries.
- **Delete** removes the release, then uninstalls its charts (last installed first) and waits for Helm to finish, in
  the same operation.
- **Cascade.** Deleting an mk8s cluster deletes its releases (the cluster's delete operation calls
  `peer.ClusterReleases`). Nothing is uninstalled: the charts go with the cluster, whose Kubernetes may already be gone.
- **`List`** takes `parent_id` and `cluster_id`, both required, and pages in creation order. A `filter` is
  `INVALID_ARGUMENT` ("filtering is not implemented in NebiusMocker yet") instead of being ignored.
- **No `GetByName`.** The provider's call set is Create, Get, Update and Delete; releases are effectively unnamed.
- **`VmAppTemplateService`** is registered and every RPC answers `UNIMPLEMENTED`. Its authorization rules let any
  authenticated principal through so that callers see `UNIMPLEMENTED`, not `PERMISSION_DENIED`, under `enforce`.

### Ray Cluster product

*(mock)* `nebius/ray-cluster` and `nebius/kuberay` install, into `spec.namespace` (created if missing), in order:

1. the `kuberay-operator` chart as Helm release `kuberay-operator` (the operator, its CRDs and cluster roles are
   cluster-wide, so one operator serves a cluster; a second release of the product in the same cluster fails with
   "already installed by release …");
2. the `ray-cluster` chart as Helm release `spec.application_name`, which creates a `RayCluster`
   `<application_name>-kuberay`, its head pod (`ray.io/node-type=head`) and its head Service `…-head-svc`
   (dashboard on `8265`).

`spec.values` and `spec.set` go to the `ray-cluster` chart only (e.g. `worker: {replicas: 0, minReplicas: 0}` or
`set = { "head.labels.team" = "x" }`). `spec.application_name` is at most 50 characters and not `kuberay-operator`.
Both charts are embedded in the binary (`services/applications/charts`), so no chart repository is needed at run time:

| Chart | Version | Source |
|---|---|---|
| `kuberay-operator` | 1.8.0 (operator image `quay.io/kuberay/operator:v1.8.0`, multi-arch incl. arm64) | https://github.com/ray-project/kuberay-helm, Apache-2.0 |
| `ray-cluster` | 1.8.0 (default image `rayproject/ray:2.52.0`, multi-arch incl. arm64) | https://github.com/ray-project/kuberay-helm, Apache-2.0 |

How it installs: the mk8s `k3s` backend creates `helm.cattle.io/v1` `HelmChart` objects in `kube-system`
(label `nebius-mocker/release=<release id>`, `spec.chartContent` the base64 chart, `spec.targetNamespace`,
`spec.valuesContent`, `spec.set`) for k3s's built-in helm-controller, which runs a `helm-install-<chart>` Job on one
of the cluster's nodes (so the cluster needs a Ready node; Terraform users add `depends_on` the node group). The
backend waits for that Job to succeed or fail. Images are pulled by the nodes from the internet: the operator is
small, but `rayproject/ray` is several GB, so the head pod can stay `ContainerCreating` for minutes (the Helm install
does not wait for pods; the release is `DEPLOYED` once the charts are applied). Helm does not remove CRDs: the
`ray.io` CRDs stay in the cluster after the release is deleted.

### Authorization

`applications.k8sReleases.{get,list,create,update,delete}`, checked on the release or, for Create and List, on the
project. `viewer` reads releases and cannot write them (`test/contract/applications_release_test.go`,
`test/cli/mk8s`).

### Not yet

- Charts for the other products: `nebius/soperator`, `nebius/nvidia-gpu-operator`, `nebius/nvidia-network-operator`,
  `nebius/grafana-and-prometheus`, `nebius/nvidia-device-plugin`, `nebius/jupyterhub` and `nebius/mlflow` are
  inventory only (`DEPLOYED`, nothing installed). What the real products install is undocumented.
- Uninstalling the charts of a release when its cluster is deleted (they go with the cluster).
- `List` `filter`.
- The VM app template catalog (`VmAppTemplateService`).

## Configuration

| Env | Default | Description |
|---|---|---|
| `NEBIUS_MOCKER_APPLICATIONS_PRODUCTS` | `nebius/soperator,nebius/nvidia-gpu-operator,nebius/nvidia-network-operator,nebius/ray-cluster,nebius/grafana-and-prometheus,nebius/nvidia-device-plugin,nebius/kuberay,nebius/jupyterhub,nebius/mlflow` | Marketplace product slugs a release may install |

## Terraform

`test/terraform/applications` runs the real provider: create, an empty plan, an in-place update of `values`, `set` and labels, another empty
plan, replacement on the immutable `namespace`, and destroy.

| Kind | Terraform type | Service | RPCs called | Tested |
|---|---|---|---|---|
| Resource | `nebius_applications_v1alpha1_k8s_release` | `nebius.applications.v1alpha1.K8sReleaseService` | Get, Create, Update, Delete + OperationService.Get | ✅ |
| Data source | `nebius_applications_v1alpha1_k8s_release` | `nebius.applications.v1alpha1.K8sReleaseService` | Get | ✅ |

## CLI

`test/cli/mk8s` runs `nebius applications v1alpha1 k8s-release create` (with `--cluster-id`, `--product-slug`,
`--namespace`, `--application-name`), `list` (as a `viewer`) and `delete` against a cluster created with `nebius mk8s`.

## API surface

<!-- generated from nebius/api; do not hand-edit tables -->

#### `nebius.applications.v1alpha1.K8sReleaseService`

Endpoint: `deployment-manager.mkt.api.nebius.cloud:443` · Proto: [`nebius/applications/v1alpha1/k8s_release_service.proto`](https://github.com/nebius/api/blob/main/nebius/applications/v1alpha1/k8s_release_service.proto) · **used by Terraform**

| RPC | Request | Response | TF |
|---|---|---|---|
| `Get` | `GetK8sReleaseRequest` | `K8sRelease` | ✅ |
| `List` | `ListK8sReleasesRequest` | `ListK8sReleasesResponse` |  |
| `Create` | `CreateK8sReleaseRequest` | `common.v1.Operation` | ✅ |
| `Update` | `UpdateK8sReleaseRequest` | `common.v1.Operation` | ✅ |
| `Delete` | `DeleteK8sReleaseRequest` | `common.v1.Operation` | ✅ |

#### `nebius.applications.v1alpha1.VmAppTemplateService`

Endpoint: `apps.msp.api.nebius.cloud:443` · Proto: [`nebius/applications/v1alpha1/vmapp_template_service.proto`](https://github.com/nebius/api/blob/main/nebius/applications/v1alpha1/vmapp_template_service.proto)

| RPC | Request | Response | TF |
|---|---|---|---|
| `Get` | `GetVmAppTemplateRequest` | `VmAppTemplate` |  |
| `List` | `ListVmAppTemplatesRequest` | `ListVmAppTemplatesResponse` |  |

## Tenant purge

Deleting a sandbox tenant removes every application release of its projects, in any state.
