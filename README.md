# eshu-collector-pagerduty

In Eshu's context graph, this read-only collector supplies the incident-response layer of the software supply chain by connecting PagerDuty services, escalation policies, and incidents to the repositories, deployments, and cloud resources Eshu already tracks.

It reads operational state from PagerDuty's REST API v2 and emits structured facts for recent and active open incidents, lifecycle transitions, credential-redacted alerts, nearby change events, and (when enabled) live service, integration, escalation policy, schedule/on-call, and dependency topology. See the [central Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md) and the [PagerDuty Evidence Contract](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/pagerduty-evidence.md) for how Eshu correlates these facts across the graph.

```mermaid
flowchart LR
    A["PagerDuty REST API"] --> B["This collector"]
    B --> C["Eshu extension host"]
    C --> D["Eshu core"]
```

In words: PagerDuty answers, this collector translates, the extension host validates and commits, and Eshu core owns admission and storage. The host drives the exchange one claim (one bounded unit of work) at a time.

## When to use it, and when to walk away

Use it when you want Eshu to reason about incidents alongside everything else it tracks. "What changed near this outage, which alert fired, and who is on call?" is the kind of question this evidence supports.

Walk away if you need to page someone, acknowledge or resolve an incident, or replace PagerDuty. This collector only issues HTTP `GET` reads. It writes nothing back, ever.

## Local quickstart

Run one sanitized claim locally against the committed [request.example.json](request.example.json) fixture:

```bash
go run ./cmd/collector --sdk-stdio < request.example.json
```

Without `ESHU_PAGERDUTY_API_TOKEN` exported, the collector validates the request and config locally without making any network call, prints canonical JSON log lines (including `collector health`) on stderr, and writes a `terminal` SDK `Result` (`failure_class: "credential_missing"`) — carrying live metric deltas in `telemetry` — on stdout with exit code `0`. See [docs/reference/telemetry.md](docs/reference/telemetry.md).

To query a real PagerDuty account, export a read-only REST API v2 token (and set `account_id` / `scope_id` in your copy of the request):

```bash
export ESHU_PAGERDUTY_API_TOKEN="<your-readonly-rest-api-token>"
go run ./cmd/collector --sdk-stdio < request.example.json > result.json
```

In production, the extension host seeds the release binary (`/collector seed --dest DIR`) and invokes `collector --sdk-stdio` per claim. See [docs/guides/operations.md](docs/guides/operations.md) and [docs/reference/configuration.md](docs/reference/configuration.md) for seeding, sizing, and grants.

## Required permissions and least-privilege token scopes

Provision a **read-only PagerDuty REST API v2 token** with **zero write, acknowledgement, resolution, or incident-trigger permissions**. Every outbound API call in this collector is an HTTPS `GET` request; it never issues `POST`, `PUT`, `PATCH`, or `DELETE`, and it refuses HTTP redirects.

The collector reads its credential exclusively from the environment variable named by `config.token_env` (`ESHU_PAGERDUTY_API_TOKEN` in the examples) and sends it on every request as:

```text
Authorization: Token token=<api-token>
```

