// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"regexp"
	"strings"
	"testing"
)

// artifactImagePattern is the only artifact image shape the manifest may
// pin: this component's GHCR repository addressed by a full lowercase sha256
// content digest. The digest value is whatever the release pipeline
// published, so the test checks shape, not bytes.
var artifactImagePattern = regexp.MustCompile(`^ghcr\.io/eshu-hq/eshu-collector-pagerduty@sha256:[0-9a-f]{64}$`)

// wantReducerPhases are the reducer domains recorded in
// eshu-hq/eshu specs/fact-kind-registry.v1.yaml (verified at core commit
// 5ed4e88e42; Refs eshu-hq/eshu#13817): families.incident_context
// (incident.*, change.record) -> incident_repository_correlation and
// families.incident_routing -> incident_routing_materialization.
var wantReducerPhases = []string{"incident_repository_correlation", "incident_routing_materialization"}

// TestManifestReleaseProvenance proves releases are reproducible and the
// component manifest is valid: every artifact is digest-pinned, the manifest
// carries the supported core range and wire protocol, and every emitted fact
// family is versioned with declared confidence.
func TestManifestReleaseProvenance(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	if strings.TrimSpace(manifest.APIVersion) == "" || strings.TrimSpace(manifest.Kind) == "" {
		t.Fatal("manifest missing apiVersion/kind")
	}
	if strings.TrimSpace(manifest.Metadata.ID) == "" || strings.TrimSpace(manifest.Metadata.Version) == "" {
		t.Fatal("manifest missing metadata id/version")
	}
	if manifest.Metadata.ID != ComponentID {
		t.Fatalf("manifest id = %q, want %q", manifest.Metadata.ID, ComponentID)
	}
	if len(manifest.Spec.Artifacts) == 0 {
		t.Fatal("manifest declares no artifacts")
	}
	platforms := map[string]int{}
	for _, artifact := range manifest.Spec.Artifacts {
		if strings.TrimSpace(artifact.Platform) == "" {
			t.Fatalf("artifact image %q has no platform", artifact.Image)
		}
		platforms[artifact.Platform]++
		if platforms[artifact.Platform] > 1 {
			t.Fatalf("artifact platform %q is declared more than once", artifact.Platform)
		}
		if !artifactImagePattern.MatchString(artifact.Image) {
			t.Fatalf("artifact image %q is not ghcr.io/eshu-hq/eshu-collector-pagerduty@sha256:<64 lowercase hex>", artifact.Image)
		}
		if strings.HasSuffix(artifact.Image, "@sha256:"+strings.Repeat("0", 64)) {
			t.Fatalf("artifact image %q must not use the all-zero placeholder digest", artifact.Image)
		}
	}
	if strings.TrimSpace(manifest.Spec.CompatibleCore) == "" {
		t.Fatal("manifest missing compatibleCore")
	}
	if len(manifest.Spec.EmittedFacts) == 0 {
		t.Fatal("manifest declares no emitted facts")
	}
	for _, family := range manifest.Spec.EmittedFacts {
		if strings.TrimSpace(family.Kind) == "" {
			t.Fatal("emitted fact kind empty")
		}
		if len(family.SchemaVersions) == 0 {
			t.Fatalf("fact kind %q has no schema versions", family.Kind)
		}
		if len(family.SourceConfidence) == 0 {
			t.Fatalf("fact kind %q has no source confidence", family.Kind)
		}
	}
	// These kinds are core-owned and feed real reducers, so the consumer
	// contract names exactly their registry-derived reducer domains and never
	// the source_evidence_only:no_graph_truth phase.
	phases := manifest.Spec.ConsumerContracts.Reducer.Phases
	if len(phases) != len(wantReducerPhases) {
		t.Fatalf("manifest reducer phases = %q, want %q", phases, wantReducerPhases)
	}
	for i, phase := range wantReducerPhases {
		if phases[i] != phase {
			t.Fatalf("manifest reducer phases = %q, want %q", phases, wantReducerPhases)
		}
	}
	if strings.TrimSpace(manifest.Spec.Telemetry.MetricsPrefix) == "" {
		t.Fatal("manifest missing telemetry metrics prefix")
	}
}
