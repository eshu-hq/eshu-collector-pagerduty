// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

const testTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// TestBootstrapExtractsTraceContextFromRequest proves the W3C traceparent on
// req.TraceContext becomes the active span context.
func TestBootstrapExtractsTraceContextFromRequest(t *testing.T) {
	// Not parallel: BootstrapCollector reads TRACEPARENT/TRACESTATE from the
	// process environment as a fallback.
	t.Setenv("TRACEPARENT", "")
	t.Setenv("TRACESTATE", "")

	var logBuf bytes.Buffer
	ctx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
		ServiceName:            "eshu-collector-pagerduty",
		LogWriter:              &logBuf,
		DisableGlobalProviders: true,
	}, sdk.Request{TraceContext: &sdk.TraceContext{Traceparent: testTraceparent, Tracestate: "eshu=1"}})
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	sc := trace.SpanContextFromContext(ctx)
	if got := sc.TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("extracted trace ID = %q, want request traceparent trace ID", got)
	}
	if !sc.IsRemote() {
		t.Fatal("extracted span context should be remote")
	}
}

// TestBootstrapExtractsTraceContextFromEnv proves the TRACEPARENT/TRACESTATE
// environment fallback when the request carries no trace_context.
func TestBootstrapExtractsTraceContextFromEnv(t *testing.T) {
	t.Setenv("TRACEPARENT", testTraceparent)
	t.Setenv("TRACESTATE", "eshu=1")

	var logBuf bytes.Buffer
	ctx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
		ServiceName:            "eshu-collector-pagerduty",
		LogWriter:              &logBuf,
		DisableGlobalProviders: true,
	}, sdk.Request{})
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	if got := trace.SpanContextFromContext(ctx).TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("env-extracted trace ID = %q, want TRACEPARENT trace ID", got)
	}
}

// TestMetricsBindMeterExportsAllNineSeries proves every
// eshu_dp_pagerduty_collector_* instrument is exported live through
// CollectTelemetry (sdk.Result.Telemetry) with bounded labels, while the
// legacy Snapshot/FormatPrometheus views stay intact.
func TestMetricsBindMeterExportsAllNineSeries(t *testing.T) {
	t.Parallel()

	var nilMetrics *Metrics
	if err := nilMetrics.BindMeter(nil); err == nil {
		t.Fatal("BindMeter(nil) on nil Metrics should error")
	}

	var logBuf bytes.Buffer
	ctx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
		ServiceName:            "eshu-collector-pagerduty",
		LogWriter:              &logBuf,
		DisableGlobalProviders: true,
	}, sdk.Request{})
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	m := NewMetrics()
	if err := m.BindMeter(nil); err == nil {
		t.Fatal("BindMeter(nil) should error")
	}
	meter := rt.Meter("eshu-collector-pagerduty")
	if err := m.BindMeter(meter); err != nil {
		t.Fatalf("BindMeter() error = %v", err)
	}
	// Rebinding the same meter is a no-op: the bound meter is tracked so
	// repeated per-claim binds do not recreate the nine instruments.
	if err := m.BindMeter(meter); err != nil {
		t.Fatalf("second BindMeter() error = %v", err)
	}

	// Concurrent recording exercises the race detector over both stores.
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.ObserveAPIRequest("list_incidents", 200)
			m.ObserveAPIRequest("list_services", 403)
			m.ObserveAPIRequest("weird operation with spaces", 500)
		}()
	}
	wg.Wait()

	m.ObserveClaim(Summary{
		State:         sdk.ResultComplete,
		FactsByKind:   map[string]int{"incident.record": 2, "incident.alert": 1, "incident_routing.observed_service": 3, "bogus.kind": 5},
		PagesFetched:  3,
		WarningCount:  1,
		Redactions:    2,
		DeadlineSkips: 1,
		ResultBytes:   4096,
		DurationMS:    250,
	})

	tel, err := rt.CollectTelemetry(ctx)
	if err != nil {
		t.Fatalf("CollectTelemetry() error = %v", err)
	}
	if tel == nil {
		t.Fatal("CollectTelemetry() = nil, want live deltas")
	}
	if err := tel.Validate(); err != nil {
		t.Fatalf("telemetry fails SDK validation: %v", err)
	}

	names := map[string]bool{}
	for _, c := range tel.Counters {
		names[c.Name] = true
		if !strings.HasPrefix(c.Name, MetricsPrefix) {
			t.Errorf("counter %q missing manifest prefix", c.Name)
		}
	}
	for _, h := range tel.Histograms {
		names[h.Name] = true
		if !strings.HasPrefix(h.Name, MetricsPrefix) {
			t.Errorf("histogram %q missing manifest prefix", h.Name)
		}
	}
	for _, suffix := range []string{
		"claims_total", "claim_duration_seconds", "facts_emitted_total",
		"api_requests_total", "pages_fetched_total", "warnings_total",
		"redactions_total", "deadline_skips_total", "result_bytes",
	} {
		if !names[MetricsPrefix+suffix] {
			t.Errorf("Result.Telemetry missing %s%s (have %v)", MetricsPrefix, suffix, names)
		}
	}

	// Bounded labels: the hostile operation string records as "unknown",
	// and a fact kind outside FactKinds() records as "unknown" too
	// (closed-set allowlists for state, status_class, and kind).
	sawCanonicalKind := false
	for _, c := range tel.Counters {
		if c.Name == MetricsPrefix+"api_requests_total" && c.Labels["operation"] != "list_incidents" &&
			c.Labels["operation"] != "list_services" && c.Labels["operation"] != "unknown" {
			t.Errorf("unbounded operation label %q", c.Labels["operation"])
		}
		if c.Name == MetricsPrefix+"facts_emitted_total" && c.Labels["kind"] == "incident_routing.observed_service" {
			sawCanonicalKind = true
		}
		if c.Labels["kind"] == "bogus.kind" {
			t.Errorf("non-manifest kind label leaked into telemetry: %+v", c)
		}
	}
	if !sawCanonicalKind {
		t.Error("Result.Telemetry facts_emitted_total missing canonical kind incident_routing.observed_service")
	}
	// Explicit histogram buckets span the documented ranges.
	for _, h := range tel.Histograms {
		switch h.Name {
		case MetricsPrefix + "claim_duration_seconds":
			if len(h.Bounds) == 0 || h.Bounds[0] != 0.01 || h.Bounds[len(h.Bounds)-1] != 300 {
				t.Errorf("claim_duration_seconds bounds = %v, want 0.01..300", h.Bounds)
			}
		case MetricsPrefix + "result_bytes":
			if len(h.Bounds) == 0 || h.Bounds[0] != 256 || h.Bounds[len(h.Bounds)-1] != 4194304 {
				t.Errorf("result_bytes bounds = %v, want 256..4194304", h.Bounds)
			}
		}
	}

	// Legacy views keep working when a meter is bound.
	if snap := m.Snapshot(); snap[MetricsPrefix+"claims_total"] != 1 || snap[MetricsPrefix+"api_requests_total"] != 48 {
		t.Errorf("legacy Snapshot = %+v, want claims_total=1 api_requests_total=48", snap)
	}
	if prom := m.FormatPrometheus(); !strings.Contains(prom, MetricsPrefix+"claims_total") {
		t.Errorf("legacy FormatPrometheus missing claims_total:\n%s", prom)
	}
}

