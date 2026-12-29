// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"gopkg.in/yaml.v3"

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

// TestRunCanceledContextStillExportsTelemetry proves a claim canceled
// mid-request still exports live Result.Telemetry: CollectTelemetry runs on
// a context without cancellation, so the canceled claim's own claims_total
// delta (state=retryable, failure_class=canceled) reaches the host instead
// of being dropped with the canceled context.
func TestRunCanceledContextStillExportsTelemetry(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	var stdout, stderr bytes.Buffer
	code := run(ctx, nil, bytes.NewReader(requestJSON(t, server.URL)), &stdout, &stderr, testDeps())
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	result := decodeStdoutResult(t, &stdout)
	if result.State != sdk.ResultRetryable || len(result.Statuses) == 0 ||
		result.Statuses[0].FailureClass != collector.FailureClassCanceled {
		t.Fatalf("result = state %q statuses %+v, want retryable canceled", result.State, result.Statuses)
	}
	if result.Telemetry == nil {
		t.Fatal("Result.Telemetry = nil after cancellation, want live OTEL deltas")
	}
	if err := result.Telemetry.Validate(); err != nil {
		t.Fatalf("Result.Telemetry fails SDK validation: %v", err)
	}
	found := false
	for _, c := range result.Telemetry.Counters {
		if c.Name == collector.MetricsPrefix+"claims_total" &&
			c.Labels["state"] == string(sdk.ResultRetryable) &&
			c.Labels["failure_class"] == collector.FailureClassCanceled && c.Value >= 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("Result.Telemetry missing claims_total{state=\"retryable\",failure_class=\"canceled\"}: %+v", result.Telemetry.Counters)
	}
}

// TestRunOmitsTelemetryWhenItExceedsMaxResultBytes proves max_result_bytes
// is enforced after Result.Telemetry attaches: at a budget the bare facts
// fit but facts-plus-telemetry do not, telemetry is omitted with a warning
// and the factual result still goes out within budget.
func TestRunOmitsTelemetryWhenItExceedsMaxResultBytes(t *testing.T) {
	t.Parallel()

	server := pagerDutyStub(t)

	// First run at the default budget measures the boundary.
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), nil, bytes.NewReader(requestJSON(t, server.URL)), &stdout, &stderr, testDeps()); code != 0 {
		t.Fatalf("measuring run exit = %d, stderr = %s", code, stderr.String())
	}
	measured := decodeStdoutResult(t, &stdout)
	assertLiveTelemetry(t, measured)
	fullBytes, err := json.Marshal(measured)
	if err != nil {
		t.Fatalf("marshal measured result: %v", err)
	}
	bare := measured
	bare.Telemetry = nil
	bareBytes, err := json.Marshal(bare)
	if err != nil {
		t.Fatalf("marshal bare result: %v", err)
	}
	// A small slack over the bare size tolerates encoding jitter while
	// staying well under the with-telemetry size.
	maxResultBytes := len(bareBytes) + 16
	if maxResultBytes >= len(fullBytes) {
		t.Fatalf("boundary %d not below with-telemetry size %d (bare %d)", maxResultBytes, len(fullBytes), len(bareBytes))
	}

	var req collector.Request
	if err := json.Unmarshal(requestJSON(t, server.URL), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	req.Config["max_result_bytes"] = maxResultBytes
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), nil, bytes.NewReader(encoded), &stdout, &stderr, testDeps()); code != 0 {
		t.Fatalf("boundary run exit = %d, stderr = %s", code, stderr.String())
	}
	if stdout.Len() > maxResultBytes+1 { // +1 for the encoder newline
		t.Fatalf("stdout = %d bytes, want <= max_result_bytes %d (+newline)", stdout.Len(), maxResultBytes)
	}
	result := decodeStdoutResult(t, &stdout)
	if result.State != sdk.ResultComplete || len(result.Facts) != 1 {
		t.Fatalf("result = state %q facts %d, want complete with facts surviving", result.State, len(result.Facts))
	}
	if result.Telemetry != nil {
		t.Fatal("Result.Telemetry attached past max_result_bytes, want omitted")
	}
	if !strings.Contains(stderr.String(), "telemetry omitted") {
		t.Fatalf("stderr missing telemetry-omitted warning: %s", stderr.String())
	}
	if strings.Contains(stderr.String(), tokenValue) || strings.Contains(stderr.String(), server.URL) {
		t.Fatalf("stderr leaks token or URL: %s", stderr.String())
	}
}

// TestServiceVersionMatchesManifest pins the OTEL service.version to
// manifest.yaml metadata.version so the two cannot drift apart.
func TestServiceVersionMatchesManifest(t *testing.T) {
	t.Parallel()

	var manifest struct {
		Metadata struct {
			Version string `yaml:"version"`
		} `yaml:"metadata"`
	}
	if err := yaml.Unmarshal(collector.ManifestYAML(), &manifest); err != nil {
		t.Fatalf("unmarshal embedded manifest: %v", err)
	}
	if manifest.Metadata.Version == "" || serviceVersion != manifest.Metadata.Version {
		t.Fatalf("serviceVersion = %q, manifest metadata.version = %q", serviceVersion, manifest.Metadata.Version)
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

// TestRunExtractsTraceContextFromEnvWhenTraceparentBlank proves a request
// that carries a trace_context with a blank traceparent still falls back to
// the TRACEPARENT environment value instead of losing the host trace.
func TestRunExtractsTraceContextFromEnvWhenTraceparentBlank(t *testing.T) {
	t.Parallel()

	server := pagerDutyStub(t)
	d := testDeps()
	baseGetenv := d.getenv
	d.getenv = func(key string) string {
		if key == "TRACEPARENT" {
			return telemetryTraceparent
		}
		return baseGetenv(key)
	}

	var req collector.Request
	if err := json.Unmarshal(requestJSON(t, server.URL), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	req.TraceContext = &sdk.TraceContext{Traceparent: "  "}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), nil, bytes.NewReader(encoded), &stdout, &stderr, d)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	result := decodeStdoutResult(t, &stdout)
	assertLiveTelemetry(t, result)
	assertCanonicalStderr(t, stderr.String(), "4bf92f3577b34da6a3ce929d0e0e4736")
}
