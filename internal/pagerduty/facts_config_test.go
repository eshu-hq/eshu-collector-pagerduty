// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
)

// TestObservedServiceFactRichPayload proves a fully populated service emits
// plaintext structural metadata alongside the legacy name_fingerprint and marks
// redaction_state applied.
func TestObservedServiceFactRichPayload(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 9, 2, 8, 30, 0, 0, time.UTC)
	updated := time.Date(2026, 10, 19, 17, 45, 0, 0, time.UTC)
	service := ConfigService{
		ID:            "PSVC9",
		Name:          "Night-shift escalations",
		Summary:       "Night-shift escalations",
		Description:   "After-hours service",
		ServiceType:   ServiceTypeTechnical,
		Status:        "active",
		AlertCreation: "create_alerts_and_incidents",
		Escalation:    Reference{ID: "PEP1", Summary: "Primary Escalation"},
		Teams:         []Reference{{ID: "PT1", Summary: "Platform"}, {}},
		CreatedAt:     created,
		UpdatedAt:     updated,
		HTMLURL:       "https://example.invalid/services/PSVC9?token=secret&view=summary#frag",
		Disabled:      true,
	}

	fact, err := NewObservedServiceFact(testContext(), service)
	if err != nil {
		t.Fatalf("NewObservedServiceFact() error = %v", err)
	}
	want := map[string]any{
		"service_id":                  "PSVC9",
		"name":                        "Night-shift escalations",
		"description":                 "After-hours service",
		"service_type":                "service",
		"status":                      "active",
		"alert_creation":              "create_alerts_and_incidents",
		"escalation_policy_reference": "PEP1",
		"escalation_policy_id":        "PEP1",
		"escalation_policy_name":      "Primary Escalation",
		"sanitized_html_url":          "https://example.invalid/services/PSVC9",
		"created_at":                  "2026-09-02T08:30:00Z",
		"updated_at":                  "2026-10-19T17:45:00Z",
		"disabled":                    true,
		"redaction_state":             "applied",
	}
	for key, value := range want {
		if fact.Payload[key] != value {
			t.Errorf("payload[%s] = %#v, want %#v", key, fact.Payload[key], value)
		}
	}
	teams, _ := fact.Payload["team_references"].([]any)
	if len(teams) != 1 || teams[0] != "PT1" {
		t.Errorf("team_references = %v, want the blank reference dropped", teams)
	}
	teamNames, _ := fact.Payload["team_names"].([]any)
	if len(teamNames) != 1 || teamNames[0] != "Platform" {
		t.Errorf("team_names = %v, want [Platform]", teamNames)
	}
	fingerprint, _ := fact.Payload["name_fingerprint"].(string)
	if !strings.HasPrefix(fingerprint, "sha256:") || len(fingerprint) != len("sha256:")+64 {
		t.Fatalf("name_fingerprint = %q, want a sha256 hex digest", fingerprint)
	}
	if strings.Contains(toJSON(t, fact.Payload), "token=secret") {
		t.Error("payload leaks URL credential query parameter")
	}
	again, err := NewObservedServiceFact(testContext(), service)
	if err != nil {
		t.Fatalf("NewObservedServiceFact() error = %v", err)
	}
	if again.Payload["name_fingerprint"] != fingerprint {
		t.Error("name_fingerprint is not deterministic for one summary")
	}

	canonical, err := NewCanonicalObservedServiceFact(testContext(), service)
	if err != nil {
		t.Fatalf("NewCanonicalObservedServiceFact() error = %v", err)
	}
	if canonical.Kind != FactKindCanonicalObservedService {
		t.Fatalf("canonical.Kind = %q, want %q", canonical.Kind, FactKindCanonicalObservedService)
	}
	if canonical.StableKey == fact.StableKey {
		t.Fatalf("canonical StableKey = %q must differ from legacy StableKey", canonical.StableKey)
	}
	if !reflect.DeepEqual(canonical.Payload, fact.Payload) {
		t.Errorf("canonical service payload differs from legacy:\ncanonical: %#v\nlegacy:    %#v", canonical.Payload, fact.Payload)
	}
	decoded, err := factschema.DecodeIncidentRoutingObservedService(factschema.Envelope{
		FactKind:      canonical.Kind,
		SchemaVersion: canonical.SchemaVersion,
		Payload:       canonical.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedService() error = %v", err)
	}
	if decoded.ServiceID != "PSVC9" || decoded.Provider != ProviderPagerDuty || decoded.Name == nil || *decoded.Name != "Night-shift escalations" {
		t.Errorf("decoded canonical service = %+v", decoded)
	}
}

