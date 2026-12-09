// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"strings"
	"testing"
)

func TestSanitizePointOfContactAndDisplayName(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain display name", "Jane Doe", "Jane Doe"},
		{"blank", "   ", ""},
		{"email only", "canary@private.example", ""},
		{"phone only", "+1-555-0199", ""},
		{"sms only", "sms-canary", ""},
		{"label only", "email", ""},
		{"name with email phone and sms", "Jane Doe (canary@private.example, +1-555-0199, sms-canary)", "Jane Doe"},
		{"name with mailto and tel", "Alice Smith <mailto:canary@private.example> tel:+1-555-0199", "Alice Smith"},
		{"name with trailing label", "Bob Ops - phone: +1-555-0199", "Bob Ops"},
		{"name with sms colon", "Carol SRE (sms: +1-555-0199)", "Carol SRE"},
		{"name with secret token", "Ops pd-secret-routing-key-canary", "Ops"},
		{"E.164 US phone only", "+14155550199", ""},
		{"E.164 UK phone only", "+447700900123", ""},
		{"international grouped UK phone", "Dana Ops (+44 7700 900123)", "Dana Ops"},
		{"tel E.164 URI with name", "Eve OnCall tel:+14155550199", "Eve OnCall"},
		{"email and E.164 phone only", "canary@private.example +14155550199 tel:+447700900123", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizePointOfContact(tc.in)
			if got != tc.want {
				t.Errorf("sanitizePointOfContact(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, canary := range []string{"canary@private.example", "+1-555-0199", "+14155550199", "+447700900123", "+44 7700 900123", "sms-canary", "pd-secret-routing-key-canary"} {
				if strings.Contains(got, canary) {
					t.Errorf("sanitizePointOfContact(%q) leaked canary %q in %q", tc.in, canary, got)
				}
			}
		})
	}
}

func TestSanitizePhonePreservesTimestampsAndPagerDutyIDs(t *testing.T) {
	t.Parallel()

	in := "Incident PINC12345 on P1ABCDE at 2026-10-20T10:00:00Z (2026-10-20T10:00:00.123456Z, 2026-10-20T10:00:00+02:00) call +14155550199 or +447700900123 or +44 7700 900123 or tel:+14155550199"
	got := sanitizeAlertText(in)
	for _, keep := range []string{"PINC12345", "P1ABCDE", "2026-10-20T10:00:00Z", "2026-10-20T10:00:00.123456Z", "2026-10-20T10:00:00+02:00"} {
		if !strings.Contains(got, keep) {
			t.Errorf("sanitizeAlertText corrupted %q in %q", keep, got)
		}
	}
	for _, drop := range []string{"+14155550199", "+447700900123", "+44 7700 900123", "tel:+14155550199"} {
		if strings.Contains(got, drop) {
			t.Errorf("sanitizeAlertText leaked phone %q in %q", drop, got)
		}
	}
}

func TestSanitizeAlertTextAndKey(t *testing.T) {
	t.Parallel()

	raw := "Alert on https://grafana.example.invalid/p?token=secret&env=prod routing_key=pd-secret-routing-key-canary Bearer abc123 contact canary@private.example +1-555-0199 sms-canary"
	got := sanitizeAlertText(raw, "EXACT-SECRET-VALUE")
	for _, canary := range []string{"token=secret", "pd-secret-routing-key-canary", "abc123", "canary@private.example", "+1-555-0199", "sms-canary"} {
		if strings.Contains(got, canary) {
			t.Errorf("sanitizeAlertText leaked %q in %q", canary, got)
		}
	}
	if !strings.Contains(got, "https://grafana.example.invalid/p?env=prod") {
		t.Errorf("sanitizeAlertText lost non-secret URL in %q", got)
	}
	if sanitizeAlertText("   ") != "" {
		t.Error("blank text should stay blank")
	}
	if got := sanitizeAlertText("key=EXACT-SECRET-VALUE", "EXACT-SECRET-VALUE"); strings.Contains(got, "EXACT-SECRET-VALUE") {
		t.Errorf("explicit secret leaked: %q", got)
	}
	if got := sanitizeAlertText("bad url https://[::1"); strings.Contains(got, "[::1") {
		t.Errorf("unparseable url should be redacted, got %q", got)
	}

	if got := sanitizeAlertKey("checkout-high-5xx"); got != "checkout-high-5xx" {
		t.Errorf("valid alert key = %q, want checkout-high-5xx", got)
	}
	for _, bad := range []string{
		"",
		"pd-secret-routing-key-canary",
		"token=xyz",
		"my-secret-key",
		"canary@private.example",
		"+1-555-0199",
		"sms-canary",
	} {
		if got := sanitizeAlertKey(bad); got != "" {
			t.Errorf("sanitizeAlertKey(%q) = %q, want empty", bad, got)
		}
	}
}
