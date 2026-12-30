// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

// TestNewClientSetsDefaultHTTPTimeout pins that NewClient configures a default
// *http.Client with an explicit 30s timeout when Config.Client is nil.
func TestNewClientSetsDefaultHTTPTimeout(t *testing.T) {
	t.Parallel()

	client, err := NewClient(ClientConfig{Token: "SYNTHETIC-TOKEN"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	httpClient, ok := client.client.(*http.Client)
	if !ok {
		t.Fatalf("default client type = %T, want *http.Client", client.client)
	}
	if httpClient.Timeout != 30*time.Second {
		t.Fatalf("default *http.Client.Timeout = %v, want %v", httpClient.Timeout, 30*time.Second)
	}
}

// TestNewClientPassesExplicitDefaultHTTPTimeout pins that NewClient passes an
// explicit 30s timeout to transport.NoRedirectHTTPClient rather than relying on
// the transport's zero-value fallback. Not parallel because it swaps the
// package-level default-client constructor seam.
func TestNewClientPassesExplicitDefaultHTTPTimeout(t *testing.T) {
	orig := newDefaultHTTPClient
	t.Cleanup(func() { newDefaultHTTPClient = orig })

	var gotTimeout time.Duration
	called := false
	stub := &http.Client{Timeout: 30 * time.Second}
	newDefaultHTTPClient = func(timeout time.Duration) *http.Client {
		called = true
		gotTimeout = timeout
		return stub
	}

	client, err := NewClient(ClientConfig{Token: "SYNTHETIC-TOKEN"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if !called {
		t.Fatal("newDefaultHTTPClient was not called when ClientConfig.Client is nil")
	}
	if gotTimeout != 30*time.Second {
		t.Fatalf("newDefaultHTTPClient timeout = %v, want %v", gotTimeout, 30*time.Second)
	}
	if client.client != stub {
		t.Fatal("NewClient did not wire the client returned by newDefaultHTTPClient")
	}
}

// TestClientRefusesRedirectsThroughSharedTransport proves the default client
// (transport.NoRedirectHTTPClient) never sends a second request to the
// redirect target and surfaces the 3xx as a status HTTPError.
func TestClientRefusesRedirectsThroughSharedTransport(t *testing.T) {
	t.Parallel()

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetHits.Add(1) }))
	t.Cleanup(target.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	client, err := NewClient(ClientConfig{BaseURL: redirector.URL, Token: "SYNTHETIC-TOKEN"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	var out map[string]any
	err = client.getJSON(context.Background(), "/incidents", nil, &out)
	var httpErr transport.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusFound {
		t.Fatalf("getJSON() error = %v, want a 302 HTTPError", err)
	}
	if targetHits.Load() != 0 {
		t.Fatal("the redirect target was requested")
	}
}

// TestClientCapsResponseBodyExplicitly proves getJSON passes
// maxResponseBytes to the shared transport, whose zero value reads unbounded:
// a body past the cap fails with transport.ErrResponseTooLarge.
func TestClientCapsResponseBodyExplicitly(t *testing.T) {
	t.Parallel()

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"filler":"`)
		chunk := strings.Repeat("a", 1<<20)
		for range maxResponseBytes/(1<<20) + 2 {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, `"}`)
	}))
	t.Cleanup(oversized.Close)

	client, err := NewClient(ClientConfig{BaseURL: oversized.URL, Token: "SYNTHETIC-TOKEN", Client: oversized.Client()})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	var out map[string]any
	err = client.getJSON(context.Background(), "/incidents", nil, &out)
	if !errors.Is(err, transport.ErrResponseTooLarge) {
		t.Fatalf("getJSON() error = %v, want transport.ErrResponseTooLarge", err)
	}
}

// TestNewClientRejectsHostileBaseURLsWithoutEchoing proves the shared
// ParseBaseURL refuses credentials, non-http schemes, and malformed input, and
// never echoes the raw URL into the error.
func TestNewClientRejectsHostileBaseURLsWithoutEchoing(t *testing.T) {
	t.Parallel()

	bad := map[string]string{
		"no scheme":       "api.example.invalid",
		"no host":         "https://",
		"credentials":     "https://user:SECRET-PW@api.example.invalid",
		"file scheme":     "file:///etc/passwd",
		"ftp scheme":      "ftp://api.example.invalid",
		"control chars":   "https://api.example.invalid/\x7f",
		"bad port secret": "https://api.example.invalid:SECRET-PW",
	}
	for name, raw := range bad {
		_, err := NewClient(ClientConfig{BaseURL: raw, Token: "SYNTHETIC-TOKEN"})
		if err == nil {
			t.Errorf("%s: NewClient(%q) error = nil, want rejection", name, raw)
			continue
		}
		if strings.Contains(err.Error(), "SECRET-PW") {
			t.Errorf("%s: error echoes the URL: %v", name, err)
		}
	}
}
