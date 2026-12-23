// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedIncidentQuery struct {
	Active bool
	Query  url.Values
}

type sortingIncidentStub struct {
	*httptest.Server
	mu      sync.Mutex
	queries []recordedIncidentQuery
}

func (s *sortingIncidentStub) incidentQueries() []recordedIncidentQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedIncidentQuery, len(s.queries))
	copy(out, s.queries)
	return out
}

type stubIncident struct {
	ID             string    `json:"id"`
	IncidentNumber int64     `json:"incident_number"`
	Title          string    `json:"title"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func makeStubIncidents(prefix string, count int, status string) []stubIncident {
	base := time.Date(2026, 10, 20, 6, 0, 0, 0, time.UTC)
	items := make([]stubIncident, 0, count)
	for i := 1; i <= count; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		items = append(items, stubIncident{
			ID:             fmt.Sprintf("%s%04d", prefix, i),
			IncidentNumber: int64(i),
			Title:          fmt.Sprintf("incident %d", i),
			Status:         status,
			CreatedAt:      ts,
			UpdatedAt:      ts,
		})
	}
	return items
}

// newSortingIncidentStub simulates PagerDuty REST API v2 GET /incidents:
// when sort_by is omitted it orders by incident_number:asc (oldest first),
// when sort_by=created_at:desc it orders newest first, and when limit is
// omitted it applies PagerDuty's default page size of 25.
func newSortingIncidentStub(t *testing.T, windowed, active []stubIncident) *sortingIncidentStub {
	t.Helper()
	stub := &sortingIncidentStub{}
	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/incidents" {
			_, _ = w.Write([]byte(`{"more":false,"log_entries":[],"change_events":[],"alerts":[]}`))
			return
		}
		q := r.URL.Query()
		isActive := len(q["statuses[]"]) > 0
		stub.mu.Lock()
		stub.queries = append(stub.queries, recordedIncidentQuery{Active: isActive, Query: q})
		stub.mu.Unlock()

		src := windowed
		if isActive {
			src = active
		}
		ordered := append([]stubIncident(nil), src...)
		switch q.Get("sort_by") {
		case "created_at:desc":
			sort.Slice(ordered, func(i, j int) bool {
				return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
			})
		default:
			// PagerDuty REST API v2 defaults to incident_number:asc (oldest first).
			sort.Slice(ordered, func(i, j int) bool {
				return ordered[i].IncidentNumber < ordered[j].IncidentNumber
			})
		}

		// PagerDuty REST API v2 defaults limit to 25 when omitted.
		pageSize := 25
		if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
			parsed, err := strconv.Atoi(rawLimit)
			if err != nil || parsed <= 0 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid limit"}`))
				return
			}
			if parsed > 100 {
				parsed = 100
			}
			pageSize = parsed
		}

		offset := 0
		if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
			parsed, err := strconv.Atoi(rawOffset)
			if err != nil || parsed < 0 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid offset"}`))
				return
			}
			offset = parsed
		}
		if offset > len(ordered) {
			offset = len(ordered)
		}
		end := min(offset+pageSize, len(ordered))
		page := ordered[offset:end]
		more := end < len(ordered)

		resp := struct {
			More      bool           `json:"more"`
			Incidents []stubIncident `json:"incidents"`
		}{
			More:      more,
			Incidents: page,
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(stub.Close)
	return stub
}

func newDirectTestClient(t *testing.T, baseURL string, httpClient *http.Client) *Client {
	t.Helper()
	client, err := NewClient(ClientConfig{
		BaseURL: baseURL,
		Token:   "SYNTHETIC-TOKEN",
		Client:  httpClient,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.limiter = nil
	return client
}

func TestIncidentListRequestsSortNewestFirstAndExplicitLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		target    TargetConfig
		wantLimit string
	}{
		{
			name:      "default incident_limit sends limit=100",
			target:    TargetConfig{},
			wantLimit: "100",
		},
		{
			name:      "default incident_limit shrinks to remaining max_records below 100",
			target:    TargetConfig{PaginationMaxRecords: 40},
			wantLimit: "40",
		},
		{
			name:      "explicit incident_limit is honored",
			target:    TargetConfig{IncidentLimit: 25},
			wantLimit: "25",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stub := newSortingIncidentStub(t, makeStubIncidents("PW", 1, "resolved"), makeStubIncidents("PA", 1, "triggered"))
			client := newDirectTestClient(t, stub.URL, stub.Client())

			if _, err := client.CollectIncidentEvidence(context.Background(), tc.target, testWindow); err != nil {
				t.Fatalf("CollectIncidentEvidence() error = %v", err)
			}

			queries := stub.incidentQueries()
			if len(queries) != 2 {
				t.Fatalf("incident query count = %d, want 2 (windowed + active)", len(queries))
			}
			var sawWindowed, sawActive bool
			for _, q := range queries {
				if q.Active {
					sawActive = true
				} else {
					sawWindowed = true
				}
				if got := q.Query.Get("sort_by"); got != "created_at:desc" {
					t.Errorf("active=%t sort_by = %q, want %q", q.Active, got, "created_at:desc")
				}
				if got := q.Query.Get("limit"); got != tc.wantLimit {
					t.Errorf("active=%t limit = %q, want %q", q.Active, got, tc.wantLimit)
				}
			}
			if !sawWindowed || !sawActive {
				t.Fatalf("sawWindowed=%t sawActive=%t, want both true", sawWindowed, sawActive)
			}
		})
	}
}