// TestHandlerOTELSpansAreBounded proves Handle emits pagerduty.collect plus
// pagerduty.api spans with closed-set attributes only, that each api span
// brackets its HTTP exchange (non-zero duration, ordered inside the
// collect span), and that a failed provider call ends its api span with
// codes.Error.
func TestHandlerOTELSpansAreBounded(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	server := newFixtureServer(t, "basic")
	handler := testHandler(server.Client())
	handler.Tracer = provider.Tracer("eshu-collector-pagerduty")

	result, _ := handler.Handle(context.Background(), testRequest(testConfig(server.URL, nil)))
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", result.State)
	}

	spans := recorder.Ended()
	var collectSpan sdktrace.ReadOnlySpan
	var sawAPI bool
	for _, span := range spans {
		switch span.Name() {
		case "pagerduty.collect":
			collectSpan = span
		case "pagerduty.api":
			sawAPI = true
		default:
			t.Errorf("unexpected span name %q", span.Name())
		}
		for _, kv := range span.Attributes() {
			switch string(kv.Key) {
			case "collector_kind", "state", "failure_class", "fact_count", "operation", "status_class":
			default:
				t.Errorf("span %q carries unapproved attribute %q", span.Name(), kv.Key)
			}
		}
		attrs, err := json.Marshal(span.Attributes())
		if err != nil {
			t.Fatalf("marshal span attributes: %v", err)
		}
		if strings.Contains(string(attrs), testTokenValue) || strings.Contains(string(attrs), server.URL) {
			t.Errorf("span %q leaks token or URL: %s", span.Name(), attrs)
		}
	}
	if collectSpan == nil || !sawAPI {
		t.Fatalf("spans = collect %t api %t, want both", collectSpan != nil, sawAPI)
	}
	// The api spans bracket transport.DoJSON: positive duration and
	// ordered within the collect span (which also proves parentage).
	for _, span := range spans {
		if span.Name() != "pagerduty.api" {
			continue
		}
		if !span.EndTime().After(span.StartTime()) {
			t.Errorf("pagerduty.api span has zero duration: start %v end %v", span.StartTime(), span.EndTime())
		}
		if span.StartTime().Before(collectSpan.StartTime()) || span.EndTime().After(collectSpan.EndTime()) {
			t.Errorf("pagerduty.api span [%v,%v] not ordered inside collect [%v,%v]",
				span.StartTime(), span.EndTime(), collectSpan.StartTime(), collectSpan.EndTime())
		}
		if span.Parent().SpanID() != collectSpan.SpanContext().SpanID() {
			t.Errorf("pagerduty.api parent = %v, want collect span %v", span.Parent().SpanID(), collectSpan.SpanContext().SpanID())
		}
		if span.Status().Code != codes.Ok {
			t.Errorf("successful pagerduty.api status = %v, want Ok", span.Status().Code)
		}
	}

	// A failed provider call ends its api span Error with the bounded
	// status class as description, still with a real duration.
	failRecorder := tracetest.NewSpanRecorder()
	failProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(failRecorder))
	t.Cleanup(func() { _ = failProvider.Shutdown(context.Background()) })
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(failServer.Close)
	failHandler := testHandler(failServer.Client())
	failHandler.Tracer = failProvider.Tracer("eshu-collector-pagerduty")
	failResult, _ := failHandler.Handle(context.Background(), testRequest(testConfig(failServer.URL, nil)))
	if failResult.State != sdk.ResultTerminal {
		t.Fatalf("failure State = %q, want terminal", failResult.State)
	}
	sawErrorAPI := false
	for _, span := range failRecorder.Ended() {
		if span.Name() != "pagerduty.api" {
			continue
		}
		if !span.EndTime().After(span.StartTime()) {
			t.Errorf("failed pagerduty.api span has zero duration")
		}
		if span.Status().Code == codes.Error && span.Status().Description == "4xx" {
			sawErrorAPI = true
		}
	}
	if !sawErrorAPI {
		t.Fatalf("no pagerduty.api span with codes.Error/4xx after a 401; spans = %v", failRecorder.Ended())
	}
}
