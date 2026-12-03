# Logging — Observability Logs read API (Loki-compatible)

> Module: `services/logging` · Image: `nebius-mocker-logging` · `NEBIUS_MOCKER_SERVICES=logging`
> M1 tier: **T1** read API over an in-memory store · gRPC export/agent endpoints **T0** (not served) · Endpoints: `read.logging.api.nebius.cloud` (Loki HTTP), `cpl.teplo` (log export), `observability-agent-manager` (agent versions)

## Overview

Nebius Observability Logs keeps platform logs in **buckets** (`sp_serial`, `sp_mk8s_control_plane`,
`sp_mk8s_audit_logs`, `sp_mlflow`, `sp_postgres`, `sp_k8srelease`, `default`) and serves them through a
**Loki-compatible HTTP read API**. Users read them with `logcli`
([docs](https://docs.nebius.com/observability/logs/logcli)) or a Grafana Loki data source, with the IAM access token as
the bearer token. There is no query RPC in the gRPC logging proto. Query language:
[docs](https://docs.nebius.com/observability/logs/query-language).

The mock serves that read API on the **edge port** under `/projects/<project_id>/loki/api/v1/`, over a bounded
in-memory store. Other areas write into it through the `peer.Logs` capability (`peer.LogsKey`), for example the
Managed Kubernetes audit logs in bucket `sp_mk8s_audit_logs`. The Terraform provider does not use this area.

Point `logcli` at the mock exactly as at Nebius, with the mock's edge address instead of
`https://read.logging.api.nebius.cloud`:

```bash
export LOKI_ADDR=http://127.0.0.1:4566/projects/project-e00mock000000000default
logcli query '{__bucket__="sp_postgres"} |= "ERROR"' --since 15m --bearer-token="$(nebius iam get-access-token)"
```

## Implementation status

| Piece | Status |
|---|---|
| `GET`/`POST /projects/{project_id}/loki/api/v1/query_range` (`query`, `start`, `end`, `limit`, `direction`) | ✅ T1 |
| `.../query` (instant), `.../labels`, `.../label/{name}/values`, `.../series` (`match[]` or `match`) | ✅ T1 |
| Stream selector `{__bucket__="x", label op "v"}` with `=` `!=` `=~` `!~`; line filters `\|=` `!=` `\|~` `!~` chained | ✅ |
| Bearer authentication with IAM tokens; `logging.logs.list` on the project under `NEBIUS_MOCKER_AUTHZ=enforce` | ✅ |
| `peer.Logs` sink other areas append to, bounded by `NEBIUS_MOCKER_LOGGING_MAX_ENTRIES` | ✅ |
| Entries deleted with their sandbox (`mocker.TenantPurger`) | ✅ |
| Official `logcli` e2e: `make e2e-logging` (`test/logging`, helper `test/internal/logcli`) | ✅ query, labels, series, auth, rejections |
| HTTP contract tests over the real edge (`test/contract/logging_read_test.go`) | ✅ |
| Entries written by other areas through `peer.Logs`: mk8s audit logs (bucket `sp_mk8s_audit_logs`) | ✅ e2e: `TestK3sControlPlane` (`make e2e-mk8s`), [mk8s](mk8s.md#audit-logs) |
| `nebius.logging.v1.LogExportService`, `nebius.logging.v1.StreamService` (stream resources), `nebius.logging.agentmanager.v1.VersionService` | Not yet: not registered, so calls answer `UNIMPLEMENTED` |
| Live tailing (`/loki/api/v1/tail`) | Not yet |
| Metric queries (`rate`, `count_over_time`, `sum by`, …) and `nebius logging metrics` | Not yet: `400` naming the unsupported expression |
| LogQL parsers and formatters (`\| json`, `\| logfmt`, `\| pattern`, `line_format`, label filters) | Not yet: `400` naming the stage |
| Ingestion (push API, agents, collectors) | Not yet |
| Other Loki endpoints (`index/stats`, `format_query`, `patterns`, …) | Not yet: `501` naming the path |

Verified against: docs.nebius.com/observability/logs (logcli, query-language, Grafana), nebius/api@4522189, grafana/loki logcli v3.7.11 (the endpoints it calls: `query_range`, `query`, `labels`, `label/<name>/values`, `series`).

### Behavior notes

Where the Nebius docs do not say what happens, the mock's choice is marked *(mock)*.

- **`__bucket__` is required.** A query without a `__bucket__` matcher selects nothing: `200` with an empty result, as
  documented. Any operator works on it (`__bucket__=~"sp_.*"`). As in Loki, a selector whose matchers all accept the
  empty string (`{__bucket__=~".*"}`, `{__bucket__!="x"}`) is a `400`.
- **Other labels** *(mock)*: the docs only name `__bucket__` as a selector label; the mock also matches the labels
  writers attach to a stream (for example `cluster`), because the docs' examples filter on labels such as `container`.
  A missing label matches `=""` and `!=` like any empty label. Streams returned by a query carry `__bucket__` plus their
  labels.
- **Matching.** Label matchers use RE2 regular expressions, **fully anchored** as in Loki. Line filter regular
  expressions are unanchored and `.` matches newlines. Line filters are case-sensitive; use `(?i)`.
- **Time range.** `start` and `end` are Unix epoch nanoseconds (integer), fractional seconds, or RFC 3339. The range is
  `[start, end)`. Defaults: `end` = now (the mocker's clock), `start` = `end` - 1h. `end <= start` is a `400`.
  `limit` defaults to 100, at most 5000 (`400` above). `direction` is `backward` (default, newest first) or `forward`,
  in either case.
- **Instant query** (`query`): returns the entries at exactly `time` (default now), like Loki's log instant query
  *(mock: no lookback window)*.
- **Responses** are Loki's JSON: `{"status":"success","data":{"resultType":"streams","result":[{"stream":{…},"values":[["<ns>","<line>"]]}],"stats":{}}}`.
  `stats` is empty. Entries are grouped into one stream per label set, in order of first appearance; `logcli` merges
  them by timestamp.
- **Errors** are plain text like Loki's: `400` with `parse error at line 1, col N: …` for malformed or unsupported
  queries (the unsupported part is named, nothing is silently ignored), `401` without a valid bearer token, `403`
  without permission, `404` for an unknown project.
- **Authorization.** Reading needs `logging.logs.list` on the project, which the seeded `viewer`, `editor` and `admin`
  roles grant through `*.*.list`. It is enforced only under `NEBIUS_MOCKER_AUTHZ=enforce` (denials are logged under
  `audit`), like the registry front. Without the `iam` module no project can be verified and any project ID is accepted.
- **Storage.** In memory only, across all projects, `NEBIUS_MOCKER_LOGGING_MAX_ENTRIES` entries (default 100000); the
  oldest are dropped first. Logs do not survive a restart *(mock)*.
- **The sink** (`peer.Logs.Append`) takes `project`, `bucket` (`[a-z][a-z0-9_]*`), labels (valid Prometheus label names,
  not `__bucket__`), time (the mocker's now if zero) and the line. A batch with an invalid entry is rejected whole.

## Terraform

_No Terraform provider objects use this area._

## Configuration

| Env | Default | Description |
|---|---|---|
| `NEBIUS_MOCKER_LOGGING_MAX_ENTRIES` | `100000` | Bound of the in-memory log store across all projects (oldest dropped first) |

## API surface

<!-- generated from nebius/api; do not hand-edit tables -->

The gRPC services below are **not served** (see "Not yet"). The read API above is HTTP and has no proto.

#### `nebius.logging.agentmanager.v1.VersionService`

Endpoint: `observability-agent-manager.api.nebius.cloud:443` · Proto: [`nebius/logging/v1/agentmanager/version_service.proto`](https://github.com/nebius/api/blob/main/nebius/logging/v1/agentmanager/version_service.proto)

| RPC | Request | Response | TF |
|---|---|---|---|
| `GetVersion` | `GetVersionRequest` | `GetVersionResponse` |  |

#### `nebius.logging.v1.LogExportService`

Endpoint: `cpl.teplo.api.nebius.cloud:443` · Proto: [`nebius/logging/v1/log_export_service.proto`](https://github.com/nebius/api/blob/main/nebius/logging/v1/log_export_service.proto)

| RPC | Request | Response | TF |
|---|---|---|---|
| `ExportLogs` | `ExportLogsRequest` | `common.v1.Operation` |  |
| `GetExportInfo` | `GetExportInfoRequest` | `ExportStatus` |  |
| `ListExports` | `ListExportsRequest` | `ListExportsResponse` |  |
| `CancelExportLogs` | `CancelExportLogsRequest` | `google.protobuf.Empty` |  |
