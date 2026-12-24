// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/pagerduty"
)

// TestRequestExampleIsAValidSDKRequest proves request.example.json stays in
// step with the wire protocol, manifest contract, config parser, and handler:
// it decodes cleanly, carries a far-future claim deadline so local smoke runs
// never expire, fails closed on a missing token without network calls, and
// produces a complete Result when replayed against an in-memory fixture doer.
func TestRequestExampleIsAValidSDKRequest(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("request.example.json")
	if err != nil {
		t.Fatalf("os.ReadFile(request.example.json) error = %v", err)
	}
	req, err := DecodeRequest(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("DecodeRequest(request.example.json) error = %v", err)
	}
	if req.Claim.ComponentID != ComponentID {
		t.Errorf("claim.component_id = %q, want %q", req.Claim.ComponentID, ComponentID)
	}
	if req.Claim.CollectorKind != CollectorKind {
		t.Errorf("claim.collector_kind = %q, want %q", req.Claim.CollectorKind, CollectorKind)
	}
	if req.Claim.SourceSystem != SourceSystem {
		t.Errorf("claim.source_system = %q, want %q", req.Claim.SourceSystem, SourceSystem)
	}
	if req.Claim.Scope.Kind != ScopeKind {
		t.Errorf("claim.scope.kind = %q, want %q", req.Claim.Scope.Kind, ScopeKind)
	}
	wantDeadline := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	if !req.Claim.Deadline.Equal(wantDeadline) {
		t.Errorf("claim.deadline = %s, want %s", req.Claim.Deadline.Format(time.RFC3339), wantDeadline.Format(time.RFC3339))
	}
	if !reflect.DeepEqual(req.Contract, Contract()) {
		t.Errorf("request.example.json contract drifted from Contract()")
	}

	cfg, err := ParseConfig(req.Config, envWith(map[string]string{"ESHU_PAGERDUTY_API_TOKEN": "synthetic-token"}))
	if err != nil {
		t.Fatalf("ParseConfig(request.example.json) error = %v", err)
	}
	if cfg.Target.ScopeID != req.Claim.Scope.ID {
		t.Errorf("config.scope_id = %q, claim.scope.id = %q, want them equal", cfg.Target.ScopeID, req.Claim.Scope.ID)
	}

	fixture := newFixtureHandler(t, "basic")

	// Without ESHU_PAGERDUTY_API_TOKEN set, the handler fails closed with
	// credential_missing before any network traffic.
	noTokenResult, noTokenSummary := Handler{
		Getenv:     func(string) string { return "" },
		Now:        testObservedAt,
		HTTPClient: fixture,
	}.Handle(context.Background(), req)
	if noTokenResult.State != sdk.ResultTerminal {
		t.Fatalf("missing-token state = %q, want %q", noTokenResult.State, sdk.ResultTerminal)
	}
	if noTokenSummary.FailureClass != FailureClassCredentialMissing {
		t.Fatalf("missing-token failure_class = %q, want %q", noTokenSummary.FailureClass, FailureClassCredentialMissing)
	}
	if !reflect.DeepEqual(noTokenResult.Claim, req.Claim) {
		t.Errorf("missing-token result claim drifted from request claim")
	}
	if got := len(fixture.recorded()); got != 0 {
		t.Fatalf("missing-token run issued %d provider requests, want 0", got)
	}

	// Replayed in memory against the basic fixture with a resolved token and
	// zero TCP listeners, the example request completes and emits incident
	// evidence carrying the expected Authorization header.
	result, summary := Handler{
		Getenv:     envWith(map[string]string{"ESHU_PAGERDUTY_API_TOKEN": testTokenValue}),
		Now:        testObservedAt,
		HTTPClient: fixture,
	}.Handle(context.Background(), req)
	if result.State != sdk.ResultComplete {
		t.Fatalf("in-memory fixture state = %q (failure_class=%q), want %q", result.State, summary.FailureClass, sdk.ResultComplete)
	}
	if len(result.Facts) == 0 {
		t.Fatal("in-memory fixture emitted 0 facts, want non-empty incident evidence")
	}
	if len(factsByKind(result)[pagerduty.FactKindIncidentRecord]) == 0 {
		t.Fatalf("in-memory fixture emitted 0 %s facts, want non-empty incident facts", pagerduty.FactKindIncidentRecord)
	}
	requests := fixture.recorded()
	if len(requests) == 0 {
		t.Fatal("in-memory fixture saw 0 requests, want provider traffic")
	}
	wantAuth := "Token token=" + testTokenValue
	for _, recorded := range requests {
		if recorded.Authorization != wantAuth {
			t.Errorf("request %s Authorization = %q, want %q", recorded.Path, recorded.Authorization, wantAuth)
		}
	}
}