// TestObservedIntegrationFactRichPayload proves a fully populated integration
// emits plaintext structural metadata (name, vendor_id, vendor_name,
// service_name, sanitized_summary), preserves name_fingerprint, keeps keys
// strictly redacted, and carries one redaction entry per dropped field.
func TestObservedIntegrationFactRichPayload(t *testing.T) {
	t.Parallel()

	integration := ConfigIntegration{
		ID:                 "PI9",
		ServiceID:          "PSVC9",
		ServiceName:        "checkout-api",
		Name:               "Events API v2",
		Summary:            "Events API v2",
		SanitizedSummary:   "Events API v2",
		Type:               "events_api_v2_inbound_integration",
		VendorID:           "PVENDOR",
		VendorName:         "Grafana",
		CreatedAt:          time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC),
		Deleted:            true,
		RoutingKeyRedacted: true,
		RedactedFields:     []string{"integration_key", "routing_key"},
	}

	fact, err := NewObservedIntegrationFact(testContext(), integration)
	if err != nil {
		t.Fatalf("NewObservedIntegrationFact() error = %v", err)
	}
	want := map[string]any{
		"integration_id":       "PI9",
		"name":                 "Events API v2",
		"service_reference":    "PSVC9",
		"service_name":         "checkout-api",
		"integration_type":     "events_api_v2_inbound_integration",
		"vendor_reference":     "PVENDOR",
		"vendor_id":            "PVENDOR",
		"vendor_name":          "Grafana",
		"sanitized_summary":    "Events API v2",
		"routing_key_redacted": true,
		"created_at":           "2026-08-11T09:00:00Z",
		"deleted":              true,
		"redaction_state":      "applied",
	}
	for key, value := range want {
		if fact.Payload[key] != value {
			t.Errorf("payload[%s] = %#v, want %#v", key, fact.Payload[key], value)
		}
	}
	if fingerprint, _ := fact.Payload["name_fingerprint"].(string); !strings.HasPrefix(fingerprint, "sha256:") {
		t.Errorf("name_fingerprint = %q, want a sha256 digest", fingerprint)
	}
	if len(fact.Redactions) != 2 {
		t.Fatalf("redactions = %+v, want one entry per dropped key field", fact.Redactions)
	}
	for _, redaction := range fact.Redactions {
		if redaction.Reason != redactionReasonCredential {
			t.Errorf("redaction %+v reason = %q, want %q", redaction, redaction.Reason, redactionReasonCredential)
		}
	}

	canonical, err := NewCanonicalObservedIntegrationFact(testContext(), integration)
	if err != nil {
		t.Fatalf("NewCanonicalObservedIntegrationFact() error = %v", err)
	}
	if canonical.Kind != FactKindCanonicalObservedIntegration {
		t.Fatalf("canonical.Kind = %q, want %q", canonical.Kind, FactKindCanonicalObservedIntegration)
	}
	if canonical.StableKey == fact.StableKey {
		t.Fatalf("canonical StableKey = %q must differ from legacy StableKey", canonical.StableKey)
	}
	if !reflect.DeepEqual(canonical.Payload, fact.Payload) {
		t.Errorf("canonical integration payload differs from legacy:\ncanonical: %#v\nlegacy:    %#v", canonical.Payload, fact.Payload)
	}
	if !reflect.DeepEqual(canonical.Redactions, fact.Redactions) {
		t.Errorf("canonical integration redactions = %+v, want %+v", canonical.Redactions, fact.Redactions)
	}
	decoded, err := factschema.DecodeIncidentRoutingObservedIntegration(factschema.Envelope{
		FactKind:      canonical.Kind,
		SchemaVersion: canonical.SchemaVersion,
		Payload:       canonical.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedIntegration() error = %v", err)
	}
	if decoded.IntegrationID != "PI9" || decoded.Provider != ProviderPagerDuty || decoded.VendorName == nil || *decoded.VendorName != "Grafana" {
		t.Errorf("decoded canonical integration = %+v", decoded)
	}
}

// TestObservedConfigFactsRejectBadContext proves the observed-config
// constructors validate the envelope before touching the payload.
func TestObservedConfigFactsRejectBadContext(t *testing.T) {
	t.Parallel()

	if _, err := NewObservedServiceFact(EnvelopeContext{}, ConfigService{ID: "PSVC9"}); err == nil {
		t.Error("NewObservedServiceFact accepted an empty envelope context")
	}
	if _, err := NewCanonicalObservedServiceFact(EnvelopeContext{}, ConfigService{ID: "PSVC9"}); err == nil {
		t.Error("NewCanonicalObservedServiceFact accepted an empty envelope context")
	}
	if _, err := NewObservedIntegrationFact(EnvelopeContext{}, ConfigIntegration{ID: "PI9"}); err == nil {
		t.Error("NewObservedIntegrationFact accepted an empty envelope context")
	}
	if _, err := NewCanonicalObservedIntegrationFact(EnvelopeContext{}, ConfigIntegration{ID: "PI9"}); err == nil {
		t.Error("NewCanonicalObservedIntegrationFact accepted an empty envelope context")
	}
}

