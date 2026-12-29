# Telemetry

This collector uses the hybrid short-lived collector telemetry model from
`github.com/eshu-hq/eshu-sdk/otel`: the command calls `BootstrapCollector`
once per claim, records the nine `eshu_dp_pagerduty_collector_*` metrics on
OpenTelemetry instruments, exports them as live deltas in
`collector.Result.Telemetry` for host-side cumulative replay, flushes bounded
OTLP spans on shutdown, and writes canonical JSON logs to stderr. Stdout
carries exactly one JSON `collector.Result` document and nothing else.

## Bootstrap

`cmd/collector` decodes the host Request, then calls
`sdkotel.BootstrapCollector` with:

- `ServiceName: "eshu-collector-pagerduty"` and the manifest version as
  `ServiceVersion`.
- `LogWriter` set to stderr (never stdout).
- An SDK `collector.Request` carrying the claim, contract, config, and the
  W3C trace context.

W3C trace context extraction, in order:

1. `request.trace_context.traceparent` / `.tracestate` from the host Request
   (`Request.TraceContext`).
2. The `TRACEPARENT` / `TRACESTATE` environment variables, for hosts on
   legacy protocols whose strict request decoders do not carry
   `trace_context`. The command reads these through its injectable getenv and
   hands them to `BootstrapCollector`, which also performs the same
   environment fallback internally.

The bootstrapped `Meter`, `Tracer`, and canonical `Logger` are passed into
`Handler` (`Handler.Meter`, `Handler.Tracer`, `Handler.Logger`). After
`Handle` returns, the command snapshots the in-process metrics with
`rt.CollectTelemetry` on a context without cancellation (so a canceled
claim still exports its deltas), validates the snapshot with
`Telemetry.Validate()`, and attaches it as `result.Telemetry`. The
marshaled result is then re-checked against `max_result_bytes`: if the
telemetry would push it over budget, the telemetry is omitted (with a
bounded warning on stderr) so the facts still go out within budget. The
command then writes the Result to stdout and shuts the runtime down with
the bounded, non-fatal OTLP flush timeout (500 ms default). A telemetry
collection failure is likewise a bounded stderr warning, never a failed
claim.

Telemetry bootstrap is non-fatal: if `BootstrapCollector` fails, the claim
still runs, the Result simply carries no `Telemetry`, and health logging
falls back to a minimal JSON `slog` line on stderr.

## Metrics

All nine metrics live under the manifest prefix
`eshu_dp_pagerduty_collector_` (`manifest.yaml`
`spec.telemetry.metricsPrefix`, `collector.MetricsPrefix`). Seven are OTEL
`Int64Counter` instruments; `claim_duration_seconds` and `result_bytes` are
histograms (`Float64Histogram` / `Int64Histogram`) because
`Result.Telemetry` carries counter and histogram deltas only — a per-claim
histogram observation (`count=1`, `sum=<value>`) preserves the legacy gauge
value for host-side replay. The legacy `Metrics.Snapshot()` and
`Metrics.FormatPrometheus()` views (gauges for those two) remain available
for library and local use whether or not a meter is bound.

