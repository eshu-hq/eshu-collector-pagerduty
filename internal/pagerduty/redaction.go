// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"net/url"
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// strictSourceURI returns raw stripped of userinfo, all query parameters, and
// fragments (retaining scheme://host/path only), or "" when raw is not an
// absolute URL. Use for sanitized_html_url, sanitized_source_url, and
// incident.alert source_ref.uri so non-blocklisted query keys cannot leak
// credentials or PII.
func strictSourceURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// safeSourceURI returns raw without userinfo, fragment, sensitive/PII query
// keys, or query parameters carrying credential/PII values, or "" when raw is
// not an absolute URL.
func safeSourceURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	query := parsed.Query()
	for key, values := range query {
		if sensitiveQueryKey(key) || sensitiveQueryValue(values) {
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// sensitiveQueryKey reports whether a query key may carry a credential,
// webhook/session secret, or personal contact detail. The explicit list
// extends the in-tree list; the SDK predicate is added so a URI this package
// emits can never fail the SDK result validator's own query-key rule (a
// failure there would terminal-fail the whole claim).
func sensitiveQueryKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "access_token", "api_key", "apikey", "auth", "authorization", "bearer",
		"code", "contact", "cookie", "email", "hmac", "hook", "integration_key",
		"jwt", "key", "mobile", "passwd", "password", "phone", "routing_key",
		"secret", "session", "sig", "signature", "sms", "tel", "token", "webhook":
		return true
	default:
		return sdk.IsSensitiveKeyName(key)
	}
}

// sensitiveQueryValue reports whether any value for a query parameter matches
// credential, opaque-secret, email, phone, or SMS patterns.
func sensitiveQueryValue(values []string) bool {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if credentialKVPattern.MatchString(trimmed) ||
			bearerPattern.MatchString(trimmed) ||
			secretTokenPattern.MatchString(trimmed) ||
			hexSecretValuePattern.MatchString(trimmed) ||
			emailPattern.MatchString(trimmed) ||
			phonePattern.MatchString(trimmed) ||
			smsTokenPattern.MatchString(trimmed) {
			return true
		}
	}
	return false
}
