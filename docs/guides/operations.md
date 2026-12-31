# Operating the PagerDuty collector

In steady state this collector is quiet: the host feeds it claims and commits results. Day-to-day operations focus on token provisioning, claim lease sizing, watching result states, and investigating coverage warnings.

## How it runs

The extension host uses its `process` runner. One `collector-sdk/v1alpha1` Request goes in on stdin, the collector reads the PagerDuty REST API, and one Result comes out on stdout. No arguments (or `--sdk-stdio`) serves one claim, and that is the only serving mode.

For a local smoke run against the sanitized example request:

```bash
go run ./cmd/collector --sdk-stdio < request.example.json
```

Or with the built/seeded binary:

```bash
collector --sdk-stdio < request.example.json > result.json
```

## Authentication and token provisioning

Expose a PagerDuty REST API v2 token in the workload environment variable named by `config.token_env` (for example `ESHU_PAGERDUTY_API_TOKEN`). The collector sends `Authorization: Token token=<value>` on every HTTPS `GET` call and never writes to PagerDuty.

- Prefer a **General Access Read-Only REST API key** for account-wide collection, or a **read-only User Token** to restrict visibility to a user's teams and services.
- Do not supply an OAuth 2.0 `Bearer` access token — the HTTP client only implements `Authorization: Token token=...`.
- Plain `http://` URLs in `api_base_url` are rejected unless the host is loopback (`localhost` or loopback IP), preventing cleartext token transmission.
- Full endpoint and permission details live in [docs/reference/configuration.md](../reference/configuration.md).

## Image and seed

Releases publish `ghcr.io/eshu-hq/eshu-collector-pagerduty`: one static binary at `/collector` on a distroless base with no shell, running as user `65532:65532`. Note the binary path is `/collector` (not `/usr/local/bin/collector`).

The binary installs itself for the host:

```bash
/collector seed --dest DIR [--image-ref REPO@sha256:DIGEST]
```

Seed writes `DIR/collector` (byte copy, mode `0755`) and `DIR/manifest.yaml` (mode `0644`). Re-running is idempotent: matching files stay untouched, and changed ones swap in atomically. The host's `process.command` points at the seeded copy; the container image itself never runs per claim.

`--image-ref` (or `COLLECTOR_IMAGE_REF` when the flag is omitted) stamps the deployed digest into the seeded manifest. The value must be `repository@sha256:<64 hex digits>` (one trailing newline is trimmed). Invalid values exit non-zero, write nothing, and are never echoed back. Omitting it leaves the all-zero placeholder digest from `manifest.yaml` unchanged.

Identity: `dev.eshu.collector.pagerduty`, version `0.2.0`, collector kind `pagerduty`, platform `linux/amd64`, compatible core `>=0.0.5 <0.2.0`.

## Claim budgets and big accounts

Each claim runs against the host's hard kill line at initial lease expiry (`ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL`, named in [config.example.yaml](../../config.example.yaml)). The collector clamps its context `min(2s, 5% of remaining time)` before the claim deadline so it returns a clean result instead of being killed mid-request.

Per-incident child reads (log entries, related change events, and alerts) run in parallel across an 8-worker fan-out pool sharing a 10 req/s token bucket. At 80% of the claim-deadline budget, the fan-out stops starting new incidents and ships the collected remainder as `partial` with bounded per-incident `deadline_budget` warnings (up to 100 per-incident warnings plus a summary warning) instead of discarding the sweep. If standalone `/change_events` or optional routing configuration hits the deadline after incidents are collected, that phase also marks the result `partial` with a `deadline_budget` warning while hydrating already-fetched metadata. Only when the deadline expires before the top-level incident list completes (or before work begins) does the collector return retryable `claim_deadline_exceeded` with no facts.

Size the worker lease before widening lookback windows or enabling config reads. Even with 8 parallel fan-out workers (three calls per incident plus standalone change events and optional config/routing reads), a busy account inside a 6-hour lookback can exceed the 60s default lease; 5 minutes is a practical starting point for busy accounts.

## Signals to watch

Results finish in one of four states:

- `complete`: every list finished without warnings.
- `partial`: facts plus at least one coverage warning (bound hit, deadline skip, hidden/missing optional resource, or unusable record). Facts still commit with explicit gap markers.
- `retryable`: retry later (`rate_limited` on HTTP 408/409/425/429, `retryable` on 5xx/transport/malformed bodies, `claim_deadline_exceeded`, or `canceled`, with `retry_after_seconds` attached when present).
- `terminal`: operator action required (`auth_denied` on 401/403, `not_found` on 404, other 4xx, or `config_invalid`, `credential_missing`, `unsupported_option`, `scope_not_configured`, `invalid_claim`, `result_too_large`, `fact_invalid`).