| Metric | OTEL instrument | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_pagerduty_collector_claims_total` | counter | `state`, `failure_class` | Claims handled by result state and bounded failure class (`none` on success). |
| `eshu_dp_pagerduty_collector_claim_duration_seconds` | histogram (s) | — | Duration of handled claims in seconds. |
| `eshu_dp_pagerduty_collector_facts_emitted_total` | counter | `kind` | Facts emitted by fact kind. |
| `eshu_dp_pagerduty_collector_api_requests_total` | counter | `operation`, `status_class` | Outbound PagerDuty REST requests by closed-set operation token and HTTP status class (`2xx`, `429`, `4xx`, `5xx`, `transport_error`, `other`). |
| `eshu_dp_pagerduty_collector_pages_fetched_total` | counter | — | PagerDuty REST API pages fetched. |
| `eshu_dp_pagerduty_collector_warnings_total` | counter | — | Coverage warnings emitted. |
| `eshu_dp_pagerduty_collector_redactions_total` | counter | — | Integration/routing key redactions applied. |
| `eshu_dp_pagerduty_collector_deadline_skips_total` | counter | — | Incidents skipped by the 80% fan-out deadline cutoff. |
| `eshu_dp_pagerduty_collector_result_bytes` | histogram (By) | — | Encoded byte size of handled claim results. |

Label values are bounded closed-set tokens. `state`, `status_class`, and
`kind` are enforced against explicit allowlists (the SDK result states,
the six status classes above, and the manifest fact kinds from
`FactKinds()`); `operation` and `failure_class` must match
`[a-z0-9_.-]` (max 64 bytes). Anything outside its set records as
`unknown`/`none`/`other`, so an unexpected value can never create a new
high-cardinality series. The histograms use explicit bucket boundaries:
`claim_duration_seconds` spans 0.01–300 s and `result_bytes` spans
256–4194304 By, in roughly doubling steps.

## Spans

- `pagerduty.collect` — one root span per `Handler.Handle` call. Attributes:
  `collector_kind`, plus at completion `state`, `failure_class`, and
  `fact_count`. Status is `Error` with the bounded failure class as the
  description on failure.
- `pagerduty.api` — one child span per outbound PagerDuty REST call,
  started before the HTTP exchange and ended after it, so its duration
  covers the real provider call. Attributes: `operation` (the same
  closed-set token as the metric label, for example `list_incidents`,
  `list_services`, `list_oncalls`) and `status_class`. Status is `Error`
  with the bounded status class as the description when the call fails
  (HTTP 4xx/5xx or a transport failure), `Ok` otherwise.

Spans never carry URLs, incident or service identifiers from provider
payloads, API tokens, emails, phone numbers, routing keys, integration keys,
or webhook secrets.

## Logs

Canonical JSON log lines are written by
`telemetrycontract.NewLogger` (via `rt.Logger`) to **stderr only**. Each line
carries the canonical fields, including:

- `timestamp`, `severity_text`, `message`
- `service_name` (`eshu-collector-pagerduty`), `service_namespace` (`eshu`),
  `component` (`collector`), `runtime_role` (`collector`)
- `severity_number` (`n`), plus `trace_id` / `span_id`, only when a span
  is active (the extracted host trace); records logged without an active
  span omit all three

Two records are emitted per claim:

- `pagerduty claim handled` (from `Handler`): `state`, `failure_class`,
  `fact_count`, `warning_count`, `duration_ms`.
- `collector health` (from the command): `health` (monitor snapshot),
  `resource` (for example `max_result_bytes`), and `claim` (the bounded
  `Summary`, including the legacy `metrics` snapshot map).

## Environment variables

| Variable | Effect |
| --- | --- |
| `TRACEPARENT`, `TRACESTATE` | W3C Trace Context fallback when the Request has no `trace_context`. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP endpoint for span export. Unset means no OTLP export; `Result.Telemetry` still carries the metric deltas. |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` (default) or `http/protobuf`. |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` disables TLS for a bare `host:port` OTLP endpoint. |
| *(named by `config.token_env`)* | The PagerDuty API token itself. Read for API auth only; never logged, traced, or recorded as a label. |

## Redaction guarantees

`redaction_canary_test.go` proves that routing keys, integration keys,
webhook secrets, emails, phone numbers, the API token, and the provider
base URL never appear in emitted facts, the claim summary,
`Result.Telemetry`, canonical stderr logs, or span
names/attributes/events/links/status — on the success path over every
endpoint (config validation enabled) and on HTTP 401/500 failure paths
whose response bodies carry the canaries. Metric labels and span/log attributes
use only the closed-set tokens listed above, and the SDK `Telemetry`
validator additionally rejects sensitive label keys and secret-shaped label
values before the Result leaves the process.
