# Sandboxes: one mocker, many isolated agents

Running many test agents against Nebius APIs usually means one mocker container per agent. Sandboxes let them share
**one** mocker instead: each agent gets a tenant of its own, with its own projects, groups, users and tokens. What one
agent creates, lists, renames or deletes never shows up for another, and deleting a sandbox removes everything in it,
including backend data (Harbor repositories, RustFS objects, k3s clusters, MSP containers).

The Nebius model is already multi-tenant (tenant → project → resources, permissions inherited down that tree).
Tenants cannot be created through the public API, so the mocker adds a small admin API for them.

## 1. Start the mocker with authorization enforced

Tenants are isolated by authorization, so sandboxes require `NEBIUS_MOCKER_AUTHZ=enforce`. Under `audit` (the default)
or `off`, creating a sandbox fails with `412 Precondition Failed` (HTTP) or `FAILED_PRECONDITION` (gRPC), and the
error names the setting.

```bash
NEBIUS_MOCKER_AUTHZ=enforce make run          # or: docker run -e NEBIUS_MOCKER_AUTHZ=enforce -p 4566:4566 …
```

Use `NEBIUS_MOCKER_IDS=random` (the default): sequential IDs interleave across sandboxes and are guessable.

## 2. Get a sandbox

Either create it explicitly through the admin API, or just use its token (auto-provisioning).

### The admin API

Plain HTTP/JSON on the edge port (`:4566`, the same listener and TLS setting as gRPC), under `/_mocker/sandboxes`.
The admin API is not authenticated: it is a local development tool, like the dev tokens.

```bash
curl -s -X POST localhost:4566/_mocker/sandboxes \
  -d '{"name": "agent-7", "projects": [{"name": "default", "region": "eu-north1"}]}'
```

```json
{
  "name": "agent-7",
  "tenant_id": "tenant-e00…",
  "projects": [{"id": "project-e00…", "name": "default", "region": "eu-north1"}],
  "project_ids": ["project-e00…"],
  "token": "nmock-sandbox:agent-7",
  "tokens": {"admin": "nmock-sandbox:agent-7", "editor": "nmock-sandbox:agent-7:editor", "viewer": "nmock-sandbox:agent-7:viewer"},
  "principals": {"admin": "tenantuseraccount-e00…", "editor": "…", "viewer": "…"}
}
```

| Request | Result |
|---|---|
| `POST /_mocker/sandboxes` `{"name", "projects"}` | `201` created, `200` already existed (missing projects are added, nothing is removed). `projects` is optional: the default is one project named `default` in the first region of `NEBIUS_MOCKER_REGIONS`. `region` defaults to that region too. Unknown fields are rejected |
| `GET /_mocker/sandboxes` | `{"sandboxes": [...]}`, every sandbox of this process |
| `GET /_mocker/sandboxes/{name or tenant_id}` | One sandbox, or `404` |
| `DELETE /_mocker/sandboxes/{name or tenant_id}` | `200 {"name", "tenant_id", "leftovers": []}` once everything is gone (synchronous). `404` unknown, `400` for the seeded default tenant, `409` while operations of the sandbox are still running (retry when they finish) |

Names are 1-50 lowercase letters, digits and `-`, starting with a letter; `default` is reserved for the seeded tenant.
Errors are `{"error": "…"}`.

**IDs are deterministic.** The tenant ID derives from the name, project IDs from the tenant and the project name (the
same rule as `NEBIUS_MOCKER_IAM_PROJECTS`), and user IDs from the tenant and the role. Creating `agent-7` again,
after a crash or after a delete, gives the same IDs, so an agent never has to store them.

Each sandbox gets what the seeded default tenant has: the `admins`, `editors` and `viewers` groups with their tenant
permits, one user account per role in the matching group, and in each project the default VPC setup
(`default-network-pool`, `default-public-pool`, `default-network`, `default-subnet`).

### Sandbox tokens and auto-provisioning

| Token | Authenticates as |
|---|---|
| `nmock-sandbox:<name>` | the sandbox's admin (member of `admins`) |
| `nmock-sandbox:<name>:editor` | its editor |
| `nmock-sandbox:<name>:viewer` | its viewer |

