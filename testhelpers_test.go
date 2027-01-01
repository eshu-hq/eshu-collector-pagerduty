// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

const (
	testScopeID     = "pagerduty:account:synthetic-1"
	testTokenEnv    = "ESHU_TEST_PAGERDUTY_TOKEN"
	testTokenValue  = "SYNTHETIC-API-TOKEN-0001"
	testGeneration  = "generation-1"
	testInstanceID  = "pagerduty-primary"
	fixtureNowStamp = "2026-10-20T12:00:00Z"
	testSourceURI   = "https://pagerduty.example.invalid"
)

// testObservedAt is the fixed collection clock every handler test uses.
func testObservedAt() time.Time {
	at, err := time.Parse(time.RFC3339, fixtureNowStamp)
	if err != nil {
		panic(err)
	}
	return at
}

// testClaim is the claim the host would build for the synthetic account.
func testClaim() sdk.Claim {
	return sdk.Claim{
		ComponentID:   ComponentID,
		InstanceID:    testInstanceID,
		CollectorKind: CollectorKind,
		SourceSystem:  SourceSystem,
		Scope:         sdk.Scope{ID: testScopeID, Kind: ScopeKind},
		SourceRunID:   "run-1",
		GenerationID:  testGeneration,
		WorkItemID:    "work-1",
		FencingToken:  "7",
		Attempt:       1,
		Deadline:      time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC),
		ConfigHandle:  "component-config:pagerduty",
	}
}

// testConfig returns the activation config map the host would pass, with the
// given overrides applied.
func testConfig(baseURL string, overrides map[string]any) map[string]any {
	config := map[string]any{
		"scope_id":     testScopeID,
		"account_id":   "synthetic-1",
		"token_env":    testTokenEnv,
		"api_base_url": baseURL,
		"source_uri":   testSourceURI,
	}
	for key, value := range overrides {
		config[key] = value
	}
	return config
}

func testRequest(config map[string]any) Request {
	return Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           testClaim(),
		Contract:        Contract(),
		Config:          config,
	}
}

func testHandler(client *http.Client) Handler {
	handler := Handler{
		Getenv: func(key string) string {
			if key == testTokenEnv {
				return testTokenValue
			}
			return ""
		},
		Now: testObservedAt,
	}
	// A nil *http.Client stored in the interface field would be a non-nil
	// interface, so only set it when a client is given.
	if client != nil {
		handler.HTTPClient = client
	}
	return handler
}

// fixtureResponse is one recorded API response.
type fixtureResponse struct {
	Path      string            `json:"path"`
	Offset    int               `json:"offset"`
	HasStatus *bool             `json:"has_statuses,omitempty"`
	Status    int               `json:"status"`
	Header    map[string]string `json:"header"`
	Body      json.RawMessage   `json:"body"`
}

type fixtureFile struct {
	Description string            `json:"description"`
	Responses   []fixtureResponse `json:"responses"`
}

// recordedRequest is one request the fixture server saw.
type recordedRequest struct {
	Path          string
	Query         map[string][]string
	Authorization string
}

// fixtureHandler replays testdata/source/<name>.json and records requests. It
// implements both http.Handler and transport.HTTPDoer so tests can exercise the
// collector in memory via httptest.NewRecorder without binding a TCP listener.
type fixtureHandler struct {
	fixture  fixtureFile
	mu       sync.Mutex
	requests []recordedRequest
}

func newFixtureHandler(t *testing.T, name string) *fixtureHandler {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "source", name+".json"))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var fixture fixtureFile
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return &fixtureHandler{fixture: fixture}
}

func (h *fixtureHandler) recorded() []recordedRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]recordedRequest(nil), h.requests...)
}

func (h *fixtureHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	h.requests = append(h.requests, recordedRequest{
		Path: r.URL.Path, Query: r.URL.Query(), Authorization: r.Header.Get("Authorization"),
	})
	h.mu.Unlock()
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, _ = strconv.Atoi(raw)
	}
	hasStatuses := len(r.URL.Query()["statuses[]"]) > 0
	for _, response := range h.fixture.Responses {
		if response.Path != r.URL.Path || response.Offset != offset {
			continue
		}
		if response.HasStatus != nil && *response.HasStatus != hasStatuses {
			continue
		}
		for key, value := range response.Header {
			w.Header().Set(key, value)
		}
		status := response.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(response.Body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":{"message":"fixture has no response"}}`))
}

func (h *fixtureHandler) Do(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, req)
	resp := recorder.Result()
	resp.Request = req
	return resp, nil
}

// fixtureServer wraps fixtureHandler in a loopback httptest.Server.
type fixtureServer struct {
	*httptest.Server
	*fixtureHandler
}

func newFixtureServer(t *testing.T, name string) *fixtureServer {
	t.Helper()
	handler := newFixtureHandler(t, name)
	server := &fixtureServer{
		Server:         httptest.NewServer(handler),
		fixtureHandler: handler,
	}
	t.Cleanup(server.Close)
	return server
}

