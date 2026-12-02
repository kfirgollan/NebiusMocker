# NebiusMocker

A local emulator of the [Nebius AI Cloud](https://nebius.com) API, in the spirit of LocalStack. It serves the same
gRPC services as the real cloud, so the **official** Nebius Terraform provider, CLI and SDKs run against your laptop or
CI with no Nebius account.

> [!IMPORTANT]
> **This is not an official Nebius project.** It is not affiliated with, endorsed by or supported by Nebius. I develop
> it as a side project to support my other work. I hope it benefits the community and helps others, but don't assume
> it is production grade. Its coverage and behavior will keep changing, driven by how I use Nebius. Issues and
> contributions are welcome.

Use it to develop and test Nebius infrastructure code locally: Terraform modules, Go programs that use `gosdk`,
`nebius` CLI scripts and CI pipelines. Every Terraform object of the official provider (0.6.91) that calls the API,
**114 of its 116**, works against the mock and is tested end to end
([support matrix](docs/terraform.md)).

## What works

| Area | What you get | Doc |
|---|---|---|
| IAM | Tenants, projects, groups, memberships, access permits, service accounts, access keys, auth public keys, federations, federation certificates, federated credentials and invitations. Authorization is enforced (`NEBIUS_MOCKER_AUTHZ=enforce`), and service-account credentials go through token exchange | [iam.md](docs/services/iam.md#implementation-status) |
| VPC | Pools, networks, subnets, private and public allocations, route tables and routes, security groups and rules, with real IPAM. `vpc.v1alpha1` (incl. scopes) is a second view of the same resources | [vpc.md](docs/services/vpc.md#implementation-status) |
| Compute | Public image catalog and image imports from Object Storage, disks, snapshots, instances (incl. GPU platforms), GPU clusters, NVL instance groups and shared filesystems. Filesystems hold real data and mount with rclone. VMs don't boot | [compute.md](docs/services/compute.md#implementation-status) |
| Managed Kubernetes | Clusters and node groups (v1, v1alpha1), with each node a compute instance. With the `k3s` backend, each cluster is real Kubernetes in Docker, and `nebius mk8s cluster get-credentials` plus `kubectl` work with your IAM token | [mk8s.md](docs/services/mk8s.md#implementation-status) |
| Object Storage | Buckets and an S3 data plane on [RustFS](https://github.com/rustfs/rustfs) (`aws s3`, any S3 SDK), with CORS, policies, lifecycle rules, inventories and transfers that really copy data | [storage.md](docs/services/storage.md#implementation-status) |
| Container Registry | Registries and artifacts, plus `docker push`/`pull` through [Harbor](https://goharbor.io) | [registry.md](docs/services/registry.md#implementation-status) |
| MysteryBox, KMS | Secrets, versions and payloads; symmetric and asymmetric keys with real crypto, rotation and delayed deletion | [mysterybox.md](docs/services/mysterybox.md#implementation-status), [kms.md](docs/services/kms.md#implementation-status) |
| DNS | Zones and records that resolve with `dig` against the mock's DNS responder | [dns.md](docs/services/dns.md#implementation-status) |
| Managed PostgreSQL, MLflow | Clusters, backups and restores. With the `docker` backend, real PostgreSQL (replicas, PgBouncer) and a real MLflow tracking server | [msp-postgresql.md](docs/services/msp-postgresql.md#implementation-status), [msp-mlflow.md](docs/services/msp-mlflow.md#implementation-status) |
| Quotas, Billing, Capacity | Quota allowances enforced across services (`RESOURCE_EXHAUSTED`), pricing policies and spot prices, capacity block groups, allowances and advice | [quotas.md](docs/services/quotas.md#implementation-status), [billing.md](docs/services/billing.md#implementation-status), [capacity.md](docs/services/capacity.md#implementation-status) |
| AI endpoints, Applications, Tunnels | Inventories: an endpoint URL answers `200 "endpoint was called"`, a K8s release installs nothing, and a tunnel stays `DISCONNECTED` | [ai.md](docs/services/ai.md#implementation-status), [applications.md](docs/services/applications.md#implementation-status), [tunnel.md](docs/services/tunnel.md#implementation-status) |
| Audit logs | Every mutating call and every denial is recorded, searchable and exportable to Object Storage | [audit.md](docs/services/audit.md#implementation-status) |

The full list of services and RPCs is in the [services catalog](docs/services/README.md).

## Common questions

**How do I test Nebius Terraform code without a Nebius account?** Run `make run` and point the official `nebius/nebius`
provider at `127.0.0.1:4566` with `resolvers`, `address_options` and a dev token (see the [quick start](#quick-start)).
`terraform apply`, `plan` and `destroy` work as against the real cloud, in a few seconds and for free, so it also suits CI.

**Do I need a patched provider, SDK or CLI?** No. The mock speaks the same gRPC API as Nebius, so the unmodified
Terraform provider, [`gosdk`](https://github.com/nebius/gosdk) and `nebius` CLI work with only their usual endpoint
settings.

**What doesn't it do?** It runs no VMs or GPUs, and the tunnel data plane, SAML sign-in and real prices aren't
modeled. State lives in memory, so a restart clears it. Each service doc lists what isn't supported yet.

**Is it an official Nebius project?** No. See the notice above.

More answers, including Go SDK and CLI setup and how this compares with LocalStack, are in the [FAQ](docs/faq.md).

## Quick start

```bash
make run    # all-in-one server on :4566 (or: go run ./cmd/nebius-mocker)
```

Point the official provider at it. Nothing else changes in your Terraform:

```hcl
terraform {
  required_providers {
    nebius = { source = "nebius/nebius", version = "= 0.6.91" }
  }
}

provider "nebius" {
  resolvers       = { "*" = "127.0.0.1:4566" }      # every Nebius service → the mocker
  address_options = { "*" = { insecure = true } }   # plaintext gRPC
  token           = "nmock-dev-admin"               # built-in dev token
}

resource "nebius_iam_v1_group" "engineers" {
  parent_id = "tenant-e00mock0000000000default"     # seeded default tenant
  name      = "engineers"
}

data "nebius_compute_v1_image" "ubuntu" {           # seeded public image catalog
  parent_id = "project-e00public-images"
  name      = "ubuntu24.04-driverless-20251015"
}
```

Compute images work with the `nebius` CLI too (profile endpoint `localhost:4566`, `--insecure`), with payloads in
RustFS when `NEBIUS_MOCKER_OBJSTORE=rustfs`
([details](docs/services/compute.md#implementation-status)):

```bash
nebius compute image list-public --region eu-north1
nebius compute image get-latest-by-family --image-family ubuntu24.04-driverless
nebius compute image create --parent-id project-e00mock000000000default --name my-image \
  --source-storage-bucket-name my-bucket --source-storage-object-name disk.qcow2
```

VMs, including GPU VMs, are inventory only: instances go through their lifecycle, get VPC addresses and attach
managed or existing disks, but nothing boots ([details](docs/services/compute.md#instances-implemented)):

```hcl
data "nebius_vpc_v1_subnet" "default" {
  parent_id = "project-e00mock000000000default"
  name      = "default-subnet"
}

resource "nebius_compute_v1_instance" "gpu" {
  parent_id = "project-e00mock000000000default"
  name      = "trainer"
  resources = { platform = "gpu-h100-sxm", preset = "8gpu-128vcpu-1600gb" }
  boot_disk = {
    attach_mode = "READ_WRITE"
    managed_disk = {
      name = "trainer-boot"
      spec = {
        type                = "NETWORK_SSD"
        size_gibibytes      = 200
        source_image_family = { image_family = "ubuntu24.04-cuda12" }
      }
    }
  }
  network_interfaces = [{
    name              = "eth0"
    subnet_id         = data.nebius_vpc_v1_subnet.default.id
    ip_address        = {}
    public_ip_address = {}
  }]
}
```

### Terraform notes

- **Coverage:** 114 of the provider's 116 objects (resources, data sources and ephemeral resources) work and are tested
  end to end. [docs/terraform.md](docs/terraform.md) lists every object with its status, compared with the official
  provider docs. The other two (`nebius_hash`, `nebius_parent_id`) are provider-local and call no API.
- **Fidelity:** each supported resource goes through create, an empty `terraform plan`, an in-place update, another
  empty plan, replacement on immutable attributes, and destroy, all with the official provider. If a plan after
  apply shows a diff, that is a bug in the mock.
- **The provider's own tests:** its upstream end-to-end tests (`TF_ACC=1`, the ones Nebius's CI runs against a real
  account) pass unmodified against the mock, configured only through a nebius CLI profile: `make e2e-provider-acc`
  ([details](docs/terraform.md#summary)).
- **Seeded parents:** tenant `tenant-e00mock0000000000default`, project `project-e00mock000000000default` (`eu-north1`)
  with a default network and `default-subnet`, and public images in `project-e00public-images`.
- **Authorization:** `NEBIUS_MOCKER_AUTHZ=enforce` makes permits real, so `nmock-dev-viewer` gets `PERMISSION_DENIED` on
  writes. The provider's `service_account` credentials work through the mock's token exchange.
- **State:** the mock keeps everything in memory. After a restart, re-apply or delete your Terraform state.
- **No hardware:** VMs, GPU clusters, NVL instance groups and disks are management-plane records only. Shared filesystems hold real data
  in RustFS and can be mounted with rclone.

### Object Storage (S3)

Buckets work out of the box. For object reads and writes, run [RustFS](https://github.com/rustfs/rustfs) and point the
mocker at it; the mocker's S3 front (`:4580`) checks Nebius access keys and permits and relays to RustFS:

```bash
docker run -d --name rustfs -p 127.0.0.1:9000:9000 rustfs/rustfs:1.0.6
NEBIUS_MOCKER_OBJSTORE=rustfs make run
```

Create a service account with a permit (or in the `editors` group) and a `nebius_iam_v2_access_key`, then use any S3
client with that key, region `eu-north1` and endpoint `http://127.0.0.1:4580` (path style), as the Nebius quick start
does: `aws configure set endpoint_url http://127.0.0.1:4580`, `aws s3 mb s3://my-bucket`, `aws s3 cp`, `aws s3 ls`.
Buckets can also be created with `nebius storage bucket create` or `nebius_storage_v1_bucket`. CORS, bucket policies
(incl. anonymous reads), lifecycle rules, size limits and storage classes take effect; see the storage doc for what is
rejected. Terraform objects use the official `hashicorp/aws`
provider; see [docs/services/storage.md](docs/services/storage.md#terraform).

Bucket inventories (`nebius storage inventory create`, `nebius_storage_v1_inventory`) write AWS-compatible CSV or
Parquet reports with a manifest into the destination bucket, the first one within a minute, then daily or weekly.
Data transfers (`nebius storage transfer create --file transfer.json`, `nebius_storage_v1_transfer`) really copy
objects into or out of mocker buckets from another bucket, any S3-compatible endpoint (MinIO, a second RustFS, AWS) or
Azure Blob Storage (e.g. Azurite), iteration by iteration. See
[storage.md](docs/services/storage.md#inventories).

Common settings (all `NEBIUS_MOCKER_*` env vars, see [configuration](docs/architecture/11-configuration.md)):

| Env | Default | Meaning |
|---|---|---|
| `NEBIUS_MOCKER_LISTEN` | `:4566` | gRPC edge address |
| `NEBIUS_MOCKER_AUTHN` | `optional` | `required` rejects requests without a valid token |
| `NEBIUS_MOCKER_AUTHZ` | `audit` | `enforce` blocks requests the caller's roles do not allow; `audit` only logs them; `off` skips checks |
| `NEBIUS_MOCKER_DEV_TOKENS` | `nmock-dev-admin`, `nmock-dev-editor`, `nmock-dev-viewer` | `token=principal,…` static tokens |
| `NEBIUS_MOCKER_OP_DELAY` | `0` | Keep operations running this long (exercise client polling) |
| `NEBIUS_MOCKER_IDS` | `random` | `sequential` for predictable IDs |
| `NEBIUS_MOCKER_REGIONS` | `eu-north1=e00,eu-west1=e01,us-central1=u00,me-west1=m00` | Regions (and NID routing codes) with a public image catalog |
| `NEBIUS_MOCKER_IAM_PROJECTS` | — (only `default`) | `name[:region],…` extra projects seeded in the default tenant, with stable IDs ([details](docs/services/iam.md#configuration)) |
| `NEBIUS_MOCKER_COMPUTE_IMAGES_FILE` | built-in | Replace the public image catalog ([format](docs/services/compute.md#catalogs-seed)) |
| `NEBIUS_MOCKER_COMPUTE_FABRICS_FILE` | built-in | Replace the InfiniBand fabric catalog of GPU clusters ([format](docs/services/compute.md#gpu-clusters-implemented)) |
| `NEBIUS_MOCKER_REGISTRY_BACKEND` | `memory` | `harbor` stores images in Harbor and serves docker on `NEBIUS_MOCKER_REGISTRY_LISTEN` (`:4590`) |
| `NEBIUS_MOCKER_OBJSTORE` | `memory` | `rustfs` stores objects in RustFS (`NEBIUS_MOCKER_OBJSTORE_ENDPOINT`, default `http://127.0.0.1:9000`) |
| `NEBIUS_MOCKER_STORAGE_S3_LISTEN` | `:4580` | Object Storage S3 front (`off` disables it) |
| `NEBIUS_MOCKER_DNS_LISTEN` | `:4653` | DNS responder for the mock's zones, UDP and TCP (`off` disables it) |
| `NEBIUS_MOCKER_QUOTAS_LIMITS` | catalog defaults | Default quota limits, e.g. `compute.instance.count=2,compute.disk.size.network-ssd=4Ti` |
| `NEBIUS_MOCKER_MK8S_BACKEND` | `mock` | Kubernetes data plane of mk8s clusters (`mock` runs no Kubernetes API); `NEBIUS_MOCKER_MK8S_VERSIONS` sets the version catalog (`1.34,1.35,1.36`) |
| `NEBIUS_MOCKER_MSP_POSTGRESQL_BACKEND` / `NEBIUS_MOCKER_MSP_MLFLOW_BACKEND` | `mock` | `docker` runs real PostgreSQL / MLflow clusters in Docker |
| `NEBIUS_MOCKER_APPLICATIONS_PRODUCTS` | six `nebius/*` slugs | Marketplace product slugs an Applications K8s release may install |
| `NEBIUS_MOCKER_AI_LISTEN` | `127.0.0.1:4600` | HTTPS stub that AI endpoint URLs point at (`NEBIUS_MOCKER_AI_PUBLIC_URL` overrides the advertised base URL; TCP ports use `NEBIUS_MOCKER_AI_TCP_LISTEN`, `:4601`) |
| `NEBIUS_MOCKER_AI_TLS_DIR` | `<user config dir>/nebius-mocker/ca` | Local CA of the AI data plane; trust `<dir>/ca.pem` (`curl --cacert`) |

### Container Registry with docker

```bash
deploy/harbor/harbor.sh up /tmp/harbor && . /tmp/harbor/env      # throwaway Harbor (Docker)
make docker-image                                                 # nebius-mocker:dev
docker run -d --name nebius-mocker --network "$HARBOR_NETWORK" -p 127.0.0.1:4566:4566 -p 127.0.0.1:4590:4590 \
  -e NEBIUS_MOCKER_REGISTRY_BACKEND=harbor -e NEBIUS_MOCKER_REGISTRY_HARBOR_URL="$HARBOR_INTERNAL_URL" nebius-mocker:dev

# the documented Nebius login, with a profile whose endpoint is localhost:4566 and a dev token file
nebius iam get-access-token --insecure | docker login 127.0.0.1:4590 --username iam --password-stdin
docker push 127.0.0.1:4590/<registry ID without "registry-">/app:v1
```

Run the mocker as a container for docker: Docker Desktop's daemon can reach published container ports but not a host
process. The credential-helper flow (`nebius registry configure-helper`) and the details are in
[docs/services/registry.md](docs/services/registry.md#running-it-the-documented-setup).

### A real Kubernetes cluster (mk8s on k3s)

With `NEBIUS_MOCKER_MK8S_BACKEND=k3s`, each mk8s cluster is a real k3s cluster in Docker and each node of a node group
is a k3s agent container (as many as the Docker host fits). `nebius mk8s cluster get-credentials` writes the usual
kubeconfig, and kubectl authenticates with your Nebius IAM token: viewers get `view`, editors `edit`, admins
`cluster-admin`. The kubeconfig's exec plugin runs the CLI without `--insecure`, so serve TLS from a CA you trust and
resolve the API names to the mocker:

```bash
mkcert -install && mkcert api.nebius.cloud '*.api.nebius.cloud' '*.iam.api.nebius.cloud' localhost
echo '127.0.0.1 api.nebius.cloud cpl.iam.api.nebius.cloud tokens.iam.api.nebius.cloud mk8s.api.nebius.cloud compute.api.nebius.cloud vpc.api.nebius.cloud' | sudo tee -a /etc/hosts
NEBIUS_MOCKER_MK8S_BACKEND=k3s NEBIUS_MOCKER_TLS_CERT_FILE=api.nebius.cloud+3.pem \
  NEBIUS_MOCKER_TLS_KEY_FILE=api.nebius.cloud+3-key.pem make run

nebius profile create mocker --endpoint api.nebius.cloud:4566 --token-file token --parent-id project-e00mock000000000default
# create the network, cluster and node group (Terraform: address_options = { "*" = { no_tls_verify = true } })
nebius mk8s cluster get-credentials --id <cluster ID> --external
kubectl get nodes
```

Details, the IAM → Kubernetes group mapping, capacity limits and Linux notes are in
[docs/services/mk8s.md](docs/services/mk8s.md#k3s-backend-real-kubernetes).

### Real PostgreSQL and MLflow clusters (MSP on Docker)

With `NEBIUS_MOCKER_MSP_POSTGRESQL_BACKEND=docker`, each Managed PostgreSQL cluster is real PostgreSQL (a primary,
streaming replicas, PgBouncer) from the official `postgres` image; with `NEBIUS_MOCKER_MSP_MLFLOW_BACKEND=docker`, each
Managed MLflow cluster is a real MLflow tracking server whose artifacts land in the cluster's Object Storage bucket.
Both serve TLS from the mocker's local CA (`<user config dir>/nebius-mocker/ca/ca.pem`), and their endpoints are
`127.0.0.1:<port>`:

```bash
NEBIUS_MOCKER_MSP_POSTGRESQL_BACKEND=docker NEBIUS_MOCKER_MSP_MLFLOW_BACKEND=docker make run
# create a cluster with Terraform or `nebius msp postgresql v1alpha1 cluster create …`, then:
psql "host=127.0.0.1 port=<port of status.connection_endpoints.private_read_write> sslmode=verify-full sslrootcert=<ca.pem> dbname=<db> user=<user>"
```

Details in [docs/services/msp-postgresql.md](docs/services/msp-postgresql.md#docker-backend-real-postgresql) and
[docs/services/msp-mlflow.md](docs/services/msp-mlflow.md#docker-backend-a-real-tracking-server).

### Many agents, one mocker (sandboxes)

Several test agents can share one mocker, each in a tenant of its own. Start it with `NEBIUS_MOCKER_AUTHZ=enforce`
and give each agent a sandbox, either with the admin API or just by using a sandbox token (the first call creates it):

```bash
curl -s -X POST localhost:4566/_mocker/sandboxes -d '{"name": "agent-7"}'   # → tenant_id, project_ids, token
# token "nmock-sandbox:agent-7" in Terraform / the Go SDK / the nebius CLI; IDs are derived from the name
curl -s -X DELETE localhost:4566/_mocker/sandboxes/agent-7                 # purges everything, backends included
```

Sandboxes cannot see each other's resources, and the same names never collide. Details, the isolation guarantees and
what is shared: [docs/sandboxes.md](docs/sandboxes.md).

## Development

```bash
make hooks   # once: install the pre-commit gate
make check   # lint (layering rules included) + unit/contract/architecture tests with -race
make e2e     # real terraform + official nebius provider against the mock
make e2e-msp     # Managed PostgreSQL and MLflow on real containers: Terraform, psql, the mlflow client, the nebius CLI (Docker)
make e2e-images  # compute images on RustFS with the Go SDK and the nebius CLI (Docker)
make e2e-filesystems  # shared filesystems on RustFS mounted with rclone (FUSE in Docker) via a filesystem bucket
make e2e-registry  # Harbor + nebius CLI + docker push/pull (needs Docker; Harbor is started and removed)
make e2e-storage  # Object Storage with RustFS in Docker: Terraform (nebius + aws providers), gosdk + AWS SDK, nebius + aws CLIs
make e2e-provider-acc  # the official provider's own TF_ACC end-to-end tests, unmodified, against the mock (Docker)
```

Read [docs/architecture](docs/architecture/README.md) first. The Go rules for this repo live in `.claude/skills/`
(`go-architecture`, `go-style`, `go-errors`, `go-concurrency`, `go-patterns`, `go-testing`, `go-lint`) and are enforced
by `.golangci.yml` and `test/arch`.

## License

Apache-2.0. See [LICENSE](LICENSE).
