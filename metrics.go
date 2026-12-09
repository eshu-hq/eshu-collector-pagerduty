// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Metrics records bounded Prometheus-compatible telemetry counters and gauges
// under the manifest-declared MetricsPrefix ("eshu_dp_pagerduty_collector_").
// It uses only the standard library so the standalone collector keeps its
// SDK-only dependency boundary.
type Metrics struct {
	mu               sync.Mutex
	claimsByOutcome  map[string]float64
	factsByKind      map[string]float64
	apiByOpAndStatus map[string]float64
	pagesFetched     float64
	warningsTotal    float64
	redactionsTotal  float64
	deadlineSkips    float64
	resultBytes      float64
	claimDurationSec float64
}

// NewMetrics returns an empty goroutine-safe Metrics recorder.
func NewMetrics() *Metrics {
	return &Metrics{
		claimsByOutcome:  map[string]float64{},
		factsByKind:      map[string]float64{},
		apiByOpAndStatus: map[string]float64{},
	}
}

// ObserveAPIRequest records one outbound PagerDuty REST API call using only
// bounded operation tokens and HTTP status classes (never URLs or secrets).
func (m *Metrics) ObserveAPIRequest(operation string, statusCode int) {
	if m == nil {
		return
	}
	op := strings.TrimSpace(operation)
	if op == "" {
		op = "unknown"
	}
	statusClass := statusCodeClass(statusCode)
	key := op + "\x00" + statusClass
	m.mu.Lock()
	m.apiByOpAndStatus[key]++
	m.mu.Unlock()
}

// ObserveClaim records bounded claim-level counters and gauges from one Handle
// summary.
func (m *Metrics) ObserveClaim(summary Summary) {
	if m == nil {
		return
	}
	state := string(summary.State)
	if state == "" {
		state = "unknown"
	}
	failureClass := summary.FailureClass
	if failureClass == "" {
		failureClass = "none"
	}
	outcomeKey := state + "\x00" + failureClass

	m.mu.Lock()
	defer m.mu.Unlock()
	m.claimsByOutcome[outcomeKey]++
	for kind, count := range summary.FactsByKind {
		m.factsByKind[kind] += float64(count)
	}
	m.pagesFetched += float64(summary.PagesFetched)
	m.warningsTotal += float64(summary.WarningCount)
	m.redactionsTotal += float64(summary.Redactions)
	m.deadlineSkips += float64(summary.DeadlineSkips)
	m.resultBytes = float64(summary.ResultBytes)
	m.claimDurationSec = float64(summary.DurationMS) / 1000.0
}

// Snapshot returns a flat map of manifest-prefixed metric names to values,
// safe for structured stderr telemetry.
func (m *Metrics) Snapshot() map[string]float64 {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var claimsTotal, factsTotal, apiTotal float64
	for _, v := range m.claimsByOutcome {
		claimsTotal += v
	}
	for _, v := range m.factsByKind {
		factsTotal += v
	}
	for _, v := range m.apiByOpAndStatus {
		apiTotal += v
	}
	return map[string]float64{
		MetricsPrefix + "claims_total":           claimsTotal,
		MetricsPrefix + "claim_duration_seconds": m.claimDurationSec,
		MetricsPrefix + "facts_emitted_total":    factsTotal,
		MetricsPrefix + "api_requests_total":     apiTotal,
		MetricsPrefix + "pages_fetched_total":    m.pagesFetched,
		MetricsPrefix + "warnings_total":         m.warningsTotal,
		MetricsPrefix + "redactions_total":       m.redactionsTotal,
		MetricsPrefix + "deadline_skips_total":   m.deadlineSkips,
		MetricsPrefix + "result_bytes":           m.resultBytes,
	}
}

// FormatPrometheus renders all recorded metrics in deterministic Prometheus
// text exposition format under MetricsPrefix.
func (m *Metrics) FormatPrometheus() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var sb strings.Builder
	writeMetricHeader(&sb, MetricsPrefix+"claims_total", "counter", "PagerDuty collector claims handled by state and failure class.")
	for _, key := range sortedKeys(m.claimsByOutcome) {
		state, class, _ := strings.Cut(key, "\x00")
		fmt.Fprintf(&sb, "%sclaims_total{state=%q,failure_class=%q} %g\n", MetricsPrefix, state, class, m.claimsByOutcome[key])
	}

	writeMetricHeader(&sb, MetricsPrefix+"claim_duration_seconds", "gauge", "Duration of the last handled PagerDuty claim in seconds.")
	fmt.Fprintf(&sb, "%sclaim_duration_seconds %g\n", MetricsPrefix, m.claimDurationSec)

	writeMetricHeader(&sb, MetricsPrefix+"facts_emitted_total", "counter", "PagerDuty facts emitted by fact kind.")
	for _, kind := range sortedKeys(m.factsByKind) {
		fmt.Fprintf(&sb, "%sfacts_emitted_total{kind=%q} %g\n", MetricsPrefix, kind, m.factsByKind[kind])
	}

	writeMetricHeader(&sb, MetricsPrefix+"api_requests_total", "counter", "Outbound PagerDuty REST API requests by operation and status class.")
	for _, key := range sortedKeys(m.apiByOpAndStatus) {
		op, statusClass, _ := strings.Cut(key, "\x00")
		fmt.Fprintf(&sb, "%sapi_requests_total{operation=%q,status_class=%q} %g\n", MetricsPrefix, op, statusClass, m.apiByOpAndStatus[key])
	}

	writeMetricHeader(&sb, MetricsPrefix+"pages_fetched_total", "counter", "PagerDuty REST API pages fetched.")
	fmt.Fprintf(&sb, "%spages_fetched_total %g\n", MetricsPrefix, m.pagesFetched)

	writeMetricHeader(&sb, MetricsPrefix+"warnings_total", "counter", "PagerDuty coverage warnings emitted.")
	fmt.Fprintf(&sb, "%swarnings_total %g\n", MetricsPrefix, m.warningsTotal)

	writeMetricHeader(&sb, MetricsPrefix+"redactions_total", "counter", "PagerDuty integration/routing key redactions applied.")
	fmt.Fprintf(&sb, "%sredactions_total %g\n", MetricsPrefix, m.redactionsTotal)

	writeMetricHeader(&sb, MetricsPrefix+"deadline_skips_total", "counter", "PagerDuty incidents skipped by the 80% fan-out deadline cutoff.")
	fmt.Fprintf(&sb, "%sdeadline_skips_total %g\n", MetricsPrefix, m.deadlineSkips)

	writeMetricHeader(&sb, MetricsPrefix+"result_bytes", "gauge", "Encoded byte size of the last handled claim result.")
	fmt.Fprintf(&sb, "%sresult_bytes %g\n", MetricsPrefix, m.resultBytes)

	return sb.String()
}

func writeMetricHeader(sb *strings.Builder, name, metricType, help string) {
	fmt.Fprintf(sb, "# HELP %s %s\n", name, help)
	fmt.Fprintf(sb, "# TYPE %s %s\n", name, metricType)
}

func sortedKeys(values map[string]float64) []string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func statusCodeClass(code int) string {
	switch {
	case code <= 0:
		return "transport_error"
	case code >= 200 && code < 300:
		return "2xx"
	case code == 429:
		return "429"
	case code >= 400 && code < 500:
		return "4xx"
	case code >= 500:
		return "5xx"
	default:
		return "other"
	}
}
