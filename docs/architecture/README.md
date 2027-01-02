# Architecture

Incidents tell stories: something fired, alerts grouped underneath it, someone got paged, a change landed nearby, things calmed down. This collector reads that story out of PagerDuty's REST API and retells it as facts Eshu can store. When enabled, it also reads live service, integration, escalation policy, schedule/on-call, and service-dependency configuration.

## Responsibilities

```mermaid
flowchart LR
    P["PagerDuty REST API"] --> C["This collector"]
    C --> H["Eshu extension host"]
    H --> K["Eshu core"]
```

PagerDuty's REST API feeds this collector, the collector feeds the extension host, and the host feeds Eshu core. The host hands over one claim, validates the result, and owns claims, leases (timed ownership of the work), envelope building, and commits. Core owns admission, projection, and persistence. All PagerDuty HTTP communication lives in this collector.

## One claim, start to finish

```mermaid
sequenceDiagram
    participant Host as Extension host
    participant Col as Collector
    participant PD as PagerDuty API
    Host->>Col: Request on stdin (one claim)
    Col->>Col: validate config, resolve token_env, check scope
    Col->>PD: GET /incidents (windowed + active open, paged)
    loop bounded 8-worker fan-out (10 req/s, stops at 80% deadline)
        Col->>PD: GET /incidents/{id}/log_entries
        Col->>PD: GET /incidents/{id}/related_change_events
        Col->>PD: GET /incidents/{id}/alerts
    end
    Col->>PD: GET /change_events (standalone, deduplicated)
    opt config_validation_enabled or allowed_service_ids set
        Col->>PD: GET services, integrations, vendors, teams, policies, schedules, oncalls, dependencies
    end
    Col->>Col: normalize, redact secrets, build facts + warnings
    Col-->>Host: Result on stdout
    Host->>Host: validate and commit
```

A request arrives on stdin and configuration is validated before any network traffic, including verifying that `claim.scope.id` matches `config.scope_id` and that `token_env` resolves a non-empty token. The collector then pages through recent incidents inside `incident_lookback` (`sort_by=created_at:desc`) plus currently active open incidents (`statuses[]=triggered&statuses[]=acknowledged&date_range=all`, deduplicated by ID). For each incident it runs a bounded parallel fan-out (8 workers sharing a 10 req/s rate limiter) to fetch timeline entries, related change events, and credential-redacted alerts, stopping new dispatches at 80% of the claim-deadline budget so the collected remainder ships as `partial` with bounded `deadline_budget` warnings instead of expiring empty. Standalone `/change_events` are fetched next and deduplicated against incident-related change events. Technical and business services, integrations (with cached vendor lookup), teams, escalation policies, schedules with active on-calls, and service dependencies are read only when `config_validation_enabled` is true or `allowed_service_ids` is non-empty.

Pagination stays bounded. Page counts and record counts have hard limits (`pagination_max_pages`, `pagination_max_records`), and hitting a limit while PagerDuty still reports `more: true` produces a `truncated` coverage warning rather than a silent cutoff.

## Auth and permissions

```mermaid
flowchart LR
    Env["token_env"] -->|"Authorization: Token token=..."| Col["internal/pagerduty"]
    Col -->|"GET only (REST v2)"| PD["PagerDuty API"]
    PD -->|"Read-Only API key"| Data["5 baseline + 9 optional GETs"]
    PD -->|"401/403 on /incidents, /log_entries, or /services (no allowlist)"| Term["terminal auth_denied"]
    PD -->|"401/403 on alerts, changes, or other optional reads"| Part["partial permission_hidden"]
```

Only `Authorization: Token token=<api-token>` is sent (no OAuth Bearer); non-loopback `http://` URLs are rejected before any HTTP call. See [Read-only endpoints and permission behavior](../reference/configuration.md#read-only-endpoints-and-permission-behavior) for the full endpoint-by-endpoint split.

## The fifteen kinds of fact

This table mirrors `emittedFacts` in [manifest.yaml](../../manifest.yaml) and [docs/reference/facts.md](../reference/facts.md). Each kind carries schema `1.0.0` and confidence `reported`. Each observed routing resource is dual-emitted under both its legacy PagerDuty-specific kind (`incident_routing.observed_pagerduty_*`) and its vendor-neutral canonical kind (`incident_routing.observed_*`).

| Kind | One of these records… | PagerDuty read behind it |
| --- | --- | --- |
| `incident.record` | a single incident (windowed or active open) with plaintext service, escalation policy, team, alert count, and triggering rule metadata | `GET /incidents` (`since`/`until` and active open) |
| `incident.lifecycle_event` | one timeline entry on an incident | `GET /incidents/{id}/log_entries` |
| `incident.alert` | one credential-redacted alert grouped under an incident | `GET /incidents/{id}/alerts` |
| `change.record` | one change related to an incident or observed standalone in the lookback window (deduplicated) | `GET /incidents/{id}/related_change_events`, `GET /change_events` |
| `incident_routing.observed_pagerduty_service` | a live technical or business service with plaintext structural metadata and sanitized `point_of_contact` display name | `GET /services`, `GET /services/{id}`, `GET /business_services` |
| `incident_routing.observed_pagerduty_integration` | a live integration on a service with plaintext name and resolved vendor name (`integration_key` and `routing_key` strictly redacted) | `GET /services/{id}/integrations`, cached `GET /vendors` |
| `incident_routing.observed_pagerduty_escalation_policy` | a live escalation policy with rules and display-name-only targets | `GET /escalation_policies`, `GET /teams` |
| `incident_routing.observed_pagerduty_schedule` | a live on-call schedule with active responder display names and user IDs only (never phone, SMS, or private email) | `GET /schedules`, `GET /oncalls`, `GET /teams` |
| `incident_routing.observed_pagerduty_service_dependency` | a live business-to-technical or technical-to-technical service dependency | `GET /service_dependencies/technical_services/{id}`, `GET /service_dependencies/business_services/{id}` |
| `incident_routing.observed_service` | vendor-neutral canonical mirror of an observed technical or business service | `GET /services`, `GET /services/{id}`, `GET /business_services` |
| `incident_routing.observed_integration` | vendor-neutral canonical mirror of an observed service integration (`integration_key` and `routing_key` strictly redacted) | `GET /services/{id}/integrations`, cached `GET /vendors` |
| `incident_routing.observed_escalation_policy` | vendor-neutral canonical mirror of an observed escalation policy | `GET /escalation_policies`, `GET /teams` |
| `incident_routing.observed_schedule` | vendor-neutral canonical mirror of an observed on-call schedule | `GET /schedules`, `GET /oncalls`, `GET /teams` |
| `incident_routing.observed_service_dependency` | vendor-neutral canonical mirror of an observed service dependency | `GET /service_dependencies/technical_services/{id}`, `GET /service_dependencies/business_services/{id}` |
| `incident_routing.coverage_warning` | a bound hit, deadline skip, rate-limited or hidden/missing resource, or unusable record | whichever read above came up short |

No result, status, metric, or log line carries a provider response body, API token, `integration_key`, `routing_key`, webhook secret, alert credential, user phone/SMS/private email, or credentialed URL (`sanitized_html_url`, `sanitized_source_url`, and `incident.alert` `source_ref.uri` strip userinfo, all query parameters, and fragments).

## Firm boundaries

This collector never writes to PagerDuty — every outbound HTTP call is `GET`. It holds no Postgres, graph, queue, or lease handle, and it never imports Eshu core internals (`boundary_test.go` enforces this). It does not build the durable envelope or commit facts, and it never emits fact kinds outside the fifteen declared in `manifest.yaml`.
