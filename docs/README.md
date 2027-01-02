# eshu-collector-pagerduty documentation

Reference and operations documentation for the Eshu PagerDuty collector.

New here? Start with the [README](../README.md) for the local quickstart and authentication overview, then use the guides and references below.

## Architecture and operations

- [Architecture](architecture/README.md) — claim execution flow, emitted fact kinds, redaction guarantees, and module boundaries.
- [Operating the PagerDuty collector](guides/operations.md) — container seeding, token setup, claim budgets, result states, metrics, troubleshooting, known limits, and releases.

## Reference

- [Configuration](reference/configuration.md) — activation keys, PagerDuty REST API token authentication, required read-only endpoints, and host producer grants.
- [Facts](reference/facts.md) — all fifteen emitted fact kinds, backing PagerDuty endpoints, redaction rules, and `go.mod` SDK version pins.
- [Telemetry](reference/telemetry.md) — hybrid `BootstrapCollector` OTLP + `Result.Telemetry` export, the nine `eshu_dp_pagerduty_collector_*` metrics, spans, canonical stderr logs, and telemetry env vars.

## Developing and testing

- [Contributing](../CONTRIBUTING.md) — local `make ci` checks, coverage floor, lint rules, and CI lane routing.
- [Test data](../testdata/README.md) — synthetic API fixtures and parity golden suite.
