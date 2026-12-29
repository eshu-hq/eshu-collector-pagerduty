// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/pagerduty"
)

// Canary secrets, contact markers, and phone shapes injected into provider
// responses. None of them may ever reach facts, summaries, metrics,
// Result.Telemetry, canonical logs, or spans.
const (
	canaryRoutingKey     = "e93facc04764012d7bfb002500d5d1a6"
	canaryIntegrationKey = "7c4a8d09ca3762af61e59520943dc264"
	canaryWebhookSecret  = "whsec_9f8e7d6c5b4a3210fedcba9876543210"
	canaryEmail          = "canary@private.example"
	canaryPhone          = "+1-555-0199"
	canaryE164Phone      = "+14155550199"
	canaryTelPhone       = "tel:+14155550199"
	canaryUKPhone        = "+44 7700 900123"
	canarySMS            = "sms-canary"
)

// canaryValues returns every canary plus the given extras (the API token,
// the provider base URL) that must stay out of the named surfaces.
func canaryValues(extra ...string) []string {
	return append([]string{
		canaryRoutingKey,
		canaryIntegrationKey,
		canaryWebhookSecret,
		canaryEmail,
		canaryPhone,
		canaryE164Phone,
		canaryTelPhone,
		canaryUKPhone,
		canarySMS,
		testTokenValue,
	}, extra...)
}

// assertNoCanaries fails the test for every canary present in surface.
func assertNoCanaries(t *testing.T, surface, text string, canaries []string) {
	t.Helper()
	for _, canary := range canaries {
		if strings.Contains(text, canary) {
			t.Errorf("%s leaked canary %q", surface, canary)
		}
	}
}

// dumpSpans renders every observable span surface as text: name, status
// code and description, attributes, event names and event attributes, and
// links (span contexts and link attributes).
func dumpSpans(t *testing.T, spans []sdktrace.ReadOnlySpan) string {
	t.Helper()
	var dump strings.Builder
	for _, span := range spans {
		fmt.Fprintf(&dump, "%s status=%v %q\n", span.Name(), span.Status().Code, span.Status().Description)
		attrs, err := json.Marshal(span.Attributes())
		if err != nil {
			t.Fatalf("marshal span attributes: %v", err)
		}
		dump.Write(attrs)
		dump.WriteByte('\n')
		for _, event := range span.Events() {
			eventAttrs, err := json.Marshal(event.Attributes)
			if err != nil {
				t.Fatalf("marshal span event attributes: %v", err)
			}
			fmt.Fprintf(&dump, "event %s %s\n", event.Name, eventAttrs)
		}
		links, err := json.Marshal(span.Links())
		if err != nil {
			t.Fatalf("marshal span links: %v", err)
		}
		dump.Write(links)
		dump.WriteByte('\n')
	}
	return dump.String()
}

