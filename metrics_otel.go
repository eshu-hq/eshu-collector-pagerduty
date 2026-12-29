// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
)

// otelInstruments holds the nine eshu_dp_pagerduty_collector_* instruments.
//
// Seven instruments are Int64Counters. claim_duration_seconds and
// result_bytes are histograms because sdk.Result.Telemetry carries counter
// and histogram deltas only (gauges are dropped by the OTEL conversion), so a
// per-claim observation (count=1, sum=value) preserves the legacy gauge value
// for host-side replay.
type otelInstruments struct {
	claimsTotal      otelmetric.Int64Counter
	claimDuration    otelmetric.Float64Histogram
	factsEmitted     otelmetric.Int64Counter
	apiRequests      otelmetric.Int64Counter
	pagesFetched     otelmetric.Int64Counter
	warningsTotal    otelmetric.Int64Counter
	redactionsTotal  otelmetric.Int64Counter
	deadlineSkips    otelmetric.Int64Counter
	resultBytesTotal otelmetric.Int64Histogram
}

// BindMeter creates the nine MetricsPrefix OTEL instruments on meter and
// starts recording every Metrics observation on them in addition to the
// legacy in-memory store. A nil meter is an error; a failed bind leaves the
// Metrics recorder in legacy-only mode. Binding twice replaces the first
// bind. The method is safe on a nil receiver.
func (m *Metrics) BindMeter(meter otelmetric.Meter) error {
	if m == nil {
		return fmt.Errorf("collector: BindMeter on nil Metrics")
	}
	if meter == nil {
		return fmt.Errorf("collector: BindMeter requires a non-nil Meter")
	}
	instruments, err := newOTELInstruments(meter)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.otel = instruments
	m.hasOTEL = true
	m.mu.Unlock()
	return nil
}

// setRecordContext stores the context OTEL recordings are attributed to (the
// per-claim span context in Handler.Handle).
func (m *Metrics) setRecordContext(ctx context.Context) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.recordCtx = ctx
	m.mu.Unlock()
}

// clearRecordContext drops the per-claim recording context.
func (m *Metrics) clearRecordContext() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.recordCtx = nil
	m.mu.Unlock()
}

func newOTELInstruments(meter otelmetric.Meter) (otelInstruments, error) {
	var out otelInstruments
	var err error
	if out.claimsTotal, err = meter.Int64Counter(MetricsPrefix+"claims_total",
		otelmetric.WithDescription("PagerDuty collector claims handled by state and failure class."), otelmetric.WithUnit("{claim}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create claims_total instrument: %w", err)
	}
	if out.claimDuration, err = meter.Float64Histogram(MetricsPrefix+"claim_duration_seconds",
		otelmetric.WithDescription("Duration of handled PagerDuty claims in seconds."), otelmetric.WithUnit("s")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create claim_duration_seconds instrument: %w", err)
	}
	if out.factsEmitted, err = meter.Int64Counter(MetricsPrefix+"facts_emitted_total",
		otelmetric.WithDescription("PagerDuty facts emitted by fact kind."), otelmetric.WithUnit("{fact}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create facts_emitted_total instrument: %w", err)
	}
	if out.apiRequests, err = meter.Int64Counter(MetricsPrefix+"api_requests_total",
		otelmetric.WithDescription("Outbound PagerDuty REST API requests by operation and status class."), otelmetric.WithUnit("{request}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create api_requests_total instrument: %w", err)
	}
	if out.pagesFetched, err = meter.Int64Counter(MetricsPrefix+"pages_fetched_total",
		otelmetric.WithDescription("PagerDuty REST API pages fetched."), otelmetric.WithUnit("{page}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create pages_fetched_total instrument: %w", err)
	}
	if out.warningsTotal, err = meter.Int64Counter(MetricsPrefix+"warnings_total",
		otelmetric.WithDescription("PagerDuty coverage warnings emitted."), otelmetric.WithUnit("{warning}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create warnings_total instrument: %w", err)
	}
	if out.redactionsTotal, err = meter.Int64Counter(MetricsPrefix+"redactions_total",
		otelmetric.WithDescription("PagerDuty integration/routing key redactions applied."), otelmetric.WithUnit("{redaction}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create redactions_total instrument: %w", err)
	}
	if out.deadlineSkips, err = meter.Int64Counter(MetricsPrefix+"deadline_skips_total",
		otelmetric.WithDescription("PagerDuty incidents skipped by the 80% fan-out deadline cutoff."), otelmetric.WithUnit("{skip}")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create deadline_skips_total instrument: %w", err)
	}
	if out.resultBytesTotal, err = meter.Int64Histogram(MetricsPrefix+"result_bytes",
		otelmetric.WithDescription("Encoded byte size of handled claim results."), otelmetric.WithUnit("By")); err != nil {
		return otelInstruments{}, fmt.Errorf("collector: create result_bytes instrument: %w", err)
	}
	return out, nil
}

func (i otelInstruments) recordAPIRequest(ctx context.Context, operation, statusClass string) {
	i.apiRequests.Add(recordContext(ctx), 1, otelmetric.WithAttributes(
		attribute.String("operation", boundedLabelValue(operation, "unknown")),
		attribute.String("status_class", boundedLabelValue(statusClass, "other")),
	))
}

func (i otelInstruments) recordClaim(ctx context.Context, state, failureClass string, summary Summary) {
	ctx = recordContext(ctx)
	i.claimsTotal.Add(ctx, 1, otelmetric.WithAttributes(
		attribute.String("state", boundedLabelValue(state, "unknown")),
		attribute.String("failure_class", boundedLabelValue(failureClass, "none")),
	))
	i.claimDuration.Record(ctx, float64(summary.DurationMS)/1000.0)
	for kind, count := range summary.FactsByKind {
		if count <= 0 {
			continue
		}
		i.factsEmitted.Add(ctx, int64(count), otelmetric.WithAttributes(
			attribute.String("kind", boundedLabelValue(kind, "unknown")),
		))
	}
	if summary.PagesFetched > 0 {
		i.pagesFetched.Add(ctx, int64(summary.PagesFetched))
	}
	if summary.WarningCount > 0 {
		i.warningsTotal.Add(ctx, int64(summary.WarningCount))
	}
	if summary.Redactions > 0 {
		i.redactionsTotal.Add(ctx, int64(summary.Redactions))
	}
	if summary.DeadlineSkips > 0 {
		i.deadlineSkips.Add(ctx, int64(summary.DeadlineSkips))
	}
	i.resultBytesTotal.Record(ctx, int64(summary.ResultBytes))
}

func recordContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// boundedLabelValue maps a candidate label value onto the bounded token
// charset the SDK Telemetry validator accepts ([a-z0-9_.-], at most 64
// bytes). Anything else records as fallback, so a hostile or unexpected
// value can never inject a new high-cardinality (or leaky) series label.
func boundedLabelValue(value, fallback string) string {
	if value == "" || len(value) > 64 {
		return fallback
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return fallback
	}
	return value
}
