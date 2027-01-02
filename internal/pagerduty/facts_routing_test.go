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

func TestNewIncidentAlertFactRoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ctx := testContext()
	created := time.Date(2026, 10, 20, 10, 15, 0, 0, time.UTC)
	fact, err := NewIncidentAlertFact(ctx, IncidentAlert{
		ID:              "PALERT1",
		IncidentID:      "PINC1",
		ServiceID:       "PSVC1",
		ServiceName:     "checkout-api",
		Status:          "triggered",
		Severity:        "critical",
		Summary:         "5xx spike routing_key=pd-secret-routing-key-canary",
		AlertKey:        "checkout-5xx",
		Source:          "prometheus",
		IntegrationName: "Events API v2",
		RuleName:        "CheckoutHigh5xxRate",
		SourceURL:       "https://grafana.example.invalid/alert?token=secret&id=1",
		CreatedAt:       created,
	})
	if err != nil {
		t.Fatalf("NewIncidentAlertFact() error = %v", err)
	}
	decoded, err := factschema.DecodeIncidentAlert(factschema.Envelope{
		FactKind:      fact.Kind,
		SchemaVersion: fact.SchemaVersion,
		Payload:       fact.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentAlert() error = %v", err)
	}
	if decoded.AlertID != "PALERT1" || decoded.IncidentID != "PINC1" {
		t.Fatalf("decoded identity = %+v", decoded)
	}
	if decoded.RuleName == nil || *decoded.RuleName != "CheckoutHigh5xxRate" {
		t.Errorf("rule_name = %v, want CheckoutHigh5xxRate", decoded.RuleName)
	}
	if decoded.SanitizedSourceURL == nil || *decoded.SanitizedSourceURL != "https://grafana.example.invalid/alert" {
		t.Errorf("sanitized_source_url = %v, want query-stripped URL", decoded.SanitizedSourceURL)
	}
	if fact.SourceRef.URI != "https://grafana.example.invalid/alert" {
		t.Errorf("alert source_ref.uri = %q, want query-stripped URL", fact.SourceRef.URI)
	}
	if strings.Contains(toJSON(t, fact.Payload), "pd-secret-routing-key-canary") {
		t.Fatal("alert fact leaked routing key canary")
	}

	if _, err := NewIncidentAlertFact(EnvelopeContext{}, IncidentAlert{ID: "A1", IncidentID: "I1"}); err == nil {
		t.Error("expected error for empty context")
	}
	if _, err := NewIncidentAlertFact(ctx, IncidentAlert{IncidentID: "I1"}); err == nil {
		t.Error("expected error for blank alert id")
	}
	if _, err := NewIncidentAlertFact(ctx, IncidentAlert{ID: "A1"}); err == nil {
		t.Error("expected error for blank incident id")
	}
}

func TestNewObservedEscalationPolicyFactRoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ctx := testContext()
	loops := 2
	delay := 15
	neg := -1
	fact, err := NewObservedEscalationPolicyFact(ctx, EscalationPolicy{
		ID:          "PEP1",
		Name:        "Checkout Escalation",
		Description: "Primary chain",
		NumLoops:    &loops,
		Teams:       []Reference{{ID: "PT1", Summary: "Checkout"}},
		Services:    []Reference{{ID: "PS1", Summary: "checkout-api"}},
		Rules: []EscalationRule{
			{
				ID:                       "PR1",
				EscalationDelayInMinutes: &delay,
				Targets: []EscalationTarget{
					{ID: "PSCHED1", Type: "schedule_reference", Name: "Primary"},
					{ID: "PU1", Type: "user_reference", Name: "Alice (canary@private.example)"},
					{},
				},
			},
			{
				ID:                       "PR2",
				EscalationDelayInMinutes: &neg,
			},
		},
		HTMLURL: "https://example.invalid/escalation_policies/PEP1?token=secret&view=1#top",
	})
	if err != nil {
		t.Fatalf("NewObservedEscalationPolicyFact() error = %v", err)
	}
	decoded, err := factschema.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(factschema.Envelope{
		FactKind:      fact.Kind,
		SchemaVersion: fact.SchemaVersion,
		Payload:       fact.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedPagerDutyEscalationPolicy() error = %v", err)
	}
	if decoded.SanitizedHTMLURL == nil || *decoded.SanitizedHTMLURL != "https://example.invalid/escalation_policies/PEP1" {
		t.Errorf("policy sanitized_html_url = %v, want query-stripped URL", decoded.SanitizedHTMLURL)
	}
	if decoded.PolicyID != "PEP1" || decoded.NumLoops == nil || *decoded.NumLoops != 2 {
		t.Fatalf("decoded policy = %+v", decoded)
	}
	if len(decoded.Rules) != 2 || len(decoded.Rules[0].Targets) != 2 {
		t.Fatalf("decoded rules = %+v", decoded.Rules)
	}
	if got := *decoded.Rules[0].Targets[1].TargetName; got != "Alice" {
		t.Errorf("sanitized target name = %q, want Alice", got)
	}
	if decoded.Rules[1].EscalationDelayInMinutes != nil {
		t.Errorf("negative delay should be omitted, got %v", *decoded.Rules[1].EscalationDelayInMinutes)
	}

	if _, err := NewObservedEscalationPolicyFact(EnvelopeContext{}, EscalationPolicy{ID: "PEP1"}); err == nil {
		t.Error("expected error for empty context")
	}
	if _, err := NewObservedEscalationPolicyFact(ctx, EscalationPolicy{}); err == nil {
		t.Error("expected error for blank policy id")
	}

	canonical, err := NewCanonicalObservedEscalationPolicyFact(ctx, EscalationPolicy{
		ID:          "PEP1",
		Name:        "Checkout Escalation",
		Description: "Primary chain",
		NumLoops:    &loops,
		Teams:       []Reference{{ID: "PT1", Summary: "Checkout"}},
		Services:    []Reference{{ID: "PS1", Summary: "checkout-api"}},
		Rules: []EscalationRule{
			{
				ID:                       "PR1",
				EscalationDelayInMinutes: &delay,
				Targets: []EscalationTarget{
					{ID: "PSCHED1", Type: "schedule_reference", Name: "Primary"},
					{ID: "PU1", Type: "user_reference", Name: "Alice (canary@private.example)"},
					{},
				},
			},
			{
				ID:                       "PR2",
				EscalationDelayInMinutes: &neg,
			},
		},
		HTMLURL: "https://example.invalid/escalation_policies/PEP1?token=secret&view=1#top",
	})
	if err != nil {
		t.Fatalf("NewCanonicalObservedEscalationPolicyFact() error = %v", err)
	}
	if canonical.Kind != FactKindCanonicalObservedEscalationPolicy || canonical.StableKey == fact.StableKey {
		t.Fatalf("canonical policy kind/key = %q/%q, legacy key = %q", canonical.Kind, canonical.StableKey, fact.StableKey)
	}
	if !reflect.DeepEqual(canonical.Payload, fact.Payload) {
		t.Errorf("canonical escalation policy payload differs from legacy")
	}
	canonicalDecoded, err := factschema.DecodeIncidentRoutingObservedEscalationPolicy(factschema.Envelope{
		FactKind:      canonical.Kind,
		SchemaVersion: canonical.SchemaVersion,
		Payload:       canonical.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedEscalationPolicy() error = %v", err)
	}
	if canonicalDecoded.PolicyID != "PEP1" || len(canonicalDecoded.Rules) != 2 {
		t.Fatalf("decoded canonical policy = %+v", canonicalDecoded)
	}
	if _, err := NewCanonicalObservedEscalationPolicyFact(EnvelopeContext{}, EscalationPolicy{ID: "PEP1"}); err == nil {
		t.Error("expected canonical error for empty context")
	}
	if _, err := NewCanonicalObservedEscalationPolicyFact(ctx, EscalationPolicy{}); err == nil {
		t.Error("expected canonical error for blank policy id")
	}
}

func TestNewObservedScheduleFactRoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ctx := testContext()
	start := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	fact, err := NewObservedScheduleFact(ctx, Schedule{
		ID:                 "PSCHED1",
		Name:               "Checkout Primary",
		Description:        "24/7 rotation",
		TimeZone:           "America/New_York",
		Teams:              []Reference{{ID: "PT1", Summary: "Checkout"}},
		EscalationPolicies: []Reference{{ID: "PEP1"}},
		CurrentOnCalls: []OnCallEntry{
			{
				UserID:             "PU1",
				DisplayName:        "Alice Smith (+1-555-0199, canary@private.example, sms-canary)",
				EscalationLevel:    1,
				EscalationPolicyID: "PEP2",
				Start:              start,
				End:                end,
			},
			{
				UserID:          "PU2",
				DisplayName:     "Bob",
				EscalationLevel: 0, // non-positive must be omitted
			},
			{}, // blank skipped
		},
		HTMLURL: "https://example.invalid/schedules/PSCHED1?view=calendar&wh=abc#now",
	})
	if err != nil {
		t.Fatalf("NewObservedScheduleFact() error = %v", err)
	}
	decoded, err := factschema.DecodeIncidentRoutingObservedPagerDutySchedule(factschema.Envelope{
		FactKind:      fact.Kind,
		SchemaVersion: fact.SchemaVersion,
		Payload:       fact.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedPagerDutySchedule() error = %v", err)
	}
	if decoded.SanitizedHTMLURL == nil || *decoded.SanitizedHTMLURL != "https://example.invalid/schedules/PSCHED1" {
		t.Errorf("schedule sanitized_html_url = %v, want query-stripped URL", decoded.SanitizedHTMLURL)
	}
	if len(decoded.CurrentOnCalls) != 2 {
		t.Fatalf("current_on_calls = %+v, want 2", decoded.CurrentOnCalls)
	}
	if got := *decoded.CurrentOnCalls[0].DisplayName; got != "Alice Smith" {
		t.Errorf("display_name = %q, want Alice Smith", got)
	}
	if decoded.CurrentOnCalls[1].EscalationLevel != nil {
		t.Errorf("non-positive escalation_level should be omitted, got %v", *decoded.CurrentOnCalls[1].EscalationLevel)
	}
	if len(decoded.EscalationPolicyIDs) != 2 {
		t.Errorf("escalation_policy_ids = %v, want [PEP1 PEP2]", decoded.EscalationPolicyIDs)
	}

	if _, err := NewObservedScheduleFact(EnvelopeContext{}, Schedule{ID: "S1"}); err == nil {
		t.Error("expected error for empty context")
	}
	if _, err := NewObservedScheduleFact(ctx, Schedule{}); err == nil {
		t.Error("expected error for blank schedule id")
	}

	canonical, err := NewCanonicalObservedScheduleFact(ctx, Schedule{
		ID:                 "PSCHED1",
		Name:               "Checkout Primary",
		Description:        "24/7 rotation",
		TimeZone:           "America/New_York",
		Teams:              []Reference{{ID: "PT1", Summary: "Checkout"}},
		EscalationPolicies: []Reference{{ID: "PEP1"}},
		CurrentOnCalls: []OnCallEntry{
			{
				UserID:             "PU1",
				DisplayName:        "Alice Smith (+1-555-0199, canary@private.example, sms-canary)",
				EscalationLevel:    1,
				EscalationPolicyID: "PEP2",
				Start:              start,
				End:                end,
			},
			{
				UserID:          "PU2",
				DisplayName:     "Bob",
				EscalationLevel: 0,
			},
			{},
		},
		HTMLURL: "https://example.invalid/schedules/PSCHED1?view=calendar&wh=abc#now",
	})
	if err != nil {
		t.Fatalf("NewCanonicalObservedScheduleFact() error = %v", err)
	}
	if canonical.Kind != FactKindCanonicalObservedSchedule || canonical.StableKey == fact.StableKey {
		t.Fatalf("canonical schedule kind/key = %q/%q, legacy key = %q", canonical.Kind, canonical.StableKey, fact.StableKey)
	}
	if !reflect.DeepEqual(canonical.Payload, fact.Payload) {
		t.Errorf("canonical schedule payload differs from legacy")
	}
	canonicalDecoded, err := factschema.DecodeIncidentRoutingObservedSchedule(factschema.Envelope{
		FactKind:      canonical.Kind,
		SchemaVersion: canonical.SchemaVersion,
		Payload:       canonical.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedSchedule() error = %v", err)
	}
	if canonicalDecoded.ScheduleID != "PSCHED1" || len(canonicalDecoded.CurrentOnCalls) != 2 {
		t.Fatalf("decoded canonical schedule = %+v", canonicalDecoded)
	}
	if _, err := NewCanonicalObservedScheduleFact(EnvelopeContext{}, Schedule{ID: "S1"}); err == nil {
		t.Error("expected canonical error for empty context")
	}
	if _, err := NewCanonicalObservedScheduleFact(ctx, Schedule{}); err == nil {
		t.Error("expected canonical error for blank schedule id")
	}
}

func TestNewObservedServiceDependencyFactRoundTripAndValidation(t *testing.T) {
	t.Parallel()

	ctx := testContext()
	fact, err := NewObservedServiceDependencyFact(ctx, ServiceDependency{
		ID:                    "PDEP1",
		DependencyType:        "business_service_dependency",
		DependentServiceID:    "PBIZ1",
		DependentServiceType:  ServiceTypeBusiness,
		DependentServiceName:  "Online Checkout",
		SupportingServiceID:   "PSVC1",
		SupportingServiceType: ServiceTypeTechnical,
		SupportingServiceName: "checkout-api",
	})
	if err != nil {
		t.Fatalf("NewObservedServiceDependencyFact() error = %v", err)
	}
	decoded, err := factschema.DecodeIncidentRoutingObservedPagerDutyServiceDependency(factschema.Envelope{
		FactKind:      fact.Kind,
		SchemaVersion: fact.SchemaVersion,
		Payload:       fact.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedPagerDutyServiceDependency() error = %v", err)
	}
	if decoded.DependencyID != "PDEP1" || decoded.DependentServiceID != "PBIZ1" || decoded.SupportingServiceID != "PSVC1" {
		t.Fatalf("decoded dependency = %+v", decoded)
	}

	if _, err := NewObservedServiceDependencyFact(EnvelopeContext{}, ServiceDependency{ID: "D1", DependentServiceID: "A", SupportingServiceID: "B"}); err == nil {
		t.Error("expected error for empty context")
	}
	if _, err := NewObservedServiceDependencyFact(ctx, ServiceDependency{DependentServiceID: "A", SupportingServiceID: "B"}); err == nil {
		t.Error("expected error for blank dependency id")
	}
	if _, err := NewObservedServiceDependencyFact(ctx, ServiceDependency{ID: "D1", SupportingServiceID: "B"}); err == nil {
		t.Error("expected error for blank dependent service id")
	}
	if _, err := NewObservedServiceDependencyFact(ctx, ServiceDependency{ID: "D1", DependentServiceID: "A"}); err == nil {
		t.Error("expected error for blank supporting service id")
	}

	canonical, err := NewCanonicalObservedServiceDependencyFact(ctx, ServiceDependency{
		ID:                    "PDEP1",
		DependencyType:        "business_service_dependency",
		DependentServiceID:    "PBIZ1",
		DependentServiceType:  ServiceTypeBusiness,
		DependentServiceName:  "Online Checkout",
		SupportingServiceID:   "PSVC1",
		SupportingServiceType: ServiceTypeTechnical,
		SupportingServiceName: "checkout-api",
	})
	if err != nil {
		t.Fatalf("NewCanonicalObservedServiceDependencyFact() error = %v", err)
	}
	if canonical.Kind != FactKindCanonicalObservedServiceDependency || canonical.StableKey == fact.StableKey {
		t.Fatalf("canonical dependency kind/key = %q/%q, legacy key = %q", canonical.Kind, canonical.StableKey, fact.StableKey)
	}
	if !reflect.DeepEqual(canonical.Payload, fact.Payload) {
		t.Errorf("canonical dependency payload differs from legacy")
	}
	canonicalDecoded, err := factschema.DecodeIncidentRoutingObservedServiceDependency(factschema.Envelope{
		FactKind:      canonical.Kind,
		SchemaVersion: canonical.SchemaVersion,
		Payload:       canonical.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeIncidentRoutingObservedServiceDependency() error = %v", err)
	}
	if canonicalDecoded.DependencyID != "PDEP1" || canonicalDecoded.DependentServiceID != "PBIZ1" || canonicalDecoded.SupportingServiceID != "PSVC1" {
		t.Fatalf("decoded canonical dependency = %+v", canonicalDecoded)
	}
	if _, err := NewCanonicalObservedServiceDependencyFact(EnvelopeContext{}, ServiceDependency{ID: "D1", DependentServiceID: "A", SupportingServiceID: "B"}); err == nil {
		t.Error("expected canonical error for empty context")
	}
}

func TestBuildFactsHydratesMetadataAndDedupesStandaloneChanges(t *testing.T) {
	t.Parallel()

	ctx := testContext()
	result := CollectionResult{
		Incidents: []Incident{{
			ID:         "PINC1",
			Title:      "Outage",
			Service:    Reference{ID: "PSVC1"},
			Escalation: Reference{ID: "PEP1"},
			Teams:      []Reference{{ID: "PT1"}},
		}},
		Alerts: map[string][]IncidentAlert{
			"PINC1": {{ID: "PA1", IncidentID: "PINC1", IntegrationID: "PINT1", Summary: "High CPU"}},
		},
		RelatedChangeEvents: map[string][]ChangeEvent{
			"PINC1": {{ID: "PCHG1", Summary: "Related deploy"}},
		},
		StandaloneChangeEvents: []ChangeEvent{
			{ID: "PCHG1", Summary: "Duplicate standalone"},
			{ID: "PCHG2", Summary: "Standalone deploy"},
		},
	}
	cfg := ConfigCollectionResult{
		Services:           []ConfigService{{ID: "PSVC1", Name: "checkout-api"}},
		Integrations:       []ConfigIntegration{{ID: "PINT1", ServiceID: "PSVC1", Name: "Events API v2"}},
		EscalationPolicies: []EscalationPolicy{{ID: "PEP1", Name: "Checkout Escalation"}},
		Schedules:          []Schedule{{ID: "PSCHED1", Name: "Primary"}},
		ServiceDependencies: []ServiceDependency{{
			ID:                  "PDEP1",
			DependentServiceID:  "PBIZ1",
			SupportingServiceID: "PSVC1",
		}},
		TeamNames: map[string]string{"PT1": "Checkout"},
	}

	facts, err := BuildFacts(ctx, result, cfg)
	if err != nil {
		t.Fatalf("BuildFacts() error = %v", err)
	}
	changes := 0
	for _, f := range facts {
		switch f.Kind {
		case FactKindIncidentRecord:
			if f.Payload["service_name"] != "checkout-api" || f.Payload["escalation_policy_name"] != "Checkout Escalation" {
				t.Errorf("incident not hydrated: %+v", f.Payload)
			}
			teamNames, _ := f.Payload["team_names"].([]any)
			if len(teamNames) != 1 || teamNames[0] != "Checkout" {
				t.Errorf("incident team_names = %v, want [Checkout]", teamNames)
			}
		case FactKindIncidentAlert:
			if f.Payload["service_name"] != "checkout-api" || f.Payload["integration_name"] != "Events API v2" {
				t.Errorf("alert not hydrated: %+v", f.Payload)
			}
		case FactKindChangeRecord:
			changes++
		}
	}
	if changes != 2 {
		t.Fatalf("change.record facts = %d, want 2 (PCHG1 deduped + PCHG2)", changes)
	}
}
