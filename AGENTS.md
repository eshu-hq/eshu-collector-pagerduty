# AGENTS.md

Repo-specific rules for agents working in eshu-collector-pagerduty.

## What this repo is

A standalone, read-only PagerDuty collector for Eshu. One bounded
collector-sdk Request goes in on stdin, PagerDuty REST API v2 GET reads
happen, and one SDK Result of incident-context facts comes out on stdout.
It never writes to PagerDuty.

## Hard rules

- Published SDK modules only: `github.com/eshu-hq/eshu-sdk/collector`,
  `github.com/eshu-hq/eshu-sdk/factschema`, `github.com/eshu-hq/eshu-sdk/otel`,
  `github.com/eshu-hq/eshu-sdk/runtimecontract`, plus
  `go.opentelemetry.io/otel`, `gopkg.in/yaml.v3`, the standard library, and
  this module's internal packages. Never import Eshu core (`go/internal`)
  or another collector. `boundary_test.go` enforces this; keep its allowlist
  strictly in sync when dependencies change.
- Zero `replace` directives in `go.mod`, ever. Use published proxy versions.
- Never lower the coverage floor (`COVERAGE_FLOOR` in `Makefile`, mirrored in
  `.github/workflows/ci.yml`). Never exceed 500 lines in any Go file.
- Never weaken `redaction_canary_test.go`. No API token, routing key,
  integration key, webhook secret, email, phone, or provider body may reach
  facts, summaries, `Result.Telemetry`, logs, or span attributes. When you
  add a telemetry surface, extend the canary test to cover it.
- Stdout is exactly one JSON `collector.Result`. All logging is canonical
  JSON on stderr through the `BootstrapCollector` logger (`rt.Logger`).
- Metrics keep the manifest prefix `eshu_dp_pagerduty_collector_` with
  bounded, closed-set labels only. Spans are `pagerduty.collect` and
  `pagerduty.api` with bounded attributes only. See
  `docs/reference/telemetry.md`.
- `manifest.yaml` is the source of truth for emitted fact kinds. Change it
  together with `collector.go`, `docs/architecture/README.md`, and
  `docs/reference/facts.md`.
- Every non-test Go package keeps a `doc.go`.
- Zero AI attribution in commits, comments, or docs. Zero tracker links or
  issue references in committed files; keep that context in the PR
  description instead.
- Tests use synthetic fixtures only (`testdata/`); never commit real
  PagerDuty payloads, account identifiers, or credentials.

## Workflow

- Read `docs/` and the entry point (`cmd/collector/main.go`) before editing
  handlers or domain logic.
- Test-driven: reproduce with a failing test first, then fix. Run `make ci`
  (lint, test, race, coverage floor, tidy diff, 500-line cap) before pushing.
- Branch from `main`; never push to `main` directly.
