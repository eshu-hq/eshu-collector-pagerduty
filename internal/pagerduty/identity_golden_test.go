// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema/identity"
)

// goldenDigests are the persisted-identity digests the in-tree facts.StableID
// in eshu-hq/eshu produces. "documentation section", "aws resource", and
// "empty identity" are the independently derived digests the in-tree
// derivation-bytes test asserts; the rest are identities this collector
// derives. The ids are persisted graph identity, so drift in the shared
// identity.StableID would orphan nodes written under the old id.
var goldenDigests = map[string]string{
	"documentation section": "c02b58aad94108e01009dae9e17f789aa644aafa58d28780cbc803aa3d3da6fc",
	"aws resource":          "0d30a784e7a8eeefa058bc98a048eb56659409ad2cf2bc18284c2da969548301",
	"empty identity":        "0d9d6eec7c0474da6346f8c0827ac4813a7846b2d667af98676a1dd156f8db62",
	"incident record":       "bd374e1e6d9160ddd98779e6edb84fa15f3f213d628010e86fe88fb113def4a1",
	"change record":         "3b471d0add73951fbf039fcee81bfde2b5be000ecf5da1e5f7714762ff3b497a",
	"observed service":      "0e0d5f4a3e5248346acc1c2fb83cb5d9d6fedb29133a88113dadbd46f481fbc6",
	"observed integration":  "374bd2ab736af3b367df16d4554f962a0b86411bf0f95a6a8ed0263a7a59c145",
	"lifecycle event":       "bcd8bff0efb9f34f135e724861f617d03d324afd82fe0a1dccd829de77dec148",
	"coverage warning":      "38d5abf7a53d179c39abc0d7d35447650ca9f9702512ec50e888fcec305e095a",
	"time and slices":       "5e3ea965dcbc6c4f549d2f4ed9594299d8caf88748177d6b67efd90e522d4501",
	"freshness":             "526ab746b189244a8ccaf687ba952f6be7ce46f031bca922d8172efe8a1d3827",
}

// goldenInputs returns the fact type and identity that produce each golden.
func goldenInputs() map[string]struct {
	factType string
	identity map[string]any
} {
	account := func(providerID string) map[string]any {
		return map[string]any{"provider": "pagerduty", "scope_id": "pagerduty:acct-1", "provider_id": providerID}
	}
	type input = struct {
		factType string
		identity map[string]any
	}
	return map[string]input{
		"documentation section": {"documentation_section", map[string]any{
			"document_id": "doc:confluence:12345", "revision_id": "17", "section_id": "section:deployment",
		}},
		"aws resource": {"aws_resource", map[string]any{
			"account_id": "111122223333", "arn": "arn:aws:s3:::example-bucket", "region": "us-east-1",
		}},
		"empty identity":       {"empty_identity", map[string]any{}},
		"incident record":      {"incident.record", account("PINC1")},
		"change record":        {"change.record", account("PCHG1")},
		"observed service":     {"incident_routing.observed_pagerduty_service", account("PSVC1")},
		"observed integration": {"incident_routing.observed_pagerduty_integration", account("PSVC1:PINT1")},
		"lifecycle event": {"incident.lifecycle_event", map[string]any{
			"provider": "pagerduty", "scope_id": "pagerduty:acct-1", "incident_id": "PINC1", "event_id": "PLOG1",
		}},
		"coverage warning": {"incident_routing.coverage_warning", map[string]any{
			"provider": "pagerduty", "scope_id": "pagerduty:acct-1",
			"resource_class": "service", "resource_id": "PSVC9", "reason": "truncated",
		}},
		"time and slices": {"time.case", map[string]any{
			"at":   time.Date(2026, 1, 2, 3, 4, 5, 6, time.FixedZone("x", 3600)),
			"list": []string{"a", "b"},
			"any":  []any{"c", map[string]any{"d": 1}},
		}},
		"freshness": {"pagerduty.collection.freshness", map[string]any{
			"envelopes": []string{`{"a":1}`, `{"b":2}`},
		}},
	}
}

// TestSharedStableIDMatchesInTreeGoldens pins the published identity.StableID
// to every golden digest above.
func TestSharedStableIDMatchesInTreeGoldens(t *testing.T) {
	t.Parallel()

	inputs := goldenInputs()
	if len(inputs) != len(goldenDigests) {
		t.Fatalf("%d inputs for %d goldens", len(inputs), len(goldenDigests))
	}
	for name, want := range goldenDigests {
		in, ok := inputs[name]
		if !ok {
			t.Fatalf("golden %q has no input", name)
		}
		if got := identity.StableID(in.factType, in.identity); got != want {
			t.Errorf("identity.StableID(%q) = %q, want %q", in.factType, got, want)
		}
	}
}

// TestSharedStableIDIgnoresMapOrder proves map iteration order cannot leak
// into the id.
func TestSharedStableIDIgnoresMapOrder(t *testing.T) {
	t.Parallel()

	forward := identity.StableID("k", map[string]any{"a": "1", "b": "2", "c": "3"})
	reverse := identity.StableID("k", map[string]any{"c": "3", "b": "2", "a": "1"})
	if forward != reverse {
		t.Fatalf("StableID is order sensitive: %q != %q", forward, reverse)
	}
}
