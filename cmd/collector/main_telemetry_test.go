// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	collector "github.com/eshu-hq/eshu-collector-pagerduty"
)

const telemetryTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// decodeStdoutResult proves stdout carries exactly one JSON document: one
// collector.Result and nothing else (no log lines, no trailing values).
func decodeStdoutResult(t *testing.T, stdout *bytes.Buffer) sdk.Result {
	t.Helper()
	var result sdk.Result
	decoder := json.NewDecoder(stdout)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		t.Fatalf("decode stdout result: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		t.Fatal("stdout carries a second JSON value; want pure single Result")
	}
	return result
}

func assertLiveTelemetry(t *testing.T, result sdk.Result) {
	t.Helper()
	if result.Telemetry == nil {
		t.Fatal("Result.Telemetry = nil, want live OTEL deltas")
	}
	if err := result.Telemetry.Validate(); err != nil {
		t.Fatalf("Result.Telemetry fails SDK validation: %v", err)
	}
	names := map[string]bool{}
	for _, c := range result.Telemetry.Counters {
		names[c.Name] = true
	}
	for _, h := range result.Telemetry.Histograms {
		names[h.Name] = true
	}
	for _, suffix := range []string{"claims_total", "api_requests_total", "facts_emitted_total", "claim_duration_seconds", "result_bytes"} {
		if !names[collector.MetricsPrefix+suffix] {
			t.Errorf("Result.Telemetry missing %s%s (have %v)", collector.MetricsPrefix, suffix, names)
		}
	}
}

func assertCanonicalStderr(t *testing.T, stderr string, wantTraceID string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) == 0 {
		t.Fatal("stderr empty, want canonical JSON log lines")
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("stderr line is not canonical JSON %q: %v", line, err)
		}
		if entry["service_name"] != "eshu-collector-pagerduty" {
			t.Fatalf("stderr entry service_name = %v, want eshu-collector-pagerduty (%s)", entry["service_name"], line)
		}
		if wantTraceID != "" && entry["trace_id"] != wantTraceID {
			t.Fatalf("stderr entry trace_id = %v, want %s (%s)", entry["trace_id"], wantTraceID, line)
		}
	}
}

// TestRunEmitsLiveTelemetryAndPureStdout proves the BootstrapCollector path:
// stdout is exactly one JSON Result carrying live Result.Telemetry, stderr is
// canonical JSON only, and the request traceparent is the log trace_id.
func TestRunEmitsLiveTelemetryAndPureStdout(t *testing.T) {
	t.Parallel()

	server := pagerDutyStub(t)
	var req collector.Request
	if err := json.Unmarshal(requestJSON(t, server.URL), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	req.TraceContext = &sdk.TraceContext{Traceparent: telemetryTraceparent}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"--sdk-stdio"}, bytes.NewReader(encoded), &stdout, &stderr, testDeps())
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	result := decodeStdoutResult(t, &stdout)
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", result.State)
	}
	assertLiveTelemetry(t, result)
	assertCanonicalStderr(t, stderr.String(), "4bf92f3577b34da6a3ce929d0e0e4736")
	if strings.Contains(stderr.String(), tokenValue) || strings.Contains(stderr.String(), server.URL) {
		t.Fatalf("stderr leaks token or URL: %s", stderr.String())
	}
}

// TestRunExtractsTraceContextFromEnv proves the TRACEPARENT/TRACESTATE
// environment fallback (via the injectable getenv) when the request carries
// no trace_context.
func TestRunExtractsTraceContextFromEnv(t *testing.T) {
	t.Parallel()

	server := pagerDutyStub(t)
	d := testDeps()
	baseGetenv := d.getenv
	d.getenv = func(key string) string {
		switch key {
		case "TRACEPARENT":
			return telemetryTraceparent
		case "TRACESTATE":
			return "eshu=1"
		}
		return baseGetenv(key)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), nil, bytes.NewReader(requestJSON(t, server.URL)), &stdout, &stderr, d)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	result := decodeStdoutResult(t, &stdout)
	assertLiveTelemetry(t, result)
	assertCanonicalStderr(t, stderr.String(), "4bf92f3577b34da6a3ce929d0e0e4736")
}
