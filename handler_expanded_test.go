// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/pagerduty"
)

// TestHandleAllowedServiceIDsTriggersServiceReadsWithoutFlag proves naming
// allowed_service_ids enables per-service config reads even when
// config_validation_enabled is omitted/false, matching docs/reference/configuration.md.
func TestHandleAllowedServiceIDsTriggersServiceReadsWithoutFlag(t *testing.T) {
	t.Parallel()

	result, summary, server := runFixture(t, "allowed-services", map[string]any{
		"allowed_service_ids": []string{"PSVC1"},
	})
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (class %q), want complete", result.State, summary.FailureClass)
	}
	grouped := factsByKind(result)
	if len(grouped[pagerduty.FactKindObservedService]) != 1 || len(grouped[pagerduty.FactKindCanonicalObservedService]) != 1 {
		t.Fatalf("observed service facts = legacy %d canonical %d, want 1 each",
			len(grouped[pagerduty.FactKindObservedService]), len(grouped[pagerduty.FactKindCanonicalObservedService]))
	}
	if len(grouped[pagerduty.FactKindObservedIntegration]) != 1 || len(grouped[pagerduty.FactKindCanonicalObservedIntegration]) != 1 {
		t.Fatalf("observed integration facts = legacy %d canonical %d, want 1 each",
			len(grouped[pagerduty.FactKindObservedIntegration]), len(grouped[pagerduty.FactKindCanonicalObservedIntegration]))
	}
	for _, req := range server.recorded() {
		if req.Path == "/services" {
			t.Fatal("allowlist read must not call GET /services")
		}
	}
}

// TestHandleActiveOpenIncidentsQueriedAlongsideLookbackWindow proves long-running
// open incidents outside the creation lookback window are fetched via
// statuses[]=triggered&statuses[]=acknowledged and deduplicated with windowed hits.
func TestHandleActiveOpenIncidentsQueriedAlongsideLookbackWindow(t *testing.T) {
	t.Parallel()

	var sawWindowed, sawActive bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/incidents":
			statuses := r.URL.Query()["statuses[]"]
			if len(statuses) > 0 {
				sawActive = true
				_, _ = w.Write([]byte(`{"more":false,"incidents":[
					{"id":"PINC_WINDOW","incident_number":1,"title":"In both","status":"acknowledged","urgency":"high","service":{"id":"PSVC1","summary":"checkout-api"},"created_at":"2026-10-20T10:00:00Z","updated_at":"2026-10-20T11:55:00Z"},
					{"id":"PINC_OLD_OPEN","incident_number":2,"title":"Long running open","status":"triggered","urgency":"high","service":{"id":"PSVC1","summary":"checkout-api"},"created_at":"2026-10-01T00:00:00Z","updated_at":"2026-10-20T11:50:00Z"}
				]}`))
				return
			}
			sawWindowed = true
			_, _ = w.Write([]byte(`{"more":false,"incidents":[
				{"id":"PINC_WINDOW","incident_number":1,"title":"In both","status":"triggered","urgency":"high","service":{"id":"PSVC1","summary":"checkout-api"},"created_at":"2026-10-20T10:00:00Z","updated_at":"2026-10-20T10:00:00Z"}
			]}`))
		case "/incidents/PINC_WINDOW/log_entries", "/incidents/PINC_OLD_OPEN/log_entries":
			_, _ = w.Write([]byte(`{"more":false,"log_entries":[]}`))
		case "/incidents/PINC_WINDOW/related_change_events", "/incidents/PINC_OLD_OPEN/related_change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		case "/incidents/PINC_WINDOW/alerts", "/incidents/PINC_OLD_OPEN/alerts":
			_, _ = w.Write([]byte(`{"more":false,"alerts":[]}`))
		case "/change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	result, summary := testHandler(server.Client()).Handle(context.Background(), testRequest(testConfig(server.URL, nil)))
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (class %q), want complete", result.State, summary.FailureClass)
	}
	if !sawWindowed || !sawActive {
		t.Fatalf("sawWindowed=%t sawActive=%t, want both true", sawWindowed, sawActive)
	}
	incidents := factsByKind(result)[pagerduty.FactKindIncidentRecord]
	if len(incidents) != 2 {
		t.Fatalf("incident facts = %d, want 2 deduplicated incidents", len(incidents))
	}
	byID := map[string]sdk.Fact{}
	for _, fact := range incidents {
		byID[fact.SourceRef.RecordID] = fact
	}
	if byID["PINC_OLD_OPEN"].Payload["title"] != "Long running open" {
		t.Errorf("missing long-running open incident: %+v", byID)
	}
	if byID["PINC_WINDOW"].Payload["status"] != "acknowledged" {
		t.Errorf("deduped incident status = %v, want fresher status acknowledged", byID["PINC_WINDOW"].Payload["status"])
	}
}

