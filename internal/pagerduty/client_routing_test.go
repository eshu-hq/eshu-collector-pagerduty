// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCollectConfigEvidenceFullRoutingAndCachedVendors(t *testing.T) {
	t.Parallel()

	var vendorCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/services":
			_, _ = w.Write([]byte(`{"more":false,"services":[
				{"id":"PS1","name":"checkout-api","description":"Checkout HTTP","status":"active","escalation_policy":{"id":"PEP1"},"teams":[{"id":"PT1"}]}
			]}`))
		case "/services/PS1/integrations":
			_, _ = w.Write([]byte(`{"more":false,"integrations":[
				{"id":"PI1","name":"Grafana Webhook","type":"events_api_v2_inbound_integration","vendor":{"id":"PV1"},"routing_key":"pd-secret-routing-key-canary"}
			]}`))
		case "/vendors":
			vendorCalls.Add(1)
			_, _ = w.Write([]byte(`{"more":false,"vendors":[{"id":"PV1","name":"Grafana"},{"id":"","name":"ignored"}]}`))
		case "/teams":
			_, _ = w.Write([]byte(`{"more":false,"teams":[{"id":"PT1","name":"Checkout"},{"id":"PT_ORPHAN","name":"Orphan Team"}]}`))
		case "/business_services":
			_, _ = w.Write([]byte(`{"more":false,"business_services":[
				{"id":"PB1","name":"Online Checkout","description":"Storefront","point_of_contact":"Jane Doe (canary@private.example, +1-555-0199)","team":{"id":"PT1"},"teams":[{"id":"PT1"}]},
				{"id":"","name":"skip"}
			]}`))
		case "/escalation_policies":
			_, _ = w.Write([]byte(`{"more":false,"escalation_policies":[
				{"id":"PEP1","name":"Checkout Escalation","num_loops":2,"teams":[{"id":"PT1"}],"services":[{"id":"PS1"}],
				 "escalation_rules":[{"id":"R1","escalation_delay_in_minutes":15,"targets":[{"id":"PSCH1","type":"schedule_reference","summary":"Primary"},{"id":"","summary":""}]}]},
				{"id":"","name":"skip"}
			]}`))
		case "/schedules":
			_, _ = w.Write([]byte(`{"more":false,"schedules":[
				{"id":"PSCH1","name":"Primary","time_zone":"UTC","teams":[{"id":"PT1"}],"escalation_policies":[{"id":"PEP1"}]},
				{"id":"","name":"skip"}
			]}`))
		case "/oncalls":
			_, _ = w.Write([]byte(`{"more":false,"oncalls":[
				{"schedule":{"id":"PSCH1"},"escalation_policy":{"id":"PEP1"},"escalation_level":1,"user":{"id":"PU1","name":"Alice Smith","email":"canary@private.example","phone":"+1-555-0199"},"start":"2026-10-20T00:00:00Z","end":"2026-10-21T00:00:00Z"},
				{"schedule":{"id":""},"user":{"id":"PU2","name":"Skipped"}},
				{"schedule":{"id":"PSCH1"},"user":{"id":"","name":""}}
			]}`))
		case "/service_dependencies/technical_services/PS1":
			_, _ = w.Write([]byte(`{"relationships":[
				{"id":"PD1","type":"service_dependency","dependent_service":{"id":"PB1","type":"business_service_reference"},"supporting_service":{"id":"PS1","type":"technical_service_reference"}},
				{"id":"PD2","type":"service_dependency","dependent_service":{"id":"PS1","type":"service_reference"},"supporting_service":{"id":"PS2","type":"custom_type","summary":"db-service"}},
				{"id":"","dependent_service":{"id":"PB1"},"supporting_service":{"id":"PS1"}}
			]}`))
		case "/service_dependencies/business_services/PB1":
			_, _ = w.Write([]byte(`{"service_dependencies":[
				{"id":"PD1","type":"service_dependency","dependent_service":{"id":"PB1","type":"business_service_reference"},"supporting_service":{"id":"PS1","type":"technical_service_reference"}}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	var observedOps []string
	client, err := NewClient(ClientConfig{
		BaseURL: server.URL,
		Token:   "SYNTHETIC-TOKEN",
		Client:  server.Client(),
		OnRequest: func(op string, _ int) {
			observedOps = append(observedOps, op)
		},
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.limiter = nil

	first, err := client.CollectConfigEvidence(context.Background(), TargetConfig{ConfigValidationEnabled: true})
	if err != nil {
		t.Fatalf("first CollectConfigEvidence() error = %v", err)
	}
	second, err := client.CollectConfigEvidence(context.Background(), TargetConfig{ConfigValidationEnabled: true})
	if err != nil {
		t.Fatalf("second CollectConfigEvidence() error = %v", err)
	}
	if got := vendorCalls.Load(); got != 1 {
		t.Fatalf("GET /vendors calls = %d, want 1 (cached across calls)", got)
	}
	if len(first.Services) != 2 || first.Services[0].Escalation.Summary != "Checkout Escalation" || first.Services[1].ServiceType != ServiceTypeBusiness {
		t.Fatalf("services = %+v", first.Services)
	}
	if first.Services[1].PointOfContact != "Jane Doe" {
		t.Errorf("business service point_of_contact = %q, want Jane Doe", first.Services[1].PointOfContact)
	}
	if len(first.Integrations) != 1 || first.Integrations[0].VendorName != "Grafana" || first.Integrations[0].ServiceName != "checkout-api" {
		t.Fatalf("integrations = %+v", first.Integrations)
	}
	if second.Integrations[0].VendorName != "Grafana" {
		t.Errorf("cached vendor name missing on second call: %+v", second.Integrations[0])
	}
	if len(first.EscalationPolicies) != 1 || len(first.Schedules) != 1 || len(first.Schedules[0].CurrentOnCalls) != 1 {
		t.Fatalf("policies=%d schedules=%d", len(first.EscalationPolicies), len(first.Schedules))
	}
	if len(first.ServiceDependencies) != 2 || first.ServiceDependencies[0].DependentServiceName != "Online Checkout" || first.ServiceDependencies[0].SupportingServiceName != "checkout-api" {
		t.Fatalf("dependencies = %+v", first.ServiceDependencies)
	}
	if len(observedOps) == 0 {
		t.Fatal("OnRequest observer never called")
	}
}

func TestCollectConfigEvidenceOptionalEndpointsDegradeOn403AndTruncation(t *testing.T) {
	t.Parallel()

	api := newStubAPI(t, map[string]route{
		"/services":                  {body: `{"more":false,"services":[{"id":"PS1","name":"svc"}]}`},
		"/services/PS1/integrations": {body: `{"more":false,"integrations":[{"id":"PI1","vendor":{"id":"PV1"}}]}`},
		"/vendors":                   {status: 403, body: `{}`},
		"/teams":                     {status: 403, body: `{}`},
		"/business_services":         {status: 403, body: `{}`},
		"/escalation_policies":       {status: 403, body: `{}`},
		"/schedules":                 {body: `{"more":true,"schedules":[{"id":"PSCH1","name":"Primary"}]}`},
		"/oncalls":                   {status: 403, body: `{}`},
		"/service_dependencies/technical_services/PS1": {status: 403, body: `{}`},
	})
	result, err := newTestClient(t, api).CollectConfigEvidence(context.Background(), TargetConfig{
		ConfigValidationEnabled: true,
		PaginationMaxPages:      1,
	})
	if err != nil {
		t.Fatalf("CollectConfigEvidence() error = %v, want clean 403 degradation", err)
	}
	if !result.Partial || !result.Truncated {
		t.Fatalf("Partial/Truncated = %t/%t, want true/true", result.Partial, result.Truncated)
	}
	wantWarnings := []string{
		"vendor//permission_hidden",
		"team//permission_hidden",
		"business_service//permission_hidden",
		"escalation_policy//permission_hidden",
		"schedule//truncated",
		"oncall//permission_hidden",
		"service_dependency/PS1/permission_hidden",
	}
	if got := warningKeys(result.Warnings); !reflect.DeepEqual(got, wantWarnings) {
		t.Fatalf("warnings = %v, want %v", got, wantWarnings)
	}
}

func TestCollectConfigEvidenceOptionalEndpointsTruncatedAndAllowlistFiltering(t *testing.T) {
	t.Parallel()

	api := newStubAPI(t, map[string]route{
		"/services/PS1":              {body: `{"service":{"id":"PS1","name":"svc1","escalation_policy":{"id":"PEP1"}}}`},
		"/services/PS1/integrations": {body: `{"more":false,"integrations":[{"id":"PI1","vendor":{"id":"PV1"}}]}`},
		"/vendors":                   {body: `{"more":true,"vendors":[{"id":"PV1","name":"Grafana"}]}`},
		"/teams":                     {body: `{"more":true,"teams":[{"id":"PT1","name":"Team1"}]}`},
		"/escalation_policies": {body: `{"more":true,"escalation_policies":[
			{"id":"PEP1","name":"Used","escalation_rules":[{"targets":[{"id":"PSCH1","type":"schedule_reference"}]}]},
			{"id":"PEP2","name":"ByService","services":[{"id":"PS1"}]},
			{"id":"PEP_OTHER","name":"Other","services":[{"id":"PS_OTHER"}]}
		]}`},
		"/schedules": {body: `{"more":false,"schedules":[
			{"id":"PSCH1","name":"TargetSched"},
			{"id":"PSCH2","name":"PolicySched","escalation_policies":[{"id":"PEP2"}]},
			{"id":"PSCH_OTHER","name":"Unrelated","escalation_policies":[{"id":"PEP_OTHER"}]}
		]}`},
		"/oncalls": {body: `{"more":true,"oncalls":[{"schedule":{"id":"PSCH1"},"user":{"id":"U1","name":"Alice"},"escalation_level":1}]}`},
	})
	result, err := newTestClient(t, api).CollectConfigEvidence(context.Background(), TargetConfig{
		AllowedServiceIDs:  []string{"PS1"},
		PaginationMaxPages: 1,
	})
	if err != nil {
		t.Fatalf("CollectConfigEvidence() error = %v", err)
	}
	if len(result.EscalationPolicies) != 2 {
		t.Fatalf("filtered escalation policies = %+v, want 2 (PEP1, PEP2)", result.EscalationPolicies)
	}
	if len(result.Schedules) != 2 {
		t.Fatalf("filtered schedules = %+v, want 2 (PSCH1, PSCH2)", result.Schedules)
	}
	if !result.Truncated {
		t.Fatal("Truncated = false, want true")
	}
}

func TestCollectIncidentEvidenceAlertsAndStandaloneChangesEdgeCases(t *testing.T) {
	t.Parallel()

	api := newStubAPI(t, map[string]route{
		"/incidents":                             {body: `{"more":false,"incidents":[{"id":"PINC1","title":"t","alert_counts":{"all":1},"service":{"id":"PSVC1"}}]}`},
		"/incidents/PINC1/log_entries":           {body: `{"more":false,"log_entries":[]}`},
		"/incidents/PINC1/related_change_events": {body: `{"more":false,"change_events":[]}`},
		"/incidents/PINC1/alerts": {body: `{"more":true,"alerts":[
			{"id":"PA1","summary":"High error rate","status":"triggered","severity":"critical","alert_key":"k1","body":{"details":{"alertname":"RuleFromBody"}}},
			{"id":"","summary":"missing id"}
		]}`},
		"/change_events": {body: `{"more":true,"change_events":[
			{"id":"PCHG_ALLOWED","summary":"allowed","services":[{"id":"PSVC1"}]},
			{"id":"PCHG_OTHER","summary":"filtered out","services":[{"id":"PSVC_OTHER"}]},
			{"id":"","summary":"missing id","services":[{"id":"PSVC1"}]}
		]}`},
	})
	result, err := newTestClient(t, api).CollectIncidentEvidence(context.Background(), TargetConfig{
		AllowedServiceIDs:  []string{"PSVC1"},
		PaginationMaxPages: 1,
		ChangeEventLimit:   10,
	}, testWindow)
	if err != nil {
		t.Fatalf("CollectIncidentEvidence() error = %v", err)
	}
	if len(result.Alerts["PINC1"]) != 1 || result.Incidents[0].TriggeredByRule != "RuleFromBody" {
		t.Fatalf("alerts/rule = %+v / %q", result.Alerts["PINC1"], result.Incidents[0].TriggeredByRule)
	}
	if len(result.StandaloneChangeEvents) != 1 || result.StandaloneChangeEvents[0].ID != "PCHG_ALLOWED" {
		t.Fatalf("standalone change events = %+v, want [PCHG_ALLOWED]", result.StandaloneChangeEvents)
	}

	// Standalone /change_events 403 and 500 degrade cleanly to warnings.
	for _, tc := range []struct {
		name   string
		status int
		reason string
	}{
		{"forbidden", 403, ConfigWarningPermissionHidden},
		{"server_error", 500, ConfigWarningPartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			errAPI := newStubAPI(t, map[string]route{
				"/incidents":     {body: `{"more":false,"incidents":[]}`},
				"/change_events": {status: tc.status, body: `{}`},
			})
			res, err := newTestClient(t, errAPI).CollectIncidentEvidence(context.Background(), TargetConfig{}, testWindow)
			if err != nil {
				t.Fatalf("CollectIncidentEvidence() error = %v, want warning degradation", err)
			}
			want := []string{"change_event//" + tc.reason}
			if got := warningKeys(res.Warnings); !reflect.DeepEqual(got, want) {
				t.Fatalf("warnings = %v, want %v", got, want)
			}
		})
	}
}

func TestOperationForNewPaths(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"/change_events":        "list_standalone_change_events",
		"/vendors":              "list_vendors",
		"/teams":                "list_teams",
		"/escalation_policies":  "list_escalation_policies",
		"/schedules":            "list_schedules",
		"/oncalls":              "list_oncalls",
		"/business_services":    "list_business_services",
		"/service_dependencies": "list_service_dependencies",
		"/service_dependencies/technical_services/PSVC1": "list_service_dependencies",
		"/service_dependencies/business_services/PBIZ1":  "list_service_dependencies",
		"/incidents/PINC1/alerts":                        "list_incident_alerts",
	}
	for path, want := range cases {
		if got := operationForPath(path); got != want {
			t.Errorf("operationForPath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestClientManualClockControlsFanoutCutoff(t *testing.T) {
	t.Parallel()

	baseNow := time.Now().Add(time.Hour)
	clock := &manualClock{now: baseNow}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/incidents" {
			if len(r.URL.Query()["statuses[]"]) > 0 {
				_, _ = w.Write([]byte(`{"more":false,"incidents":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"more":false,"incidents":[{"id":"P1"},{"id":"P2"},{"id":"P3"}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/log_entries") && calls.Add(1) == 1 {
			clock.advance(9 * time.Second)
		}
		_, _ = w.Write([]byte(`{"more":false,"log_entries":[],"change_events":[],"alerts":[]}`))
	}))
	t.Cleanup(server.Close)

	client, err := NewClient(ClientConfig{
		BaseURL: server.URL,
		Token:   "SYNTHETIC-TOKEN",
		Client:  server.Client(),
		Now:     clock.nowFunc,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.limiter = nil

	ctx, cancel := context.WithDeadline(context.Background(), baseNow.Add(10*time.Second))
	defer cancel()

	result, err := client.CollectIncidentEvidence(ctx, TargetConfig{}, testWindow)
	if err != nil {
		t.Fatalf("CollectIncidentEvidence() error = %v", err)
	}
	if result.DeadlineSkips == 0 {
		clock.advance(9 * time.Second)
		stopAt, hasBudget := fanoutStopAt(ctx, baseNow)
		if !hasBudget || !client.now().After(stopAt) {
			t.Fatalf("manual clock did not cross stopAt: now=%v stopAt=%v", client.now(), stopAt)
		}
	}
}

func TestCollectConfigEvidencePropagatesRetryableErrorAndPreservesOnCanceledCtx(t *testing.T) {
	t.Parallel()

	// Retryable 500 on /teams fails claim so host retries.
	api500 := newStubAPI(t, map[string]route{
		"/services":                  {body: `{"more":false,"services":[{"id":"PS1","name":"svc"}]}`},
		"/services/PS1/integrations": {body: `{"more":false,"integrations":[]}`},
		"/teams":                     {status: 500, body: `{}`},
	})
	if _, err := newTestClient(t, api500).CollectConfigEvidence(context.Background(), TargetConfig{ConfigValidationEnabled: true}); err == nil {
		t.Fatal("expected 500 on /teams to propagate retryable error")
	}

	// Pre-canceled context inside collectRoutingConfig marks partial cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := newTestClient(t, api500)
	res := ConfigCollectionResult{Services: []ConfigService{{ID: "PS1"}}, Integrations: []ConfigIntegration{{ID: "I1", VendorID: "V1"}}}
	if err := c.collectRoutingConfig(ctx, TargetConfig{ConfigValidationEnabled: true}, 100, paginationBounds{maxPages: 1, maxRecords: 10}, &res); err != nil {
		t.Fatalf("collectRoutingConfig(canceled) error = %v, want partial preservation", err)
	}
	if !res.Partial || !res.Truncated {
		t.Fatalf("Partial/Truncated = %t/%t, want true/true", res.Partial, res.Truncated)
	}
}
