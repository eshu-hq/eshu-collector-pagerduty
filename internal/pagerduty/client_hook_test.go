// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type hookCtxKey struct{}

// hookDoer records whether the StartRequest hook bracketed the HTTP call:
// the hook must have started (and its context must reach the request)
// before Do runs, and the end function must fire only after Do returns.
type hookDoer struct {
	status     int
	started    *bool
	ended      *bool
	sawMarker  bool
	endWasLate bool
}

func (d *hookDoer) Do(req *http.Request) (*http.Response, error) {
	d.sawMarker = req.Context().Value(hookCtxKey{}) == "span-ctx"
	d.endWasLate = *d.started && !*d.ended
	recorder := httptest.NewRecorder()
	recorder.Header().Set("Content-Type", "application/json")
	recorder.WriteHeader(d.status)
	_, _ = recorder.Write([]byte(`{"more":false,"incidents":[]}`))
	resp := recorder.Result()
	resp.Request = req
	return resp, nil
}

// TestStartRequestBracketsDoJSON proves the StartRequest hook wraps the
// whole HTTP exchange with the bounded operation token and receives the
// final status code, on success and on an HTTP failure, and that a nil end
// function is tolerated.
func TestStartRequestBracketsDoJSON(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"success", http.StatusOK, false},
		{"http failure", http.StatusUnauthorized, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			started, ended := false, false
			var gotOperation string
			gotStatus := -1
			doer := &hookDoer{status: tc.status, started: &started, ended: &ended}
			client, err := NewClient(ClientConfig{
				BaseURL: "https://api.example.invalid",
				Token:   "SYNTHETIC-TOKEN",
				Client:  doer,
				StartRequest: func(ctx context.Context, operation string) (context.Context, func(int)) {
					started = true
					gotOperation = operation
					return context.WithValue(ctx, hookCtxKey{}, "span-ctx"), func(statusCode int) {
						ended = true
						gotStatus = statusCode
					}
				},
			})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			var decoded incidentListResponse
			err = client.getJSON(context.Background(), "/incidents", nil, &decoded)
			if tc.wantErr && err == nil {
				t.Fatal("getJSON() error = nil, want HTTP failure")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("getJSON() error = %v", err)
			}
			if !started || !ended {
				t.Fatalf("hook started=%t ended=%t, want both", started, ended)
			}
			if !doer.sawMarker {
				t.Error("request context missing StartRequest marker; hook context not propagated")
			}
			if !doer.endWasLate {
				t.Error("end function fired before Do returned; hook does not bracket the exchange")
			}
			if gotOperation != "list_incidents" {
				t.Errorf("operation = %q, want list_incidents", gotOperation)
			}
			if gotStatus != tc.status {
				t.Errorf("end status = %d, want %d", gotStatus, tc.status)
			}
		})
	}

	t.Run("nil end function", func(t *testing.T) {
		t.Parallel()

		started, ended := false, false
		doer := &hookDoer{status: http.StatusOK, started: &started, ended: &ended}
		client, err := NewClient(ClientConfig{
			BaseURL: "https://api.example.invalid",
			Token:   "SYNTHETIC-TOKEN",
			Client:  doer,
			StartRequest: func(ctx context.Context, _ string) (context.Context, func(int)) {
				started = true
				return ctx, nil
			},
		})
		if err != nil {
			t.Fatalf("NewClient() error = %v", err)
		}
		var decoded incidentListResponse
		if err := client.getJSON(context.Background(), "/incidents", nil, &decoded); err != nil {
			t.Fatalf("getJSON() error = %v", err)
		}
		if !started {
			t.Fatal("StartRequest never invoked")
		}
	})
}