The collector fills in fact count, warning count, and source latency, and the host records the failure class from the result. Each claim also writes canonical JSON log lines to stderr (including `collector health`, carrying the monitor snapshot, resource bounds, and the bounded claim summary). Those lines are useful for local runs; the host's process runner keeps only a byte count of stderr, so the durable metric path is `Result.Telemetry`, not stderr.

Metrics: the collector records the nine bounded `eshu_dp_pagerduty_collector_*` metrics on OpenTelemetry instruments bootstrapped per claim via `eshu-sdk/otel` `BootstrapCollector` (`claims_total{state,failure_class}`, `claim_duration_seconds`, `facts_emitted_total{kind}`, `api_requests_total{operation,status_class}`, `pages_fetched_total`, `warnings_total`, `redactions_total`, `deadline_skips_total`, and `result_bytes`). They are exported live as validated deltas in `Result.Telemetry` for host-side cumulative replay — metrics are not dropped with stderr — and bounded `pagerduty.collect` / `pagerduty.api` spans flush over OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. W3C trace context comes from the Request `trace_context` (or the `TRACEPARENT`/`TRACESTATE` env fallback). The `collector health` stderr line still embeds the legacy `metrics` snapshot, and `Metrics.FormatPrometheus()` renders Prometheus text exposition format for local/library use (the stdio process runner does not expose an HTTP scrape port). Full detail: [docs/reference/telemetry.md](../reference/telemetry.md).

## Troubleshooting

- `auth_denied`: verify the token in `token_env` is an active PagerDuty REST API v2 key or read-only user token (not an OAuth `Bearer` token) with read permission on `/incidents`.
- `scope_not_configured`: `config.scope_id` and `host.scope.id` drifted apart. They must match exactly.
- `credential_missing`: the environment variable named by `token_env` is unset or empty in the collector workload environment.
- `unsupported_option`: `allow_empty_successor: true` was set. See known limits below.
- Repeated `partial` results with `truncated` warnings: pagination bounds (`pagination_max_pages` / `pagination_max_records`) are clipping busy lists. Raise the bounds, narrow `allowed_service_ids`, or shorten `incident_lookback`.
- `claim_deadline_exceeded` or `deadline_budget` warnings on busy weeks: increase `ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL`.

## Known limits

1. `allow_empty_successor` is not yet wired to `Generation.TrustedDeletion` and fails closed with `unsupported_option`. Without a trusted-deletion attestation, the ingestion store refuses to replace a content-bearing generation with an empty or sharply smaller one.

## Build, test, and release

```bash
make ci     # lint + test + race
make lint   # vet, golangci-lint, format diff, actionlint, tidy diff, 500-line cap
make test   # go build ./... and go test ./... -count=1
make race   # race tests plus the coverage floor (90.8%)
docker build -t eshu-collector-pagerduty:local .
```

`make lint` runs `actionlint` (there is no separate `actionlint` Makefile target). [testdata/README.md](../../testdata/README.md) explains the parity fixtures, and `go test -run TestResultFixturesAreCurrent -update .` rewrites `testdata/fixtures` after an intentional behavior change.

Releases run from `.github/workflows/release.yml` on `main` pushes and `v*` tags. Pull requests publish nothing, and the workflow deploys nothing. A `main` push publishes moving `:main` and `:latest` plus an immutable `:sha-<long-sha>`. A version tag must match `metadata.version` in `manifest.yaml`, follow `vMAJOR.MINOR.PATCH` (with optional semver suffix), and point at the current head of `main`. The workflow builds `linux/amd64`, pushes to GHCR, signs the digest with keyless cosign, attests SLSA provenance and an SPDX SBOM, verifies all three, and confirms anonymous pull. Keep the GHCR package public, and always take the digest from the last successful workflow attempt.

Verify a release before deploying:

```bash
cosign verify ghcr.io/eshu-hq/eshu-collector-pagerduty@sha256:DIGEST \
  --certificate-identity https://github.com/eshu-hq/eshu-collector-pagerduty/.github/workflows/release.yml@refs/tags/vX.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/eshu-hq/eshu-collector-pagerduty@sha256:DIGEST \
  -R eshu-hq/eshu-collector-pagerduty
```

## SDK pins

Exact pins from [go.mod](../../go.mod), with no `replace` directives:

| Module | Pin |
| --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.6.1-0.20261231031356-9fb3a9305f32` |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.4.0` |
| `github.com/eshu-hq/eshu-sdk/otel` | `v0.1.0` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `v0.5.0` |
| `go.opentelemetry.io/otel` | `v1.48.0` |
| `gopkg.in/yaml.v3` | `v3.0.1` |

Go version in `go.mod`: `1.26.12`.