// TestSetRedactionStateChecksBooleanTrue proves a false *_redacted flag does
// not claim redaction was applied.
func TestSetRedactionStateChecksBooleanTrue(t *testing.T) {
	t.Parallel()

	payload := map[string]any{"routing_key_redacted": false}
	setRedactionState(payload)
	if got := payload["redaction_state"]; got != "none" {
		t.Fatalf("redaction_state for routing_key_redacted=false = %v, want %q", got, "none")
	}

	applied := map[string]any{"routing_key_redacted": true}
	setRedactionState(applied)
	if got := applied["redaction_state"]; got != "applied" {
		t.Fatalf("redaction_state for routing_key_redacted=true = %v, want %q", got, "applied")
	}
}

// TestNormalizeConfigIntegrationNeverRetainsOpaqueKeyWithOmittedSummary is the
// P0-1 regression test: when summary is omitted and an opaque 32-hex
// integration_key or routing_key is embedded in name, the raw key must never
// survive in ConfigIntegration.Summary, NewObservedIntegrationFact, or
// BuildFacts alert hydration.
func TestNormalizeConfigIntegrationNeverRetainsOpaqueKeyWithOmittedSummary(t *testing.T) {
	t.Parallel()

	const opaqueKey = "e93facc04764012d7bfb002500d5d1a6"
	raw := integrationJSON{
		ID:             "PI_OPAQUE",
		Name:           "Grafana " + opaqueKey,
		Summary:        "",
		Type:           "events_api_v2_inbound_integration",
		IntegrationKey: opaqueKey,
		RoutingKey:     opaqueKey,
	}
	normalized, redactions := normalizeConfigIntegration("PSVC1", raw)
	if redactions != 2 {
		t.Fatalf("redactions = %d, want 2", redactions)
	}
	if strings.Contains(normalized.Summary, opaqueKey) {
		t.Fatalf("ConfigIntegration.Summary leaked opaque key: %q", normalized.Summary)
	}
	if strings.Contains(normalized.Name, opaqueKey) || strings.Contains(normalized.SanitizedSummary, opaqueKey) {
		t.Fatalf("ConfigIntegration name/sanitized_summary leaked opaque key: %+v", normalized)
	}

	fact, err := NewObservedIntegrationFact(testContext(), normalized)
	if err != nil {
		t.Fatalf("NewObservedIntegrationFact() error = %v", err)
	}
	encoded := toJSON(t, fact)
	if strings.Contains(encoded, opaqueKey) {
		t.Fatalf("observed integration fact leaked opaque key: %s", encoded)
	}
	if got := fact.Payload["sanitized_summary"]; got != "Grafana [redacted]" {
		t.Errorf("sanitized_summary = %#v, want %q", got, "Grafana [redacted]")
	}
	wantFP := configFingerprint("Grafana " + opaqueKey)
	if got := fact.Payload["name_fingerprint"]; got != wantFP {
		t.Errorf("name_fingerprint = %#v, want %q", got, wantFP)
	}

	// BuildFacts alert hydration must also never leak the raw key.
	facts, err := BuildFacts(testContext(), CollectionResult{
		Incidents: []Incident{{ID: "PINC1", Service: Reference{ID: "PSVC1"}}},
		Alerts: map[string][]IncidentAlert{
			"PINC1": {{ID: "PA1", IncidentID: "PINC1", IntegrationID: "PI_OPAQUE"}},
		},
	}, ConfigCollectionResult{
		Integrations: []ConfigIntegration{normalized},
	})
	if err != nil {
		t.Fatalf("BuildFacts() error = %v", err)
	}
	if allJSON := toJSON(t, facts); strings.Contains(allJSON, opaqueKey) {
		t.Fatalf("BuildFacts() leaked opaque key: %s", allJSON)
	}
}

// TestConfigFingerprintPinsConcreteDigests proves the delegated sha256:
// fingerprint helper preserves exact trimmed digest output and empty-input
// behavior so fact name_fingerprint values cannot silently drift.
func TestConfigFingerprintPinsConcreteDigests(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "Night-shift escalations",
			want: "sha256:23bf753410b15dcba18f3fc50ce9e6514a082ae9cdea2a3c1b411742c99d5a22",
		},
		{
			in:   "  padded summary  ",
			want: "sha256:378fef2194ae0622a6f2b08943925523bd412b00c07bcc61fb2e1c1ede002158",
		},
		{
			in:   "padded summary",
			want: "sha256:378fef2194ae0622a6f2b08943925523bd412b00c07bcc61fb2e1c1ede002158",
		},
		{in: "", want: ""},
		{in: "   ", want: ""},
	}
	for _, tc := range cases {
		if got := configFingerprint(tc.in); got != tc.want {
			t.Errorf("configFingerprint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
