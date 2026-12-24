// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

// TestStatusPolicyClassifiesLikeTheCopiedHelper pins pagerDutyStatusPolicy to
// the decisions the copied internal/httpx made. A 3xx must stay terminal: the
// shared StatusPolicy treats it as retryable unless TerminalRedirects is set.
func TestStatusPolicyClassifiesLikeTheCopiedHelper(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status   int
		class    transport.FailureClass
		terminal bool
	}{
		{401, transport.FailureAuthDenied, true},
		{403, transport.FailureAuthDenied, true},
		{404, transport.FailureNotFound, true},
		{410, transport.FailureTerminal, true},
		{400, transport.FailureTerminal, true},
		{422, transport.FailureTerminal, true},
		{408, transport.FailureRateLimited, false},
		{409, transport.FailureRateLimited, false},
		{425, transport.FailureRateLimited, false},
		{429, transport.FailureRateLimited, false},
		{500, transport.FailureRetryable, false},
		{503, transport.FailureRetryable, false},
		{301, transport.FailureTerminal, true},
		{302, transport.FailureTerminal, true},
		{308, transport.FailureTerminal, true},
		{0, transport.FailureRetryable, false},
	}
	for _, test := range tests {
		got := pagerDutyStatusPolicy.ClassifyStatus(test.status)
		if got.Class != test.class || got.Terminal != test.terminal {
			t.Errorf("ClassifyStatus(%d) = %+v, want %s terminal=%t", test.status, got, test.class, test.terminal)
		}
	}
}

// TestClassifyProviderFailureKeepsRetryAfterAndOperation pins the failure the
// handler builds from a wrapped throttle response: class, retry guidance, the
// sanitized operation token, and the status code all survive the wrap.
func TestClassifyProviderFailureKeepsRetryAfterAndOperation(t *testing.T) {
	t.Parallel()

	httpErr := transport.HTTPError{Provider: "pagerduty", StatusCode: http.StatusTooManyRequests, RetryAfter: 9 * time.Second, Operation: "List Incidents/../x"}
	failure := transport.ClassifyProviderFailure("pagerduty", fmt.Errorf("outer: %w", httpErr), pagerDutyStatusPolicy, transport.FailureRetryable)
	if failure.FailureClass() != "rate_limited" || failure.TerminalFailure() || failure.RetryAfterDelay() != 9*time.Second {
		t.Fatalf("failure = %+v", failure)
	}
	if failure.FailureOperation() != "list_incidents____x" || failure.FailureStatusCode() != http.StatusTooManyRequests {
		t.Fatalf("operation/status = %q/%d", failure.FailureOperation(), failure.FailureStatusCode())
	}
}

// TestOversizedResponseClassifiesTerminal proves a body past the cap is
// terminal, so a retry does not download up to the cap again.
func TestOversizedResponseClassifiesTerminal(t *testing.T) {
	t.Parallel()

	failure := transport.ClassifyProviderFailure("pagerduty", fmt.Errorf("read: %w", transport.ErrResponseTooLarge), pagerDutyStatusPolicy, transport.FailureRetryable)
	if failure.FailureClass() != "terminal" || !failure.TerminalFailure() {
		t.Fatalf("oversized body classified %+v, want terminal", failure)
	}
}
