// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"regexp"
	"strings"
)

var (
	// emailPattern matches mailto: links, angle-bracketed emails, and bare email addresses.
	emailPattern = regexp.MustCompile(`(?i)(?:mailto:)?<?[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}>?`)
	// phonePattern matches tel: URIs, E.164 compact numbers (+14155550199),
	// international multi-group numbers (+44 7700 900123), and North American
	// grouped numbers without matching RFC 3339 timestamps or PagerDuty IDs.
	phonePattern = regexp.MustCompile(`(?i)(?:\btel:\+?[\d(][\d\s.\-()]{6,}\d\b|\+\d{7,15}\b|\+\d{1,3}(?:[\s.\-]\(?\d{1,6}\)?|\(\d{1,4}\)[\s.\-]?\d{1,6}){1,4}[\s.\-]\d{3,6}\b|\+\d{1,3}(?:[\s.\-]\d{1,3}){4,5}\b|\(\d{2,4}\)[\s.\-]?\d{3,4}[\s.\-]\d{3,4}\b|\b\d{3}[\s.\-]\d{3}[\s.\-]\d{4}\b|\b\d{3}-\d{4}\b)`)
	// smsTokenPattern matches explicit SMS labels/tokens such as "sms-canary", "sms:+1...", "sms: +1...", or "sms=...".
	smsTokenPattern = regexp.MustCompile(`(?i)\bsms(?:\s*[:=\-]\s*[^\s,;)\]]+|\s+[^\s,;)\]]+)`)
	// credentialKVPattern matches inline secret/key/token assignments in free text.
	credentialKVPattern = regexp.MustCompile(`(?i)\b(?:integration_key|routing_key|webhook_secret|api_key|apikey|access_token|auth_token|client_secret|secret|password|passwd|token|authorization)\s*[:=]\s*["']?[^\s,"';)}\]]+["']?`)
	// bearerPattern matches Authorization header-style Bearer/Token schemes in free text.
	bearerPattern = regexp.MustCompile(`(?i)\b(?:bearer\s+[A-Za-z0-9._~+/=\-]+|token\s+token=[^\s,"';)}\]]+)`)
	// secretTokenPattern matches webhook secret prefixes (whsec_...) and hyphen/underscore secret tokens containing key/secret/token markers.
	secretTokenPattern = regexp.MustCompile(`(?i)\b(?:whsec_[A-Za-z0-9._\-]+|[A-Za-z0-9._\-]*(?:routing[_-]?key|integration[_-]?key|webhook[_-]?secret|api[_-]?key)[A-Za-z0-9._\-]*)\b`)
	// hexSecretValuePattern matches standalone 32+ hex opaque keys/secrets (such as PagerDuty 32-hex integration/routing keys).
	hexSecretValuePattern = regexp.MustCompile(`(?i)^[0-9a-f]{32,}$`)
	// inlineURLPattern locates http/https URLs inside text so credential query keys or userinfo are scrubbed.
	inlineURLPattern = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
	// emptyParensPattern removes empty parentheses/brackets left after stripping contact details.
	emptyParensPattern = regexp.MustCompile(`\(\s*(?:[,;/:\-|]\s*)*\)|\[\s*(?:[,;/:\-|]\s*)*\]|<\s*>`)
	// multiSpacePattern collapses repeated whitespace.
	multiSpacePattern = regexp.MustCompile(`\s{2,}`)
	// punctuationCleanup trims stray separators left behind when contact fragments are removed.
	sepRunPattern = regexp.MustCompile(`\s*[,;/|]\s*(?:[,;/|]\s*)+`)
)

// sanitizePointOfContact strips email addresses, phone numbers, and SMS
// patterns from a business-service point_of_contact so only a display name
// passes through. Returns "" if no display name remains.
func sanitizePointOfContact(raw string) string {
	return sanitizeDisplayName(raw)
}

// sanitizeDisplayName removes email addresses, phone numbers, SMS endpoints,
// and inline credentials so only safe human display names are emitted.
func sanitizeDisplayName(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	cleaned = emailPattern.ReplaceAllString(cleaned, "")
	cleaned = smsTokenPattern.ReplaceAllString(cleaned, "")
	cleaned = phonePattern.ReplaceAllString(cleaned, "")
	cleaned = credentialKVPattern.ReplaceAllString(cleaned, "")
	cleaned = bearerPattern.ReplaceAllString(cleaned, "")
	cleaned = secretTokenPattern.ReplaceAllString(cleaned, "")
	cleaned = emptyParensPattern.ReplaceAllString(cleaned, "")
	cleaned = sepRunPattern.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.Trim(cleaned, ",;:/|-()[]<>")
	cleaned = strings.TrimSpace(cleaned)
	// Strip a dangling trailing label like "phone" or "email" or "sms".
	for _, suffix := range []string{"email", "e-mail", "phone", "tel", "sms", "mobile", "cell"} {
		lower := strings.ToLower(cleaned)
		if lower == suffix {
			return ""
		}
		if strings.HasSuffix(lower, " "+suffix) {
			cleaned = strings.TrimSpace(cleaned[:len(cleaned)-len(suffix)])
			cleaned = strings.TrimRight(cleaned, ",;:/|-(")
			cleaned = strings.TrimSpace(cleaned)
		}
	}
	cleaned = multiSpacePattern.ReplaceAllString(cleaned, " ")
	return strings.TrimSpace(cleaned)
}

// sanitizeAlertText removes credentials, tokens, routing/integration keys,
// URL secrets, and personal contact details from alert summaries and labels.
func sanitizeAlertText(raw string, secrets ...string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}
	for _, secret := range secrets {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			cleaned = strings.ReplaceAll(cleaned, trimmed, "[redacted]")
		}
	}
	cleaned = inlineURLPattern.ReplaceAllStringFunc(cleaned, func(match string) string {
		if safe := safeSourceURI(match); safe != "" {
			return safe
		}
		return "[redacted]"
	})
	cleaned = scrubCredentials(cleaned)
	cleaned = emailPattern.ReplaceAllString(cleaned, "[redacted]")
	cleaned = smsTokenPattern.ReplaceAllString(cleaned, "[redacted]")
	cleaned = phonePattern.ReplaceAllString(cleaned, "[redacted]")
	cleaned = multiSpacePattern.ReplaceAllString(cleaned, " ")
	return strings.TrimSpace(cleaned)
}

// sanitizeAlertKey omits an alert deduplication key when it appears to carry
// credentials, secrets, or personal contact information.
func sanitizeAlertKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if credentialKVPattern.MatchString(trimmed) ||
		bearerPattern.MatchString(trimmed) ||
		secretTokenPattern.MatchString(trimmed) ||
		hexSecretValuePattern.MatchString(trimmed) ||
		emailPattern.MatchString(trimmed) ||
		smsTokenPattern.MatchString(trimmed) ||
		phonePattern.MatchString(trimmed) {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"secret", "password", "passwd", "token=", "apikey", "api_key", "routing_key", "integration_key", "bearer "} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	return trimmed
}

// sanitizeIntegrationText removes known provider keys and inline credential
// patterns from integration names and summaries.
func sanitizeIntegrationText(raw string, secrets ...string) string {
	return sanitizeAlertText(raw, secrets...)
}

func scrubCredentials(input string) string {
	out := credentialKVPattern.ReplaceAllString(input, "[redacted]")
	out = bearerPattern.ReplaceAllString(out, "[redacted]")
	out = secretTokenPattern.ReplaceAllString(out, "[redacted]")
	return out
}