// canaryServer serves the full PagerDuty surface - incidents, log entries,
// change events, alerts, standalone changes, and every live-configuration
// endpoint (services, integrations, vendors, teams, business services,
// escalation policies, schedules, oncalls, service dependencies) - with
// canaries in URLs, summaries, contact fields, and key fields throughout.
func canaryServer(t *testing.T) *httptest.Server {
	t.Helper()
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
				"html_url":"https://example.invalid/incidents/PINC1?routing_key=` + canaryRoutingKey + `&wh=` + canaryWebhookSecret + `&contact=` + canaryEmail + `&tel=` + canaryE164Phone + `&view=timeline"
			}]}`))
		case "/incidents/PINC1/log_entries":
			_, _ = w.Write([]byte(`{"more":false,"log_entries":[]}`))
		case "/incidents/PINC1/related_change_events":
			_, _ = w.Write([]byte(`{"more":false,"change_events":[]}`))
		case "/incidents/PINC1/alerts":
			_, _ = w.Write([]byte(`{"more":false,"alerts":[{
				"id":"PALERT1",
				"summary":"High error rate routing_key=` + canaryRoutingKey + ` ` + canaryWebhookSecret + ` contact ` + canaryEmail + ` ` + canaryPhone + ` ` + canaryE164Phone + ` ` + canaryTelPhone + ` ` + canaryUKPhone + ` ` + canarySMS + `",
				"status":"triggered","severity":"critical",
				"alert_key":"` + canaryRoutingKey + `",
				"created_at":"2026-10-20T10:00:00Z",
				"service":{"id":"PSVC1","summary":"checkout-api"},
				"integration":{"id":"PINT1","summary":"Events API v2"},
				"html_url":"https://example.invalid/alerts/PALERT1?wh=` + canaryWebhookSecret + `&contact=` + canaryEmail + `&tel=` + canaryE164Phone + `",
				"body":{
					"cef_details":{
						"source_origin":"prometheus",
						"client_url":"https://grafana.example.invalid/alerting?wh=` + canaryWebhookSecret + `&contact=` + canaryEmail + `&tel=` + canaryE164Phone + `&rule=1",
						"details":{
							"rule_name":"CheckoutHigh5xxRate",
							"routing_key":"` + canaryRoutingKey + `",
							"webhook_secret":"` + canaryWebhookSecret + `",
							"raw_contact":"` + canaryEmail + ` ` + canaryPhone + ` ` + canaryE164Phone + ` ` + canarySMS + `"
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
				"html_url":"https://example.invalid/services/PSVC1?integration_key=` + canaryIntegrationKey + `&wh=` + canaryWebhookSecret + `&contact=` + canaryEmail + `"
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
			},{
				"id":"PINT2",
				"name":"Opaque Key Integration ` + canaryIntegrationKey + `",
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
				"point_of_contact":"Jane Doe (` + canaryEmail + `, ` + canaryPhone + `, ` + canaryE164Phone + `, ` + canarySMS + `)",
				"team":{"id":"PTEAM1"},
				"html_url":"https://example.invalid/business_services/PBIZ1?wh=` + canaryWebhookSecret + `&tel=` + canaryE164Phone + `"
			},{
				"id":"PBIZ2","name":"Payments Core","description":"Payment processing",
				"point_of_contact":"` + canaryEmail + ` ` + canaryTelPhone + ` ` + canaryUKPhone + `",
				"team":{"id":"PTEAM1"}
			}]}`))
		case "/escalation_policies":
			_, _ = w.Write([]byte(`{"more":false,"escalation_policies":[{
				"id":"PEP1","name":"Checkout Escalation","num_loops":1,
				"teams":[{"id":"PTEAM1"}],"services":[{"id":"PSVC1"}],
				"html_url":"https://example.invalid/escalation_policies/PEP1?wh=` + canaryWebhookSecret + `&contact=` + canaryEmail + `",
				"escalation_rules":[{"id":"R1","escalation_delay_in_minutes":15,"targets":[
					{"id":"PUSER1","type":"user_reference","summary":"Alice Smith (` + canaryEmail + `, ` + canaryE164Phone + `, ` + canaryUKPhone + `, ` + canarySMS + `)"}
				]}]
			}]}`))
		case "/schedules":
			_, _ = w.Write([]byte(`{"more":false,"schedules":[{
				"id":"PSCHED1","name":"Checkout Primary","time_zone":"UTC",
				"teams":[{"id":"PTEAM1"}],"escalation_policies":[{"id":"PEP1"}],
				"html_url":"https://example.invalid/schedules/PSCHED1?wh=` + canaryWebhookSecret + `&tel=` + canaryE164Phone + `"
			}]}`))
		case "/oncalls":
			_, _ = w.Write([]byte(`{"more":false,"oncalls":[{
				"schedule":{"id":"PSCHED1"},"escalation_policy":{"id":"PEP1"},"escalation_level":1,
				"start":"2026-10-20T00:00:00Z","end":"2026-10-27T00:00:00Z",
				"user":{
					"id":"PUSER1",
					"name":"Alice Smith (` + canaryEmail + ` ` + canaryPhone + ` ` + canaryTelPhone + ` ` + canaryUKPhone + ` ` + canarySMS + `)",
					"email":"` + canaryEmail + `",
					"phone":"` + canaryE164Phone + `",
					"sms":"` + canarySMS + `",
					"contact_methods":[
						{"type":"email_contact_method","address":"` + canaryEmail + `"},
						{"type":"phone_contact_method","address":"` + canaryE164Phone + `"},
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
	return server
}

// TestRedactionCanariesNeverAppearInFactsSummaryOrMetrics proves the
// structural redaction invariant across every PagerDuty endpoint: distinct
// canary secrets, emails, phone numbers, and SMS markers injected into
// provider responses never appear anywhere in emitted facts, summaries, or
// Prometheus metrics while safe display names and structural metadata pass
// through.
func TestRedactionCanariesNeverAppearInFactsSummaryOrMetrics(t *testing.T) {
	t.Parallel()

	server := canaryServer(t)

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
	canaries := canaryValues()
	assertNoCanaries(t, "emitted result", string(resultBytes), canaries)
	assertNoCanaries(t, "summary", string(summaryBytes), canaries)
	assertNoCanaries(t, "prometheus metrics", metrics.FormatPrometheus(), canaries)

	// Verify safe plaintext display names, strict URL stripping, and redaction markers survived.
	grouped := factsByKind(result)
	foundBiz1, foundBiz2 := false, false
	for _, svc := range grouped[pagerduty.FactKindObservedService] {
		if svc.Payload["service_type"] == "business_service" {
			switch svc.Payload["service_id"] {
			case "PBIZ1":
				foundBiz1 = true
				if got := svc.Payload["point_of_contact"]; got != "Jane Doe" {
					t.Errorf("PBIZ1 point_of_contact = %v, want Jane Doe", got)
				}
				if got := svc.Payload["sanitized_html_url"]; got != "https://example.invalid/business_services/PBIZ1" {
					t.Errorf("PBIZ1 sanitized_html_url = %v, want query-stripped URL", got)
				}
			case "PBIZ2":
				foundBiz2 = true
				if _, present := svc.Payload["point_of_contact"]; present {
					t.Errorf("PBIZ2 email/phone-only point_of_contact should be omitted, got %v", svc.Payload["point_of_contact"])
				}
			}
		}
	}
	if !foundBiz1 || !foundBiz2 {
		t.Fatalf("missing business_service facts: PBIZ1=%t PBIZ2=%t", foundBiz1, foundBiz2)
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
	if got := sched.Payload["sanitized_html_url"]; got != "https://example.invalid/schedules/PSCHED1" {
		t.Errorf("schedule sanitized_html_url = %v, want query-stripped URL", got)
	}

	alert := grouped[pagerduty.FactKindIncidentAlert][0]
	if alert.Payload["rule_name"] != "CheckoutHigh5xxRate" {
		t.Errorf("alert rule_name = %v, want CheckoutHigh5xxRate", alert.Payload["rule_name"])
	}
	if _, present := alert.Payload["alert_key"]; present {
		t.Errorf("credential-like alert_key should be omitted, got %v", alert.Payload["alert_key"])
	}
	if got := alert.Payload["sanitized_source_url"]; got != "https://grafana.example.invalid/alerting" {
		t.Errorf("alert sanitized_source_url = %v, want query-stripped URL", got)
	}
	if alert.SourceRef.URI != "https://grafana.example.invalid/alerting" {
		t.Errorf("alert source_ref.uri = %q, want query-stripped URL", alert.SourceRef.URI)
	}
}

// TestRedactionCanariesNeverAppearInTelemetryLogsOrSpans extends the canary
// invariant to the OTEL surfaces: with a bound Meter, a recording Tracer,
// and the canonical Logger wired into Handler, and config validation
// enabled over the full endpoint fixture, no canary, API token, or provider
// base URL may appear in Result.Telemetry, canonical stderr log JSON, or
// any span name, attribute, event (name or attributes), link, or status.
// The failure subtests prove the same for HTTP 401/500 responses whose
// bodies are stuffed with canaries: error logs, span status/attributes,
// and the failure Result.Telemetry stay clean.
func TestRedactionCanariesNeverAppearInTelemetryLogsOrSpans(t *testing.T) {
	t.Parallel()

	server := canaryServer(t)

	var logBuf bytes.Buffer
	otelCtx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
		ServiceName:            "eshu-collector-pagerduty",
		LogWriter:              &logBuf,
		DisableGlobalProviders: true,
	}, sdk.Request{})
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	handler := testHandler(server.Client())
	handler.Meter = rt.Meter("eshu-collector-pagerduty")
	handler.Tracer = provider.Tracer("eshu-collector-pagerduty")
	handler.Logger = rt.Logger

	result, summary := handler.Handle(otelCtx, testRequest(testConfig(server.URL, map[string]any{
		"config_validation_enabled": true,
	})))
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (class %q), want complete", result.State, summary.FailureClass)
	}

	tel, err := rt.CollectTelemetry(otelCtx)
	if err != nil {
		t.Fatalf("CollectTelemetry() error = %v", err)
	}
	if tel != nil {
		if err := tel.Validate(); err != nil {
			t.Fatalf("telemetry fails SDK validation: %v", err)
		}
		result.Telemetry = tel
	}

	telemetryBytes, err := json.Marshal(result.Telemetry)
	if err != nil {
		t.Fatalf("json.Marshal(telemetry) error = %v", err)
	}
	resultBytes, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("json.Marshal(result) error = %v", err)
	}

	canaries := canaryValues(server.URL)
	assertNoCanaries(t, "Result.Telemetry", string(telemetryBytes), canaries)
	assertNoCanaries(t, "emitted result", string(resultBytes), canaries)
	assertNoCanaries(t, "canonical stderr logs", logBuf.String(), canaries)
	assertNoCanaries(t, "span dump", dumpSpans(t, recorder.Ended()), canaries)

	for _, tc := range []struct {
		name      string
		status    int
		wantState sdk.ResultState
		wantClass string
	}{
		{"unauthorized body never leaks", http.StatusUnauthorized, sdk.ResultTerminal, "auth_denied"},
		{"server error body never leaks", http.StatusInternalServerError, sdk.ResultRetryable, "retryable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":{"message":"routing_key=` + canaryRoutingKey +
					` integration_key=` + canaryIntegrationKey + ` ` + canaryWebhookSecret +
					` contact ` + canaryEmail + ` ` + canaryPhone + ` ` + canaryE164Phone +
					` ` + canaryTelPhone + ` ` + canaryUKPhone + ` ` + canarySMS + ` ` + testTokenValue + `"}}`))
			}))
			t.Cleanup(failServer.Close)

			var failLog bytes.Buffer
			failCtx, failRT, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
				ServiceName:            "eshu-collector-pagerduty",
				LogWriter:              &failLog,
				DisableGlobalProviders: true,
			}, sdk.Request{})
			if err != nil {
				t.Fatalf("BootstrapCollector() error = %v", err)
			}
			t.Cleanup(func() { _ = failRT.Shutdown(context.Background()) })

			failRecorder := tracetest.NewSpanRecorder()
			failProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(failRecorder))
			t.Cleanup(func() { _ = failProvider.Shutdown(context.Background()) })

			failHandler := testHandler(failServer.Client())
			failHandler.Meter = failRT.Meter("eshu-collector-pagerduty")
			failHandler.Tracer = failProvider.Tracer("eshu-collector-pagerduty")
			failHandler.Logger = failRT.Logger

			failResult, failSummary := failHandler.Handle(failCtx, testRequest(testConfig(failServer.URL, map[string]any{
				"config_validation_enabled": true,
			})))
			if failResult.State != tc.wantState || failSummary.FailureClass != tc.wantClass {
				t.Fatalf("State = %q class = %q, want %q/%q", failResult.State, failSummary.FailureClass, tc.wantState, tc.wantClass)
			}

			failTel, err := failRT.CollectTelemetry(failCtx)
			if err != nil {
				t.Fatalf("CollectTelemetry() error = %v", err)
			}
			if failTel == nil {
				t.Fatal("failure CollectTelemetry() = nil, want the failure claim delta")
			}
			if err := failTel.Validate(); err != nil {
				t.Fatalf("failure telemetry fails SDK validation: %v", err)
			}
			failResult.Telemetry = failTel

			failTelemetryBytes, err := json.Marshal(failResult.Telemetry)
			if err != nil {
				t.Fatalf("json.Marshal(failure telemetry) error = %v", err)
			}
			failResultBytes, err := json.Marshal(failResult)
			if err != nil {
				t.Fatalf("json.Marshal(failure result) error = %v", err)
			}
			failSummaryBytes, err := json.Marshal(failSummary)
			if err != nil {
				t.Fatalf("json.Marshal(failure summary) error = %v", err)
			}

			failCanaries := canaryValues(failServer.URL)
			assertNoCanaries(t, "failure Result.Telemetry", string(failTelemetryBytes), failCanaries)
			assertNoCanaries(t, "failure result", string(failResultBytes), failCanaries)
			assertNoCanaries(t, "failure summary", string(failSummaryBytes), failCanaries)
			assertNoCanaries(t, "failure canonical logs", failLog.String(), failCanaries)
			assertNoCanaries(t, "failure span dump", dumpSpans(t, failRecorder.Ended()), failCanaries)
		})
	}
}