// TestHandlePreservesPartialIncidentsWhenDeadlineExpiresBeforeConfig proves
// the handler.go:151-156 fix: when incident fan-out hits the 80% deadline
// budget (or ctx expires during fan-out), partial incident results and
// per-incident skip warnings are preserved instead of discarding everything
// with claim_deadline_exceeded during CollectConfigEvidence.
func TestHandlePreservesPartialIncidentsWhenDeadlineExpiresBeforeConfig(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/incidents":
			if len(r.URL.Query()["statuses[]"]) > 0 {
				_, _ = w.Write([]byte(`{"more":false,"incidents":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"more":false,"incidents":[
				{"id":"PINC1","incident_number":1,"title":"one","status":"resolved","service":{"id":"PSVC1","summary":"svc"},"created_at":"2026-10-20T10:00:00Z"},
				{"id":"PINC2","incident_number":2,"title":"two","status":"resolved","service":{"id":"PSVC1","summary":"svc"},"created_at":"2026-10-20T10:05:00Z"},
				{"id":"PINC3","incident_number":3,"title":"three","status":"resolved","service":{"id":"PSVC1","summary":"svc"},"created_at":"2026-10-20T10:10:00Z"}
			]}`))
		case strings.HasPrefix(r.URL.Path, "/incidents/PINC1/"):
			_, _ = w.Write([]byte(`{"more":false,"log_entries":[],"change_events":[],"alerts":[]}`))
		case strings.HasPrefix(r.URL.Path, "/incidents/PINC2/"), strings.HasPrefix(r.URL.Path, "/incidents/PINC3/"):
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		case r.URL.Path == "/change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	req := testRequest(testConfig(server.URL, map[string]any{"config_validation_enabled": true}))
	req.Claim.Deadline = testObservedAt().Add(250 * time.Millisecond)

	result, summary := testHandler(server.Client()).Handle(context.Background(), req)
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q (class %q), want partial (must not discard partial incident sweep)", result.State, summary.FailureClass)
	}
	incidents := factsByKind(result)[pagerduty.FactKindIncidentRecord]
	if len(incidents) != 3 {
		t.Fatalf("incident facts = %d, want 3 preserved incidents", len(incidents))
	}
	warnings := warningReasons(result)
	hasPerIncidentSkip := false
	for _, w := range warnings {
		if strings.HasPrefix(w, "incident/PINC") && strings.HasSuffix(w, "/deadline_budget") {
			hasPerIncidentSkip = true
			break
		}
	}
	if !hasPerIncidentSkip {
		t.Fatalf("warnings = %v, want per-incident deadline_budget skip warning", warnings)
	}
}

// TestHandleReturnsPartialWhenDeadlineExpiresDuringStandaloneChanges is the
// P1-2 end-to-end regression test: deadline expiry during /change_events must
// return ResultPartial with a change_event//deadline_budget warning, never
// false ResultComplete.
func TestHandleReturnsPartialWhenDeadlineExpiresDuringStandaloneChanges(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/incidents":
			_, _ = w.Write([]byte(`{"more":false,"incidents":[]}`))
		case "/change_events":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	req := testRequest(testConfig(server.URL, nil))
	req.Claim.Deadline = testObservedAt().Add(200 * time.Millisecond)

	result, summary := testHandler(server.Client()).Handle(context.Background(), req)
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q (class %q), want partial (must not report complete when /change_events timed out)", result.State, summary.FailureClass)
	}
	if !summary.Truncated {
		t.Fatal("summary.Truncated = false, want true")
	}
	warnings := warningReasons(result)
	found := false
	for _, w := range warnings {
		if w == "change_event//deadline_budget" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want change_event//deadline_budget", warnings)
	}
}
