// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector is the Eshu PagerDuty collector, packaged as a component
// extension that the Eshu component-extension host runs with the process
// runner.
//
// The host writes one bounded collector-sdk/v1alpha1 Request to the process's
// standard input and reads one collector-sdk/v1alpha1 Result from its standard
// output. The package turns that Request into PagerDuty REST reads and the
// Result into the incident-context fact kinds the Eshu core already owns:
// incident.record, incident.lifecycle_event, incident.alert, change.record,
// and the incident_routing observed-service, observed-integration,
// observed-escalation-policy, observed-schedule, observed-service-dependency,
// and coverage-warning kinds. The host builds the durable envelope, validates
// the Result, and owns claims, leases, and commits.
//
// Telemetry: the command (cmd/collector) bootstraps OpenTelemetry through
// github.com/eshu-hq/eshu-sdk/otel BootstrapCollector, which extracts W3C
// trace context from Request.TraceContext (TRACEPARENT/TRACESTATE env
// fallback), exports the nine eshu_dp_pagerduty_collector_* metrics as live
// deltas in Result.Telemetry, flushes bounded OTLP spans, and writes
// canonical JSON logs to stderr so stdout stays pure JSON Result. See
// docs/reference/telemetry.md.
//
// Boundary: this package imports only the published SDK modules
// (github.com/eshu-hq/eshu-sdk/collector,
// github.com/eshu-hq/eshu-sdk/factschema, github.com/eshu-hq/eshu-sdk/otel,
// github.com/eshu-hq/eshu-sdk/runtimecontract), go.opentelemetry.io/otel,
// the standard library, and this module's own internal packages. It never
// imports go/internal from the core module, another collector
// implementation, or any Postgres, graph, queue, or lease handle.
// boundary_test.go enforces that boundary.
package collector
