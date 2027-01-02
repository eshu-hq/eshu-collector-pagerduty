# Configuring the PagerDuty collector

One activation describes one PagerDuty account. The host reads the full YAML file: `host` and `process` configure the host, and everything under `config` reaches this collector as the Request `config` map. [config.example.yaml](../../config.example.yaml) is a complete activation file with placeholders, and [request.example.json](../../request.example.json) shows the full stdin SDK Request payload. In the example, `host.sourceSystem` is `pagerduty` and `host.scope.kind` is `pagerduty_account`.

Choose your scope ID carefully and keep it stable. Scope IDs sit inside stable fact keys, so changing `scope_id` later makes the same account look new to Eshu.

## Configuration keys

| Key | Behavior |
| --- | --- |
| `provider` | Optional. Must be blank or `"pagerduty"`. |
| `scope_id` | Required, and must equal `host.scope.id`. A claim for any other scope fails terminal with `scope_not_configured`. |
| `account_id` | Required. The PagerDuty account identifier for this activation. |
| `token_env` | Required. Names the environment variable holding the PagerDuty API token (`ESHU_PAGERDUTY_API_TOKEN` in the examples; must match `^[A-Za-z_][A-Za-z0-9_]{0,127}$`). The token itself is never placed in config. |
| `api_base_url` | Optional. Defaults to `https://api.pagerduty.com`. Plain `http` is accepted only for loopback hosts (`localhost`, `127.0.0.1`, `::1`); redirects are refused. |
| `source_uri` | Optional. A credential-free fallback source reference (defaults to `api_base_url` if omitted). |
| `incident_lookback` | How far back windowed incidents and standalone change events are read. Default and example: `6h` (Go duration string). Active open incidents (`triggered`/`acknowledged`) are also queried alongside the window so long-running incidents never miss updates. |
| `incident_limit`, `log_entry_limit`, `change_event_limit` | Page sizes from `0` to `100`. Zero requests PagerDuty's maximum page size (`100`), bounded by remaining `pagination_max_records`. |
| `pagination_max_pages`, `pagination_max_records` | Hard bounds per list endpoint (`0` to `100` pages, `0` to `5000` records; example uses `10` pages and `1000` records). `0` selects the defaults (`10` pages, `1000` records). Hitting a bound while PagerDuty still reports `more: true` emits a `truncated` coverage warning. |
| `allowed_service_ids` | Optional. Read only these PagerDuty service IDs instead of every service in the account. Setting this list also enables scoped service/routing reads for those services. |
| `config_validation_enabled` | Set to `true` to read live technical and business services, integrations with resolved vendor names, escalation policies, schedules with current on-calls, teams, and service dependencies across the account. |
| `config_resource_limit` | Page size for configuration/routing reads (`0` to `100`; defaults to `100` when config or allowlisted service reads are enabled). |
| `max_result_bytes` | Above this many encoded bytes the claim fails terminal with `result_too_large`. Default and example: `3500000` (ceiling `64 MiB`). Raise `process.stdout_limit_bytes` alongside it. Also honors `limits.maxResultBytes` from the host-injected `limits` stanza when `max_result_bytes` is `0`. |
| `limits` | Optional host-injected limits stanza accepted verbatim from the activation envelope. Subkeys: `maxResultBytes` (honored as the encoded-result byte limit when top-level `max_result_bytes` is `0`; ceiling `64 MiB`), `maxRecordsPerClaim` (accepted and enforced by the host), `maxPayloadBytes` (accepted and enforced by the host), and `claimTimeoutSeconds` (accepted and enforced by the host; claim execution honors `claim.deadline`). |
| `allow_empty_successor` | Parsed but unsupported. Setting it to `true` fails closed with `unsupported_option` (see known limits in [operations.md](../guides/operations.md)). |

## Provider authentication and minimum read-only access

`token_env` names the environment variable the collector reads at claim time. If that variable is unset or blank, the claim fails terminal with `credential_missing` before any HTTP request is made. The token never appears in facts, statuses, logs, or error messages.

### Supported header and token types

Every PagerDuty request is an HTTPS `GET` with `Accept: application/json` and:

```text
Authorization: Token token=<value-of-token_env>
```

- **General Access Read-Only REST API key (v2)** (recommended): provides account-wide read-only access without write permissions.
- **Read-only User Token (v2)**: supported with the same `Token token=<value>` header when you want reads restricted to the teams and services visible to a specific PagerDuty user.
- **OAuth 2.0 `Bearer` tokens are not supported**: the client always formats `Authorization: Token token=...` and has no `Bearer` auth mode.

### Read-only endpoints and permission behavior

Provision the token with read-only access to the endpoints your activation uses:

- **Baseline incident collection (always runs)**:
  - `GET /incidents` (windowed and active open)
  - `GET /incidents/{id}/log_entries`
  - `GET /incidents/{id}/related_change_events`
  - `GET /incidents/{id}/alerts`
  - `GET /change_events`
- **Optional configuration and routing reads** (only when `config_validation_enabled: true` or `allowed_service_ids` is non-empty):
  - `GET /services` or `GET /services/{id}`
  - `GET /services/{id}/integrations`
  - `GET /vendors` (fetched once per claim when integrations reference a vendor ID)
  - `GET /teams`
  - `GET /business_services` (when `allowed_service_ids` is empty)
  - `GET /escalation_policies`
  - `GET /schedules` and `GET /oncalls`
  - `GET /service_dependencies/technical_services/{id}` and `GET /service_dependencies/business_services/{id}`

HTTP `401`/`403` on `/incidents`, `/incidents/{id}/log_entries`, or `/services` (when `config_validation_enabled: true` without `allowed_service_ids`) fails the claim terminal with `auth_denied`. On other optional configuration, routing, standalone change-event, or per-incident child reads (`/incidents/{id}/alerts`, `/incidents/{id}/related_change_events`), `401`/`403` degrades to a `permission_hidden` coverage warning (`partial` result), and `404` on plan-gated optional endpoints degrades cleanly so accounts without Business Services or Service Dependencies still complete.

## Grants before activation

All fifteen emitted fact kinds belong to Eshu core, so the host requires a live producer grant per kind before activation. [grant.example.json](../../grant.example.json) lists all fifteen with `scope: "pagerduty"`, `version: "0.2.1"`, and `schema_versions: ["1.0.0"]`. Note that a grant's `scope` is the collector kind (`pagerduty`), not your account `scope_id`.

Installs use allowlist trust today. Releases use keyless `cosign sign` without Eshu trust annotations, so strict trust mode (which checks those annotations) is not supported yet.