// runFixture replays one fixture through the handler.
func runFixture(t *testing.T, fixture string, overrides map[string]any) (sdk.Result, Summary, *fixtureServer) {
	t.Helper()
	server := newFixtureServer(t, fixture)
	result, summary := testHandler(server.Client()).Handle(
		context.Background(), testRequest(testConfig(server.URL, overrides)),
	)
	return result, summary, server
}

func loadManifest(t *testing.T) conformance.Manifest {
	t.Helper()
	raw, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatalf("os.ReadFile(manifest.yaml) error = %v", err)
	}
	var manifest conformance.Manifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("yaml.Unmarshal(manifest.yaml) error = %v", err)
	}
	return manifest
}

// mustFixtureResult replays the full synthetic account, including live
// configuration evidence, and fails the test unless the result is usable.
func mustFixtureResult(t *testing.T) sdk.Result {
	t.Helper()
	result, summary, _ := runFixture(t, "basic", map[string]any{"config_validation_enabled": true})
	if result.State != sdk.ResultComplete && result.State != sdk.ResultPartial {
		t.Fatalf("fixture result state = %q (failure class %q), want complete or partial", result.State, summary.FailureClass)
	}
	return result
}

// mustAllKindFixtureResults replays the synthetic accounts needed to emit every
// fact kind declared in manifest.yaml (including coverage warnings from the
// allowlisted partial run) through httptest.Server -> Handler.Handle.
func mustAllKindFixtureResults(t *testing.T) []sdk.Result {
	t.Helper()
	complete := mustFixtureResult(t)
	partial, summary, _ := runFixture(t, "allowed-services", map[string]any{
		"config_validation_enabled": true,
		"allowed_service_ids":       []string{"PSVC1", "PSVC403", "PSVC404"},
	})
	if partial.State != sdk.ResultPartial {
		t.Fatalf("allowed-services fixture state = %q (failure class %q), want partial", partial.State, summary.FailureClass)
	}
	return []sdk.Result{complete, partial}
}

// registryReducerPhase maps each declared PagerDuty fact kind to the
// reducer_domain recorded in eshu-hq/eshu specs/fact-kind-registry.v1.yaml
// (verified at core commit 5ed4e88e42; Refs eshu-hq/eshu#13817):
// families.incident_context (incident.*, change.record) ->
// incident_repository_correlation; families.incident_routing
// (incident_routing.*) -> incident_routing_materialization.
func registryReducerPhase(kind string) string {
	if strings.HasPrefix(kind, "incident_routing.") {
		return "incident_routing_materialization"
	}
	return "incident_repository_correlation"
}

// coreFactContextForManifest builds a test-local snapshot of core's fact-kind
// registry (eshu-hq/eshu specs/fact-kind-registry.v1.yaml @ 5ed4e88e42)
// covering every declared fact kind for manifest.Metadata.ID@Version.
func coreFactContextForManifest(manifest conformance.Manifest) *conformance.CoreFactContext {
	facts := make([]conformance.CoreFactAuthorization, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		emissions := make([]conformance.CoreFactEmission, 0, len(manifest.Spec.CollectorKinds))
		for _, collectorKind := range manifest.Spec.CollectorKinds {
			emissions = append(emissions, conformance.CoreFactEmission{
				CollectorKind:  collectorKind,
				SchemaVersions: append([]string(nil), family.SchemaVersions...),
			})
		}
		facts = append(facts, conformance.CoreFactAuthorization{
			Kind:             family.Kind,
			Emissions:        emissions,
			ReducerPhases:    []string{registryReducerPhase(family.Kind)},
			PayloadSchemaRef: family.PayloadSchemaRef,
		})
	}
	return &conformance.CoreFactContext{
		ComponentID:      manifest.Metadata.ID,
		ComponentVersion: manifest.Metadata.Version,
		Facts:            facts,
	}
}

// payloadSchemas resolves the manifest's payloadSchemaRef entries from the
// pinned fixture pack, exactly as the host does before it accepts a result.
func payloadSchemas(t *testing.T, manifest conformance.Manifest) map[string]json.RawMessage {
	t.Helper()
	schemas := map[string]json.RawMessage{}
	for _, family := range manifest.Spec.EmittedFacts {
		if family.PayloadSchemaRef == "" {
			continue
		}
		schema, ok := fixturepack.SchemaFor(family.PayloadSchemaRef)
		if !ok {
			t.Fatalf("pinned fixture pack has no schema for %q", family.PayloadSchemaRef)
		}
		schemas[family.Kind] = schema
	}
	return schemas
}

func hasFinding(report conformance.Report, code conformance.FindingCode) bool {
	for _, finding := range report.Findings {
		if finding.Code == code {
			return true
		}
	}
	return false
}

// factsByKind groups result facts by kind.
func factsByKind(result sdk.Result) map[string][]sdk.Fact {
	grouped := map[string][]sdk.Fact{}
	for _, fact := range result.Facts {
		grouped[fact.Kind] = append(grouped[fact.Kind], fact)
	}
	return grouped
}
