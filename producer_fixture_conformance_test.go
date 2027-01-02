// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

const (
	producerFixturePath    = "testdata/contract-fixture.json"
	producerFixturePinPath = "testdata/contract-fixture.pin.json"
)

// TestProducerFixtureConformance proves deterministic, share-safe producer
// fixture emission across all fifteen declared PagerDuty fact kinds in a single
// end-to-end Handler.Handle run against a deterministic local HTTP server, and
// verifies the committed fixture and SHA-256 pin against drift.
func TestProducerFixtureConformance(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	contract := Contract()
	schemas := payloadSchemas(t, manifest)

	baseHandler := newFixtureHandler(t, "basic")
	// Serve the full basic account fixture while returning 403 on one optional
	// service-dependency endpoint so a single live Handler.Handle run emits
	// incident_routing.coverage_warning alongside the other fourteen fact kinds.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/service_dependencies/technical_services/PSVC2" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"Access Denied","code":2010}}`))
			return
		}
		baseHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	cfg := testConfig(server.URL, map[string]any{
		"config_validation_enabled": true,
		"source_uri":                "https://pagerduty.example.test",
	})
	handler := testHandler(server.Client())

	collect := func() (sdk.Result, error) {
		result, summary := handler.Handle(context.Background(), testRequest(cfg))
		if result.State != sdk.ResultComplete && result.State != sdk.ResultPartial {
			return sdk.Result{}, fmt.Errorf(
				"Handle() state = %q (failure class %q), want complete or partial",
				result.State,
				summary.FailureClass,
			)
		}
		for i := range result.Statuses {
			if result.Statuses[i].SourceLatencyMS < 0 {
				return sdk.Result{}, fmt.Errorf("statuses[%d].SourceLatencyMS = %d, want >= 0", i, result.Statuses[i].SourceLatencyMS)
			}
			result.Statuses[i].SourceLatencyMS = 0
		}
		return result, nil
	}

	opts := conformance.VerifyProducerFixtureOptions{
		ProducerFixtureOptions: conformance.ProducerFixtureOptions{
			PayloadSchemas:    schemas,
			Contract:          &contract,
			Manifest:          &manifest,
			CoreFacts:         coreFactContextForManifest(manifest),
			ReservedFactKinds: FactKinds(),
			HostRewrites: map[string]string{
				server.URL:        "https://pagerduty.example.test",
				"example.invalid": "example.test",
			},
			EnforcePlaceholderHosts: true,
		},
		Collect: collect,
	}

	update := os.Getenv("ESHU_UPDATE_PRODUCER_FIXTURE") == "1"
	var committedPin conformance.ProducerFixturePin
	if !update {
		committedJSON, err := os.ReadFile(producerFixturePath)
		if err != nil {
			t.Fatalf("read %s: %v (run ESHU_UPDATE_PRODUCER_FIXTURE=1 go test -run TestProducerFixtureConformance ./... to generate)", producerFixturePath, err)
		}
		pinRaw, err := os.ReadFile(producerFixturePinPath)
		if err != nil {
			t.Fatalf("read %s: %v (run ESHU_UPDATE_PRODUCER_FIXTURE=1 go test -run TestProducerFixtureConformance ./... to generate)", producerFixturePinPath, err)
		}
		if err := json.Unmarshal(pinRaw, &committedPin); err != nil {
			t.Fatalf("unmarshal %s: %v", producerFixturePinPath, err)
		}
		opts.CommittedJSON = committedJSON
		opts.CommittedSHA256 = committedPin.SHA256
	}

	artifact, err := conformance.VerifyProducerFixture(opts)
	if err != nil {
		t.Fatalf("VerifyProducerFixture() error = %v", err)
	}

	wantKinds := make([]string, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		wantKinds = append(wantKinds, family.Kind)
	}
	slices.Sort(wantKinds)
	if !slices.Equal(artifact.FactKinds, wantKinds) {
		t.Fatalf("artifact.FactKinds = %v, want %v", artifact.FactKinds, wantKinds)
	}

	if update {
		writeProducerFixtureFiles(t, artifact)
		return
	}

	if committedPin.SchemaVersion != conformance.ProducerFixturePinSchemaVersion {
		t.Fatalf("pin.SchemaVersion = %q, want %q", committedPin.SchemaVersion, conformance.ProducerFixturePinSchemaVersion)
	}
	if committedPin.FixturePath != producerFixturePath {
		t.Fatalf("pin.FixturePath = %q, want %q", committedPin.FixturePath, producerFixturePath)
	}
	if committedPin.FactCount != artifact.FactCount {
		t.Fatalf("pin.FactCount = %d, want %d", committedPin.FactCount, artifact.FactCount)
	}
	if !slices.Equal(committedPin.FactKinds, artifact.FactKinds) {
		t.Fatalf("pin.FactKinds = %v, want %v", committedPin.FactKinds, artifact.FactKinds)
	}
	if committedPin.SHA256 != artifact.SHA256 {
		t.Fatalf("pin.SHA256 = %q, want %q", committedPin.SHA256, artifact.SHA256)
	}
}

func writeProducerFixtureFiles(t *testing.T, artifact conformance.ProducerFixtureArtifact) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(producerFixturePath), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(producerFixturePath), err)
	}
	if err := os.WriteFile(producerFixturePath, artifact.CanonicalJSON, 0o600); err != nil {
		t.Fatalf("write %s: %v", producerFixturePath, err)
	}
	pinBytes, err := json.MarshalIndent(artifact.Pin(producerFixturePath), "", "  ")
	if err != nil {
		t.Fatalf("marshal pin: %v", err)
	}
	pinBytes = append(pinBytes, '\n')
	if err := os.WriteFile(producerFixturePinPath, pinBytes, 0o600); err != nil {
		t.Fatalf("write %s: %v", producerFixturePinPath, err)
	}
}