The **first gRPC request** carrying a sandbox token creates the sandbox with defaults if it does not exist yet, so an
agent can skip the admin API entirely. Turn this off with `NEBIUS_MOCKER_SANDBOX_AUTO_PROVISION=false`: sandbox tokens
then work only for sandboxes created with `POST`, and an unknown one is `UNAUTHENTICATED`. Data-plane fronts (the
registry's `docker login`, …) accept the token of an existing sandbox but never create one.

Like `nmock-dev-admin`, sandbox tokens are documented local-development tokens, not secrets: they keep cooperating
agents apart, they do not defend against a hostile one. They never expire, and they keep working across a restart:
the mocker keeps state in memory, so after a restart the first request recreates the sandbox (same IDs, empty).

## 3. Use it like a real tenant

Point the official tools at the mocker as usual and use the sandbox token and IDs. Agents discover their tenant and
project the way real users do (`nebius iam tenant list`, `nebius iam project list`, `ProfileService.Get`).

**Terraform** (the official provider, only its own settings):

```hcl
provider "nebius" {
  resolvers       = { "*" = "127.0.0.1:4566" }
  address_options = { "*" = { insecure = true } }
  token           = "nmock-sandbox:agent-7"
}

resource "nebius_vpc_v1_network" "net" {
  parent_id = "project-e00…"   # project_ids[0] from the POST response
  name      = "net"
}
```

**Go SDK:**

```go
sdk, err := gosdk.New(ctx,
	gosdk.WithResolvers(conn.NewBasicResolver("*", "127.0.0.1:4566")),
	gosdk.WithDialOptions(grpc.WithTransportCredentials(insecure.NewCredentials())),
	gosdk.WithCredentials(gosdk.IAMToken("nmock-sandbox:agent-7")),
)
```

**nebius CLI:**

```bash
echo -n 'nmock-sandbox:agent-7' > token
nebius profile create agent-7 --endpoint localhost:4566 --token-file token --parent-id project-e00… --insecure
nebius iam project list --parent-id tenant-e00… --insecure
```

Go tests in this repository use `testkit`: `inst.CreateSandbox(t, "agent-7")` and `inst.DeleteSandbox(t, "agent-7")`
call the same HTTP API.

## 4. Delete it

```bash
curl -s -X DELETE localhost:4566/_mocker/sandboxes/agent-7
```

The delete runs every service's tenant purge (through its domain, so backends are cleaned too) in reverse module
order, then IAM's (users, groups, service accounts and their keys, projects, the tenant; tokens issued to its service
accounts are revoked), then forgets the sandbox's operations and audit events. Finally it sweeps the store for anything
still under the tenant: each such record is a bug in a service's purge, is logged as a warning and is listed in
`leftovers`. The repository's tests assert that `leftovers` is always empty.

Don't delete a sandbox while its agent is still driving it: the delete refuses with `409` while operations of the
sandbox are running, but a request arriving after the purge would act on an empty tenant (or, with auto-provisioning,
recreate it).

## Isolation

Sandboxes share one mocker process and are isolated by tenant (`NEBIUS_MOCKER_AUTHZ=enforce`, which sandboxes require). `make e2e-isolation` (`test/isolation`) proves it for every service with the Go SDK; the S3 and registry fronts are covered in `make e2e-storage` and `make e2e-registry`.

- **API.** With one sandbox's token, another sandbox's resources answer `NOT_FOUND` on `Get`, `GetByName` and `OperationService.Get`, and `PERMISSION_DENIED` on `List`, `Update`, `Delete` and custom verbs. Tenant and project listings show only the caller's own tenant.
- **References by ID.** A spec field naming another tenant's resource (a network, subnet, pool, disk, image, snapshot, secret, service account, bucket, backup, …) fails exactly as if the ID did not exist, and the error never names the other tenant's project.
- **Data planes.** S3 front: another tenant's access key gets `AccessDenied` and `ListBuckets` lists only the key's own buckets. Registry front: `docker pull`/`push` with another tenant's token is denied. Managed Kubernetes: a token of another tenant gets no Kubernetes groups. AI endpoints are reached with the endpoint's own auth token, as on Nebius (an endpoint without one is public).
- **DNS responder.** Zones are private to their network. Without a view the responder answers from every network's zones (the oldest wins a domain tie), so sandboxes must select their network with EDNS0 option 65001 carrying the network ID (see [dns.md](services/dns.md#dns-responder)).
- **Audit.** A sandbox's events, including failed calls on unknown IDs, appear only in its own tenant's `AuditEventService` listing.
- **Shared namespaces.** Bucket names are global, as in S3: pick unique names per sandbox. The public image catalog, spot prices and the billing calculator are shared and read-only. Use `NEBIUS_MOCKER_IDS=random` (the default); `sequential` IDs interleave across sandboxes and are guessable.
- **Not yet.** Capacity block groups come from the configured catalog of the default tenant, so sandboxes have none. Quota allowances follow the defaults per sandbox.

The seeded default tenant and its dev tokens (`nmock-dev-admin`, …) are unchanged: `nmock-dev-admin` is admin of the
default tenant only and has no role in any sandbox.

## Tests

| Suite | What it proves |
|---|---|
| `test/sandbox` (`make check`) | Admin API (idempotent create, errors, enforce guard), tokens and auto-provisioning, two sandboxes isolated through the Go SDK, delete with zero leftovers across every service, recreate after delete |
| `test/sandbox` CLI test (`make e2e`) | The nebius CLI workflow above |
| `test/terraform/sandbox` (`make e2e`, or `make e2e-sandbox` for just these) | One mocker, two sandboxes, two Terraform runs with the official provider applying **concurrently**, an empty plan after each, then sandbox deletes with zero leftovers |
| `test/isolation` (`make e2e-isolation`) | Cross-tenant isolation of every service |

## Not yet

- Persistence: like all mocker state, sandboxes live in memory (`NEBIUS_MOCKER_PERSISTENCE` is not implemented).
- A separate admin listener (`NEBIUS_MOCKER_ADMIN_LISTEN`): the admin API is served on the edge port.
- Sandbox expiry (TTL): sandboxes live until deleted or the process stops.
