// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/pagerduty"
)

// TestRedactionCanariesNeverAppearInFactsSummaryOrMetrics proves the
// structural redaction invariant across every PagerDuty endpoint: distinct
// canary secrets, emails, phone numbers, and SMS markers injected into
// provider responses never appear anywhere in emitted facts, summaries, or
// Prometheus metrics while safe display names and structural metadata pass
// through.
func TestRedactionCanariesNeverAppearInFactsSummaryOrMetrics(t *testing.T) {
	t.Parallel()

	const (
		canaryRoutingKey     = "pd-secret-routing-key-canary"
		canaryIntegrationKey = "pd-secret-integration-key-canary"
		canaryWebhookSecret  = "pd-webhook-secret-canary"
		canaryEmail          = "canary@private.example"
		canaryPhone          = "+1-555-0199"
		canarySMS            = "sms-canary"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/incidents":
			if len(r.URL.Query()["statuses[]"]) > 0 {
				_, _ = w.Write([]byte(`{"more":false,"incidents":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"more":false,"incidents":[{
				"id":"PINC1","incident_number":42,"title":"Checkout 5xx","status":"triggered","urgency":"high",
				"service":{"id":"PSVC1","type":"service_reference","summary":"checkout-api"},
				"escalation_policy":{"id":"PEP1","type":"escalation_policy_reference","summary":"Checkout Escalation"},
				"teams":[{"id":"PTEAM1","type":"team_reference","summary":"Checkout"}],
				"created_at":"2026-10-20T10:00:00Z",
				"html_url":"https://example.invalid/incidents/PINC1?routing_key=` + canaryRoutingKey + `&view=timeline"
			}]}`))
		case "/incidents/PINC1/log_entries":
			_, _ = w.Write([]byte(`{"more":false,"log_entries":[]}`))
		case "/incidents/PINC1/related_change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		case "/incidents/PINC1/alerts":
			_, _ = w.Write([]byte(`{"more":false,"alerts":[{
				"id":"PALERT1",
				"summary":"High error rate routing_key=` + canaryRoutingKey + ` contact ` + canaryEmail + ` ` + canaryPhone + ` ` + canarySMS + `",
				"status":"triggered","severity":"critical",
				"alert_key":"` + canaryRoutingKey + `",
				"created_at":"2026-10-20T10:00:00Z",
				"service":{"id":"PSVC1","summary":"checkout-api"},
				"integration":{"id":"PINT1","summary":"Events API v2"},
				"html_url":"https://example.invalid/alerts/PALERT1?secret=` + canaryWebhookSecret + `",
				"body":{
					"cef_details":{
						"source_origin":"prometheus",
						"client_url":"https://grafana.example.invalid/alerting?token=` + canaryWebhookSecret + `&rule=1",
						"details":{
							"rule_name":"CheckoutHigh5xxRate",
							"routing_key":"` + canaryRoutingKey + `",
							"webhook_secret":"` + canaryWebhookSecret + `",
							"raw_contact":"` + canaryEmail + ` ` + canaryPhone + ` ` + canarySMS + `"
						}
					}
				}
			}]}`))
		case "/change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		case "/services":
			_, _ = w.Write([]byte(`{"more":false,"services":[{
				"id":"PSVC1","name":"checkout-api","description":"Checkout service","status":"active",
				"escalation_policy":{"id":"PEP1"},"teams":[{"id":"PTEAM1"}],
				"html_url":"https://example.invalid/services/PSVC1?integration_key=` + canaryIntegrationKey + `"
			}]}`))
		case "/services/PSVC1/integrations":
			_, _ = w.Write([]byte(`{"more":false,"integrations":[{
				"id":"PINT1",
				"name":"Grafana Events (` + canaryRoutingKey + `)",
				"summary":"Webhook summary webhook_secret=` + canaryWebhookSecret + ` key=` + canaryIntegrationKey + `",
				"type":"events_api_v2_inbound_integration",
				"vendor":{"id":"PVEN1"},
				"integration_key":"` + canaryIntegrationKey + `",
				"routing_key":"` + canaryRoutingKey + `"
			}]}`))
		case "/vendors":
			_, _ = w.Write([]byte(`{"more":false,"vendors":[{"id":"PVEN1","name":"Grafana"}]}`))
		case "/teams":
			_, _ = w.Write([]byte(`{"more":false,"teams":[{"id":"PTEAM1","name":"Checkout"}]}`))
		case "/business_services":
			_, _ = w.Write([]byte(`{"more":false,"business_services":[{
				"id":"PBIZ1","name":"Online Checkout","description":"Customer checkout",
				"point_of_contact":"Jane Doe (` + canaryEmail + `, ` + canaryPhone + `, ` + canarySMS + `)",
				"team":{"id":"PTEAM1"}
			}]}`))
		case "/escalation_policies":
			_, _ = w.Write([]byte(`{"more":false,"escalation_policies":[{
				"id":"PEP1","name":"Checkout Escalation","num_loops":1,
				"teams":[{"id":"PTEAM1"}],"services":[{"id":"PSVC1"}],
				"escalation_rules":[{"id":"R1","escalation_delay_in_minutes":15,"targets":[
					{"id":"PUSER1","type":"user_reference","summary":"Alice Smith (` + canaryEmail + `, ` + canaryPhone + `, ` + canarySMS + `)"}
				]}]
			}]}`))
		case "/schedules":
			_, _ = w.Write([]byte(`{"more":false,"schedules":[{
				"id":"PSCHED1","name":"Checkout Primary","time_zone":"UTC",
				"teams":[{"id":"PTEAM1"}],"escalation_policies":[{"id":"PEP1"}]
			}]}`))
		case "/oncalls":
			_, _ = w.Write([]byte(`{"more":false,"oncalls":[{
				"schedule":{"id":"PSCHED1"},"escalation_policy":{"id":"PEP1"},"escalation_level":1,
				"start":"2026-10-20T00:00:00Z","end":"2026-10-27T00:00:00Z",
				"user":{
					"id":"PUSER1",
					"name":"Alice Smith (` + canaryEmail + ` ` + canaryPhone + ` ` + canarySMS + `)",
					"email":"` + canaryEmail + `",
					"phone":"` + canaryPhone + `",
					"sms":"` + canarySMS + `",
					"contact_methods":[
						{"type":"email_contact_method","address":"` + canaryEmail + `"},
						{"type":"phone_contact_method","address":"` + canaryPhone + `"},
						{"type":"sms_contact_method","address":"` + canarySMS + `"}
					]
				}
			}]}`))
		case "/service_dependencies/technical_services/PSVC1", "/service_dependencies/business_services/PBIZ1":
			_, _ = w.Write([]byte(`{"relationships":[{
				"id":"PDEP1","type":"service_dependency",
				"dependent_service":{"id":"PBIZ1","type":"business_service_reference"},
				"supporting_service":{"id":"PSVC1","type":"technical_service_reference"}
			}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	metrics := NewMetrics()
	handler := testHandler(server.Client())
	handler.Metrics = metrics
	result, summary := handler.Handle(context.Background(), testRequest(testConfig(server.URL, map[string]any{
		"config_validation_enabled": true,
	})))
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (class %q), want complete", result.State, summary.FailureClass)
	}

	resultBytes, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("json.Marshal(result) error = %v", err)
	}
	summaryBytes, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("json.Marshal(summary) error = %v", err)
	}
	prom := metrics.FormatPrometheus()

	canaries := []string{
		canaryRoutingKey,
		canaryIntegrationKey,
		canaryWebhookSecret,
		canaryEmail,
		canaryPhone,
		canarySMS,
		testTokenValue,
	}
	for _, canary := range canaries {
		if strings.Contains(string(resultBytes), canary) {
			t.Errorf("emitted result leaked canary %q", canary)
		}
		if strings.Contains(string(summaryBytes), canary) {
			t.Errorf("summary leaked canary %q", canary)
		}
		if strings.Contains(prom, canary) {
			t.Errorf("prometheus metrics leaked canary %q", canary)
		}
	}

	// Verify safe plaintext display names and redaction markers survived.
	grouped := factsByKind(result)
	foundBiz := false
	for _, svc := range grouped[pagerduty.FactKindObservedService] {
		if svc.Payload["service_type"] == "business_service" {
			foundBiz = true
			if got := svc.Payload["point_of_contact"]; got != "Jane Doe" {
				t.Errorf("business service point_of_contact = %v, want Jane Doe", got)
			}
		}
	}
	if !foundBiz {
		t.Fatal("missing business_service fact")
	}

	integ := grouped[pagerduty.FactKindObservedIntegration][0]
	if integ.Payload["routing_key_redacted"] != true || integ.Payload["vendor_name"] != "Grafana" {
		t.Errorf("integration payload = %+v, want routing_key_redacted=true and vendor_name=Grafana", integ.Payload)
	}

	sched := grouped[pagerduty.FactKindObservedSchedule][0]
	onCalls, _ := sched.Payload["current_on_calls"].([]any)
	if len(onCalls) != 1 || onCalls[0].(map[string]any)["display_name"] != "Alice Smith" {
		t.Errorf("schedule current_on_calls = %+v, want display_name=Alice Smith", onCalls)
	}

	alert := grouped[pagerduty.FactKindIncidentAlert][0]
	if alert.Payload["rule_name"] != "CheckoutHigh5xxRate" {
		t.Errorf("alert rule_name = %v, want CheckoutHigh5xxRate", alert.Payload["rule_name"])
	}
	if _, present := alert.Payload["alert_key"]; present {
		t.Errorf("credential-like alert_key should be omitted, got %v", alert.Payload["alert_key"])
	}
}
