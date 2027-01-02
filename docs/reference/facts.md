# Facts reference

## The fifteen kinds of fact

This table mirrors `emittedFacts` in [manifest.yaml](../../manifest.yaml). If you change one side, update the other side together. Each kind carries schema `1.0.0` and confidence `reported`, because PagerDuty reported the values directly. Each observed routing resource is dual-emitted under both its legacy PagerDuty-specific kind (`incident_routing.observed_pagerduty_*`) and its vendor-neutral canonical kind (`incident_routing.observed_*`).

| Kind | One of these records… | PagerDuty read behind it |
| --- | --- | --- |
| `incident.record` | a single incident (windowed or currently active open) with plaintext service, escalation policy, team, alert count, and triggering rule metadata | `GET /incidents` (`since`/`until` and `statuses[]=triggered&statuses[]=acknowledged&date_range=all`) |
| `incident.lifecycle_event` | one timeline entry on an incident | `GET /incidents/{id}/log_entries` |
| `incident.alert` | one credential-redacted alert grouped under an incident | `GET /incidents/{id}/alerts` |
| `change.record` | one change related to an incident or observed in the lookback window (deduplicated) | `GET /incidents/{id}/related_change_events`, `GET /change_events` |
| `incident_routing.observed_pagerduty_service` | a live technical or business service with plaintext structural metadata and sanitized `point_of_contact` display name | `GET /services`, `GET /services/{id}`, `GET /business_services` |
| `incident_routing.observed_pagerduty_integration` | a live integration on a service with plaintext name and resolved vendor name (`integration_key` and `routing_key` strictly redacted) | `GET /services/{id}/integrations`, cached `GET /vendors` |
| `incident_routing.observed_pagerduty_escalation_policy` | a live escalation policy with rules and display-name-only targets | `GET /escalation_policies`, `GET /teams` |
| `incident_routing.observed_pagerduty_schedule` | a live on-call schedule with current responder display names and user IDs only (never phone, SMS, or private email) | `GET /schedules`, `GET /oncalls`, `GET /teams` |
| `incident_routing.observed_pagerduty_service_dependency` | a live business-to-technical or technical-to-technical service dependency | `GET /service_dependencies/technical_services/{id}`, `GET /service_dependencies/business_services/{id}` |
| `incident_routing.observed_service` | vendor-neutral canonical mirror of an observed technical or business service | `GET /services`, `GET /services/{id}`, `GET /business_services` |
| `incident_routing.observed_integration` | vendor-neutral canonical mirror of an observed service integration (`integration_key` and `routing_key` strictly redacted) | `GET /services/{id}/integrations`, cached `GET /vendors` |
| `incident_routing.observed_escalation_policy` | vendor-neutral canonical mirror of an observed escalation policy | `GET /escalation_policies`, `GET /teams` |
| `incident_routing.observed_schedule` | vendor-neutral canonical mirror of an observed on-call schedule | `GET /schedules`, `GET /oncalls`, `GET /teams` |
| `incident_routing.observed_service_dependency` | vendor-neutral canonical mirror of an observed service dependency | `GET /service_dependencies/technical_services/{id}`, `GET /service_dependencies/business_services/{id}` |
| `incident_routing.coverage_warning` | a bound hit, deadline skip, rate-limited or hidden/missing resource, or unusable record | whichever read above came up short |

No result, status, metric, or log line carries a provider response body, API token, `integration_key`, `routing_key`, webhook secret, alert body credential, user phone/SMS/private email, or credentialed URL. What travels is bounded structural metadata, incident evidence, and bounded failure vocabulary.

## SDK pins

Exact pins from [go.mod](../../go.mod), with no `replace` directives:

| Module | Pin |
| --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.6.1` |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.5.0` |
| `github.com/eshu-hq/eshu-sdk/otel` | `v0.1.0` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `v0.6.1` |
| `go.opentelemetry.io/otel` | `v1.48.0` |
| `gopkg.in/yaml.v3` | `v3.0.1` |

Go version in `go.mod`: `1.26.12`.

The manifest ([manifest.yaml](../../manifest.yaml)) is the source of truth for this list. If a fact kind changes, update the manifest and this page together.
