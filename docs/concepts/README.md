# Concepts

## What this is

A pre-release, read-only collector that brings PagerDuty's operational state into Eshu as facts: recent and active open incidents, lifecycle transitions, triggering alerts, related and standalone change events, and — when `config_validation_enabled` is true or `allowed_service_ids` is set — services, business services, vendor-resolved integrations, escalation policies, schedules with current on-call display names/IDs, and service dependencies.

## Why it exists

"What changed near this outage, which alert fired, and who is on call?" is exactly the kind of question this evidence supports. PagerDuty remembers the timeline and routing graph; this collector retells it in a sanitized form Eshu can store and reason over.

## The cost model to remember

One activation covers one PagerDuty account. The incident sweep pages incidents inside your lookback window plus active open (`triggered`/`acknowledged`) incidents, fans out up to 8 workers with a 10 req/s token bucket for per-incident log entries, related change events, and alerts (stopping cleanly at 80% of the remaining claim deadline with per-incident skip warnings), and reads standalone change events. Service, integration, escalation policy, schedule/on-call, and dependency reads join when `config_validation_enabled` is set or you name services in `allowed_service_ids`.

## Claims, grants, and honest truncation

The host drives everything one claim at a time and owns claims, leases, envelope building, and commits; core owns admission and storage. All ten kinds are core-owned, so host-side grants gate activation. Pagination and deadline budgets have hard bounds, and hitting one with more data waiting produces a coverage warning — the story may be abridged, but never silently.

## Boundaries

It never writes to PagerDuty — no paging, acknowledging, or resolving. It holds no Postgres, graph, queue, or lease handle, and never imports Eshu core internals. No result, status, or log line carries a provider response body, a token, or a credential-bearing URL.