func TestIncidentListDefaultBudgetCollects1000IncidentsNewestFirst(t *testing.T) {
	t.Parallel()

	windowed := makeStubIncidents("PW", 1000, "resolved")
	active := makeStubIncidents("PA", 1000, "triggered")
	stub := newSortingIncidentStub(t, windowed, active)
	client := newDirectTestClient(t, stub.URL, stub.Client())
	bounds := paginationBoundsForTarget(TargetConfig{})

	gotWindowed, wPages, wTrunc, err := client.listIncidents(context.Background(), TargetConfig{}, testWindow, bounds)
	if err != nil {
		t.Fatalf("listIncidents() error = %v", err)
	}
	if len(gotWindowed) != 1000 || wPages != 10 || wTrunc {
		t.Fatalf("listIncidents() len=%d pages=%d truncated=%t, want 1000/10/false", len(gotWindowed), wPages, wTrunc)
	}
	if gotWindowed[0].ID != "PW1000" || gotWindowed[999].ID != "PW0001" {
		t.Fatalf("windowed order first/last = %s/%s, want PW1000/PW0001", gotWindowed[0].ID, gotWindowed[999].ID)
	}

	gotActive, aPages, aTrunc, err := client.listActiveIncidents(context.Background(), TargetConfig{}, bounds)
	if err != nil {
		t.Fatalf("listActiveIncidents() error = %v", err)
	}
	if len(gotActive) != 1000 || aPages != 10 || aTrunc {
		t.Fatalf("listActiveIncidents() len=%d pages=%d truncated=%t, want 1000/10/false", len(gotActive), aPages, aTrunc)
	}
	if gotActive[0].ID != "PA1000" || gotActive[999].ID != "PA0001" {
		t.Fatalf("active order first/last = %s/%s, want PA1000/PA0001", gotActive[0].ID, gotActive[999].ID)
	}

	for _, q := range stub.incidentQueries() {
		if q.Query.Get("sort_by") != "created_at:desc" || q.Query.Get("limit") != "100" {
			t.Fatalf("unexpected query params active=%t: %v", q.Active, q.Query)
		}
	}
}

func TestIncidentPaginationTruncationRetainsNewestAndEmitsWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		windowed   []stubIncident
		active     []stubIncident
		target     TargetConfig
		wantIDs    []string
		wantLimits []string
	}{
		{
			name:       "max_pages truncation on windowed incidents keeps newest",
			windowed:   makeStubIncidents("PW", 5, "resolved"),
			target:     TargetConfig{IncidentLimit: 2, PaginationMaxPages: 2},
			wantIDs:    []string{"PW0005", "PW0004", "PW0003", "PW0002"},
			wantLimits: []string{"2", "2"},
		},
		{
			name:       "max_records truncation with default incident_limit keeps newest",
			windowed:   makeStubIncidents("PW", 5, "resolved"),
			target:     TargetConfig{PaginationMaxRecords: 3},
			wantIDs:    []string{"PW0005", "PW0004", "PW0003"},
			wantLimits: []string{"3"},
		},
		{
			name:       "max_records truncation across pages shrinks final limit and keeps newest",
			windowed:   makeStubIncidents("PW", 5, "resolved"),
			target:     TargetConfig{IncidentLimit: 2, PaginationMaxRecords: 3},
			wantIDs:    []string{"PW0005", "PW0004", "PW0003"},
			wantLimits: []string{"2", "1"},
		},
		{
			name:       "max_pages truncation on active open incidents keeps newest",
			active:     makeStubIncidents("PA", 5, "triggered"),
			target:     TargetConfig{IncidentLimit: 2, PaginationMaxPages: 2},
			wantIDs:    []string{"PA0005", "PA0004", "PA0003", "PA0002"},
			wantLimits: []string{"2", "2"},
		},
		{
			name:       "max_records truncation on active open incidents keeps newest",
			active:     makeStubIncidents("PA", 5, "triggered"),
			target:     TargetConfig{PaginationMaxRecords: 3},
			wantIDs:    []string{"PA0005", "PA0004", "PA0003"},
			wantLimits: []string{"3"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stub := newSortingIncidentStub(t, tc.windowed, tc.active)
			client := newDirectTestClient(t, stub.URL, stub.Client())

			result, err := client.CollectIncidentEvidence(context.Background(), tc.target, testWindow)
			if err != nil {
				t.Fatalf("CollectIncidentEvidence() error = %v", err)
			}
			gotIDs := make([]string, 0, len(result.Incidents))
			for _, inc := range result.Incidents {
				gotIDs = append(gotIDs, inc.ID)
			}
			if !reflect.DeepEqual(gotIDs, tc.wantIDs) {
				t.Fatalf("retained incident IDs = %v, want %v (newest first)", gotIDs, tc.wantIDs)
			}
			if !result.Truncated {
				t.Fatal("Truncated = false, want true")
			}
			wantWarnings := []string{"incident//truncated"}
			if got := warningKeys(result.Warnings); !reflect.DeepEqual(got, wantWarnings) {
				t.Fatalf("warnings = %v, want %v", got, wantWarnings)
			}

			// Verify query limits on the populated endpoint (windowed or active).
			expectActive := len(tc.windowed) == 0
			var gotLimits []string
			for _, q := range stub.incidentQueries() {
				if q.Active == expectActive {
					gotLimits = append(gotLimits, q.Query.Get("limit"))
				}
			}
			if !reflect.DeepEqual(gotLimits, tc.wantLimits) {
				t.Fatalf("request limits = %v, want %v", gotLimits, tc.wantLimits)
			}
		})
	}
}
