// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func TestMetricsObserveAndFormatPrometheus(t *testing.T) {
	t.Parallel()

	// Nil receiver must be safe.
	var nilMetrics *Metrics
	nilMetrics.ObserveAPIRequest("list_incidents", 200)
	nilMetrics.ObserveClaim(Summary{})
	if nilMetrics.Snapshot() != nil || nilMetrics.FormatPrometheus() != "" {
		t.Fatal("nil Metrics should return empty snapshot/prometheus output")
	}

	m := NewMetrics()
	m.ObserveAPIRequest("list_incidents", 200)
	m.ObserveAPIRequest("list_services", 403)
	m.ObserveAPIRequest("list_log_entries", 429)
	m.ObserveAPIRequest("list_teams", 500)
	m.ObserveAPIRequest("", 0)
	m.ObserveAPIRequest("redirect", 302)
	m.ObserveClaim(Summary{
		State:         sdk.ResultComplete,
		FactsByKind:   map[string]int{"incident.record": 2, "incident.alert": 1},
		PagesFetched:  5,
		WarningCount:  1,
		Redactions:    2,
		DeadlineSkips: 1,
		ResultBytes:   4096,
		DurationMS:    250,
	})
	m.ObserveClaim(Summary{FailureClass: "auth_denied"})

	snap := m.Snapshot()
	for name := range snap {
		if !strings.HasPrefix(name, MetricsPrefix) {
			t.Errorf("metric %q missing manifest prefix %q", name, MetricsPrefix)
		}
	}
	if snap[MetricsPrefix+"claims_total"] != 2 {
		t.Errorf("claims_total = %v, want 2", snap[MetricsPrefix+"claims_total"])
	}
	if snap[MetricsPrefix+"api_requests_total"] != 6 {
		t.Errorf("api_requests_total = %v, want 6", snap[MetricsPrefix+"api_requests_total"])
	}
	if snap[MetricsPrefix+"facts_emitted_total"] != 3 {
		t.Errorf("facts_emitted_total = %v, want 3", snap[MetricsPrefix+"facts_emitted_total"])
	}

	prom := m.FormatPrometheus()
	for _, want := range []string{
		"# HELP eshu_dp_pagerduty_collector_claims_total",
		`eshu_dp_pagerduty_collector_claims_total{state="complete",failure_class="none"} 1`,
		`eshu_dp_pagerduty_collector_claims_total{state="unknown",failure_class="auth_denied"} 1`,
		`eshu_dp_pagerduty_collector_facts_emitted_total{kind="incident.alert"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="list_incidents",status_class="2xx"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="list_log_entries",status_class="429"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="list_services",status_class="4xx"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="list_teams",status_class="5xx"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="unknown",status_class="transport_error"} 1`,
		`eshu_dp_pagerduty_collector_api_requests_total{operation="redirect",status_class="other"} 1`,
		"eshu_dp_pagerduty_collector_deadline_skips_total 1",
		"eshu_dp_pagerduty_collector_redactions_total 2",
	} {
		if !strings.Contains(prom, want) {
			t.Errorf("FormatPrometheus() missing %q\ngot:\n%s", want, prom)
		}
	}
}

func TestHandlerPopulatesDeclaredMetricsWithoutLeakingSecrets(t *testing.T) {
	t.Parallel()

	server := newFixtureServer(t, "basic")
	m := NewMetrics()
	handler := testHandler(server.Client())
	handler.Metrics = m

	result, summary := handler.Handle(context.Background(), testRequest(testConfig(server.URL, map[string]any{"config_validation_enabled": true})))
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", result.State)
	}
	if summary.Metrics[MetricsPrefix+"claims_total"] != 1 {
		t.Fatalf("summary.Metrics = %+v, want claims_total=1", summary.Metrics)
	}
	if summary.Metrics[MetricsPrefix+"api_requests_total"] < 10 {
		t.Fatalf("api_requests_total = %v, want >= 10", summary.Metrics[MetricsPrefix+"api_requests_total"])
	}
	prom := m.FormatPrometheus()
	for _, secret := range []string{testTokenValue, server.URL, "SYNTHETIC-INTEGRATION-KEY-0001", "SYNTHETIC-ROUTING-KEY-0002"} {
		if strings.Contains(prom, secret) {
			t.Fatalf("FormatPrometheus() leaked secret %q", secret)
		}
	}
}
