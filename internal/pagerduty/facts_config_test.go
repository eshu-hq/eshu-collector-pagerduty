// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"strings"
	"testing"
	"time"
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
		HTMLURL:       "https://example.invalid/services/PSVC9?token=secret",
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
}

// TestObservedConfigFactsRejectBadContext proves the observed-config
// constructors validate the envelope before touching the payload.
func TestObservedConfigFactsRejectBadContext(t *testing.T) {
	t.Parallel()

	if _, err := NewObservedServiceFact(EnvelopeContext{}, ConfigService{ID: "PSVC9"}); err == nil {
		t.Error("NewObservedServiceFact accepted an empty envelope context")
	}
	if _, err := NewObservedIntegrationFact(EnvelopeContext{}, ConfigIntegration{ID: "PI9"}); err == nil {
		t.Error("NewObservedIntegrationFact accepted an empty envelope context")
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