- **Supported least-privilege tokens**: a PagerDuty REST API v2 **General Access Read-Only REST API key** (recommended for account-wide read visibility) or a **read-only User Token** (scoped to that user's visible teams and services).
- **Unsupported auth and transport**: OAuth 2.0 `Bearer` tokens are not supported (`Authorization: Bearer ...` is not implemented). Plain `http://` base URLs are rejected unless the host is loopback (`localhost` or loopback IP).
- **Baseline read scopes (always queried)**: read access to Incidents (`GET /incidents`), Incident Log Entries (`GET /incidents/{id}/log_entries`), Incident Alerts (`GET /incidents/{id}/alerts`), Related Change Events (`GET /incidents/{id}/related_change_events`), and Change Events (`GET /change_events`). HTTP `401`/`403` on `/incidents` or `/incidents/{id}/log_entries` (and on `/services` when `config_validation_enabled: true` without `allowed_service_ids`) fails the claim terminal with `auth_denied`.
- **Optional read scopes** (queried only when `config_validation_enabled: true` or `allowed_service_ids` is set): read access to Services, Integrations, Vendors, Teams, Escalation Policies, Schedules, On-Calls, Business Services, and Service Dependencies. HTTP `401`/`403` on per-service, routing, standalone change, or per-incident alert and related-change reads degrades to a `permission_hidden` coverage warning (`partial` result), and `404` on plan-gated endpoints degrades cleanly.

See [docs/reference/configuration.md](docs/reference/configuration.md) for the full read-only endpoint list and permission degradation rules.

## Environment variables

| Variable | Purpose |
| --- | --- |
| *(named by `config.token_env`, e.g. `ESHU_PAGERDUTY_API_TOKEN`)* | Read-only PagerDuty REST API v2 token (required at claim time; never logged, traced, or emitted). |
| `COLLECTOR_IMAGE_REF` | Digest-pinned OCI image reference (`repo@sha256:<64 hex>`) stamped into `manifest.yaml` by `collector seed` when `--image-ref` is omitted. |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_INSECURE` | Optional OTLP span export settings (`grpc` default or `http/protobuf`; metric deltas always travel in `Result.Telemetry`). |
| `TRACEPARENT`, `TRACESTATE` | W3C Trace Context fallback when the host Request carries no `trace_context`. |

## Docs

| Question on your mind | Page |
| --- | --- |
| Where is everything in `docs/`? | [docs/README.md](docs/README.md) |
| How do incidents become facts? | [docs/architecture/README.md](docs/architecture/README.md) |
| What goes in the config file and token setup? | [docs/reference/configuration.md](docs/reference/configuration.md) |
| Which fact kinds and SDK versions are pinned? | [docs/reference/facts.md](docs/reference/facts.md) |
| Which metrics, spans, and logs are emitted? | [docs/reference/telemetry.md](docs/reference/telemetry.md) |
| How do I run, release, or debug it? | [docs/guides/operations.md](docs/guides/operations.md) |

Keep [request.example.json](request.example.json), [config.example.yaml](config.example.yaml), [grant.example.json](grant.example.json), [manifest.yaml](manifest.yaml), and [testdata/README.md](testdata/README.md) within reach.

## Related repos

- [eshu](https://github.com/eshu-hq/eshu): core and the extension host that runs this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk): the collector and fact-schema modules pinned here.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy): deployment wiring for Eshu components.
- [Central Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), [PagerDuty Evidence Contract](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/pagerduty-evidence.md), [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), and the [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## Scope and manifest

One activation covers one PagerDuty account, querying windowed incidents, active open incidents, standalone change events, and per-incident log entries, related change events, and credential-redacted alerts. Service, escalation policy, schedule/on-call, and dependency reads run when `config_validation_enabled` is true or `allowed_service_ids` is set.

Manifest version is `0.2.1` for collector kind `pagerduty`. Exact SDK pins and the release flow live in [docs/guides/operations.md](docs/guides/operations.md) and [docs/reference/facts.md](docs/reference/facts.md). If a fact kind changes, update [manifest.yaml](manifest.yaml), [docs/architecture/README.md](docs/architecture/README.md), and [docs/reference/facts.md](docs/reference/facts.md) together.

## Developing

Run `make ci` before pushing, and run `go test -v -count=1 -run TestProducerFixtureConformance ./...` to verify the committed producer fixture and digest pin against live loopback collection. Details are in [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/guides/operations.md](docs/guides/operations.md).

## Contributing, security, license

Start with [CONTRIBUTING.md](CONTRIBUTING.md). License: MIT, see [LICENSE](LICENSE). Report security problems privately through [GitHub Private Vulnerability Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md). Do not open a public issue for a vulnerability.
