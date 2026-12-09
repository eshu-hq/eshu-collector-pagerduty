# Architecture

Incidents tell stories: something fired, alerts grouped underneath it, someone got paged, a change landed nearby, things calmed down. This collector reads that story out of PagerDuty's REST API and retells it as facts Eshu can store. When enabled, it also reads live service, integration, escalation policy, schedule/on-call, and service-dependency configuration.

## The cast

See [Diagrams](../diagrams/README.md) for the picture.

Text version: PagerDuty's REST API feeds this collector, the collector feeds the extension host, and the host feeds Eshu core. The host hands over one claim, validates the result, and owns claims, leases (timed ownership of the work), envelope building, and commits. Core owns admission, projection, and persistence. All the PagerDuty conversation happens in this collector.

## One claim, narrated

See [Diagrams](../diagrams/README.md) for the picture.

Same flow, prose edition: a request arrives and config gets checked before any network traffic, including whether the claim scope matches the one account this activation serves. Then the collector pages through recent incidents inside your lookback window plus currently active open incidents (`statuses[]=triggered&statuses[]=acknowledged&date_range=all`, deduplicated by ID). For each incident it runs a bounded parallel fan-out (8 workers sharing a 10 req/s rate limiter) to fetch timeline entries, related change events, and credential-redacted alerts, stopping new dispatches at 80% of the claim-deadline budget so the collected remainder ships as `partial` with bounded `deadline_budget` warnings instead of expiring empty. Standalone `/change_events` are fetched next and deduplicated against incident-related change events. Technical/business services, integrations (with cached vendor lookup), teams, escalation policies, schedules with active on-calls, and service dependencies join in only when `config_validation_enabled` is set or you've named services in `allowed_service_ids`. Incident reads always run, since they're the main event.

Pagination stays on a leash. Page counts and record counts have hard bounds, and hitting one with more data waiting produces a truncation warning instead of a quiet cutoff. You'll always know when the story got abridged.

## The ten kinds of fact

This table mirrors the `emittedFacts` in `manifest.yaml`. If you change one side, change the other side too. Each kind carries schema `1.0.0` and confidence `reported`, because PagerDuty reported the values itself.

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
| `incident_routing.coverage_warning` | a bound hit, deadline skip, rate-limited or hidden/missing resource, or unusable record | whichever read above came up short |

Keep this in your back pocket: no result, status, metric, or log line carries a provider response body, API token, `integration_key`, `routing_key`, webhook secret, alert credential, user phone/SMS/private email, or credentialed URL (`sanitized_html_url`, `sanitized_source_url`, and `incident.alert` `source_ref.uri` strip userinfo, all query parameters, and fragments). What travels is bounded structural metadata, incident evidence, and bounded failure vocabulary.

## Firm boundaries

This collector never writes to PagerDuty. No paging, no acknowledging, no resolving, not even by accident, since the code only issues reads. It holds no Postgres, graph, queue, or lease handle, and it never imports Eshu core internals (`boundary_test.go` checks). It doesn't build the durable envelope or commit facts, and it doesn't decide a claim's fate beyond the failure class it reports. Kinds outside the ten above never appear, whatever the API returns.
