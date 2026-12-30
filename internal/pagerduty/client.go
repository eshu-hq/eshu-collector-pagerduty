// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

// DefaultAPIBaseURL is the public PagerDuty REST API origin used when a target
// configures no API base URL.
const DefaultAPIBaseURL = "https://api.pagerduty.com"

// incidentSortByNewestFirst requests newest incidents first from GET /incidents.
// PagerDuty REST API v2 defaults to incident_number:asc (oldest first), which
// would drop the newest incidents first if pagination hits a page or record cap.
const incidentSortByNewestFirst = "created_at:desc"

// defaultHTTPTimeout bounds every PagerDuty API request on the default client.
const defaultHTTPTimeout = 30 * time.Second

// newDefaultHTTPClient builds the default HTTP client for NewClient; tests may
// swap it to verify the explicit timeout passed to transport.NoRedirectHTTPClient.
var newDefaultHTTPClient = transport.NoRedirectHTTPClient

// maxResponseBytes bounds one decoded PagerDuty response body (16 MiB).
const maxResponseBytes int64 = 16 << 20

// safePathID admits the identifier shapes PagerDuty issues (for example
// "P1ABCDE"). Identifiers become URL path segments for per-incident and
// per-service reads, so a provider value such as ".." or one that contains a
// slash must never be interpolated into a request path.
var safePathID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ClientConfig configures the PagerDuty REST API reader.
type ClientConfig struct {
	// BaseURL is the API origin; blank selects DefaultAPIBaseURL.
	BaseURL string
	// Token is the PagerDuty REST API token. It is sent only in the
	// Authorization header and never appears in errors or facts.
	Token string
	// Client performs requests; nil selects a bounded client that does not
	// follow redirects.
	Client transport.HTTPDoer
	// Now provides the clock for fan-out deadline budget checks; nil selects
	// time.Now.
	Now func() time.Time
	// OnRequest is an optional observer called after each PagerDuty API call
	// with the bounded operation token and HTTP status code (0 on transport
	// failure).
	OnRequest func(operation string, statusCode int)
	// StartRequest is an optional hook invoked immediately before each
	// PagerDuty API call with the bounded operation token. It returns the
	// context the call runs under (for example carrying a pagerduty.api
	// span started here, so the span brackets the whole HTTP exchange) and
	// an end function the client calls right after the call with the HTTP
	// status code (0 on transport failure). A nil end function is ignored.
	StartRequest func(ctx context.Context, operation string) (context.Context, func(statusCode int))
}

// Client reads PagerDuty incidents, log entries, related change events, alerts,
// standalone change events, and optional live service/routing configuration
// through the PagerDuty REST API.
type Client struct {
	baseURL      *url.URL
	token        string
	client       transport.HTTPDoer
	nowFn        func() time.Time
	onRequest    func(operation string, statusCode int)
	startRequest func(ctx context.Context, operation string) (context.Context, func(statusCode int))
	// limiter paces every PagerDuty call at the shared request rate. Nil
	// disables pacing (unit tests cover logic; TestRateLimiter* covers the
	// bucket, and fanout tests opt out explicitly).
	limiter *requestLimiter

	vendorMu        sync.Mutex
	vendorLoaded    bool
	vendorTruncated bool
	vendorNames     map[string]string
}

// NewClient validates configuration and returns a PagerDuty REST client.
func NewClient(config ClientConfig) (*Client, error) {
	baseURL, err := transport.ParseBaseURL("pagerduty api", firstNonBlank(config.BaseURL, DefaultAPIBaseURL))
	if err != nil {
		return nil, err
	}
	// The token travels in a request header, so cleartext HTTP is allowed
	// only to a loopback host (a local test double or a sidecar proxy).
	if baseURL.Scheme == "http" && !isLoopbackHost(baseURL.Hostname()) {
		return nil, fmt.Errorf("pagerduty api base_url must use https unless the host is loopback")
	}
	token := strings.TrimSpace(config.Token)
	if token == "" {
		return nil, fmt.Errorf("pagerduty token is required")
	}
	client := config.Client
	if client == nil {
		client = newDefaultHTTPClient(defaultHTTPTimeout)
	}
	return &Client{
		baseURL:      baseURL,
		token:        token,
		client:       client,
		nowFn:        config.Now,
		onRequest:    config.OnRequest,
		startRequest: config.StartRequest,
		limiter:      newRequestLimiter(fanoutRequestsPerSecond, fanoutRateBurst),
	}, nil
}

func (c *Client) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CollectIncidentEvidence fetches one bounded PagerDuty incident evidence
// window. Each list endpoint (incidents, and per-incident log entries and
// related change events) follows PagerDuty's classic offset pagination up to
// the target's configured page and record bounds. CollectionResult.Truncated
// and a ConfigWarningTruncated coverage warning are set only when a bound was
// hit while the provider still had more pages, never when pagination
// exhausted naturally.
func (c *Client) CollectIncidentEvidence(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
) (CollectionResult, error) {
	bounds := paginationBoundsForTarget(target)
	incidents, pages, truncated, err := c.listIncidents(ctx, target, window, bounds)
	if err != nil {
		return CollectionResult{}, err
	}
	active, activePages, activeTruncated, err := c.listActiveIncidents(ctx, target, bounds)
	if err != nil {
		return CollectionResult{}, err
	}
	pages += activePages
	truncated = truncated || activeTruncated
	incidents = mergeIncidents(incidents, active)

	result := CollectionResult{
		Incidents:           incidents,
		LifecycleEvents:     map[string][]LifecycleEvent{},
		RelatedChangeEvents: map[string][]ChangeEvent{},
		Alerts:              map[string][]IncidentAlert{},
		PagesFetched:        pages,
	}
	if truncated {
		result.Truncated = true
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassIncident,
			Reason:        ConfigWarningTruncated,
		})
	}
	// A provider record without an ID cannot be keyed. Drop it and record the
	// gap as a bounded coverage warning instead of failing the whole claim.
	incidents, droppedIncidents := keepIdentified(incidents, func(i Incident) string { return i.ID })
	result.Incidents = incidents
	if droppedIncidents {
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassIncident,
			Reason:        ConfigWarningUnsupported,
		})
	}
	// The per-incident fan-out runs log-entry, change-event, and alert reads in
	// parallel across a bounded worker pool so a full-window incident list fits
	// the claim-deadline budget. Outcomes assemble in
	// incident order, preserving deterministic warning order.
	children, err := c.collectChildren(ctx, target, bounds, incidents)
	if err != nil {
		return CollectionResult{}, err
	}
	result.Incidents = children.Incidents
	result.LifecycleEvents = children.LifecycleEvents
	result.RelatedChangeEvents = children.RelatedChangeEvents
	result.Alerts = children.Alerts
	result.PagesFetched += children.PagesFetched
	result.DeadlineSkips += children.DeadlineSkips
	result.Warnings = append(result.Warnings, children.Warnings...)
	if children.Truncated {
		result.Truncated = true
	}

	c.collectStandaloneChanges(ctx, target, window, bounds, &result)
	return result, nil
}

func (c *Client) collectStandaloneChanges(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
	bounds paginationBounds,
	result *CollectionResult,
) {
	if ctx.Err() != nil {
		result.Truncated = true
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassChangeEvent,
			Reason:        ConfigWarningDeadlineBudget,
		})
		return
	}
	changes, pages, truncated, err := c.listStandaloneChangeEvents(ctx, target, window, bounds)
	result.PagesFetched += pages
	if err != nil {
		if ctx.Err() != nil {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassChangeEvent,
				Reason:        ConfigWarningDeadlineBudget,
			})
			return
		}
		if isNotFoundError(err) {
			return
		}
		if warning, ok := configWarningFromError(ConfigResourceClassChangeEvent, "", err); ok {
			result.Warnings = append(result.Warnings, warning)
			return
		}
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassChangeEvent,
			Reason:        ConfigWarningPartial,
		})
		return
	}
	if truncated {
		result.Truncated = true
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassChangeEvent,
			Reason:        ConfigWarningTruncated,
		})
	}
	kept, dropped := keepIdentified(changes, func(ch ChangeEvent) string { return ch.ID })
	if dropped {
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassChangeEvent,
			Reason:        ConfigWarningUnsupported,
		})
	}
	result.StandaloneChangeEvents = kept
}

// keepIdentified returns the items whose ID is not blank and whether any item
// was dropped.
func keepIdentified[T any](items []T, id func(T) string) ([]T, bool) {
	kept := make([]T, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(id(item)) != "" {
			kept = append(kept, item)
		}
	}
	return kept, len(kept) != len(items)
}

func (c *Client) listIncidents(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
	bounds paginationBounds,
) ([]Incident, int, bool, error) {
	var all []incidentJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		values.Set("sort_by", incidentSortByNewestFirst)
		if !window.Since.IsZero() {
			values.Set("since", window.Since.UTC().Format(time.RFC3339))
		}
		if !window.Until.IsZero() {
			values.Set("until", window.Until.UTC().Format(time.RFC3339))
		}
		if limit := paginationRequestLimit(target.IncidentLimit, requestLimit); limit > 0 {
			values.Set("limit", strconv.Itoa(limit))
		}
		for _, serviceID := range target.AllowedServiceIDs {
			if trimmed := strings.TrimSpace(serviceID); trimmed != "" {
				values.Add("service_ids[]", trimmed)
			}
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded incidentListResponse
		if err := c.getJSON(ctx, "/incidents", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.Incidents...)
		return len(decoded.Incidents), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeIncidents(all), pages, truncated, nil
}

func (c *Client) listLogEntries(
	ctx context.Context,
	incidentID string,
	limit int,
	bounds paginationBounds,
) ([]LifecycleEvent, int, bool, error) {
	var all []logEntryJSON
	path := "/incidents/" + url.PathEscape(incidentID) + "/log_entries"
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded logEntryListResponse
		if err := c.getJSON(ctx, path, values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.LogEntries...)
		return len(decoded.LogEntries), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeLifecycleEvents(incidentID, all), pages, truncated, nil
}

func (c *Client) listRelatedChangeEvents(
	ctx context.Context,
	incidentID string,
	limit int,
	bounds paginationBounds,
) ([]ChangeEvent, int, bool, error) {
	var all []changeEventJSON
	path := "/incidents/" + url.PathEscape(incidentID) + "/related_change_events"
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded changeEventListResponse
		if err := c.getJSON(ctx, path, values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.ChangeEvents...)
		return len(decoded.ChangeEvents), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeChangeEvents(all), pages, truncated, nil
}

func (c *Client) getJSON(ctx context.Context, path string, values url.Values, out any) error {
	if err := c.limiter.take(ctx); err != nil {
		return err
	}
	op := operationForPath(path)
	// StartRequest brackets the HTTP exchange (a pagerduty.api span, when
	// the caller traces), so hook durations cover the real request instead
	// of a post-hoc zero-length interval.
	reqCtx := ctx
	var endRequest func(statusCode int)
	if c.startRequest != nil {
		reqCtx, endRequest = c.startRequest(ctx, op)
	}
	err := transport.DoJSON(reqCtx, transport.JSONRequest{
		Provider:  "pagerduty",
		BaseURL:   c.baseURL,
		Endpoint:  path,
		Operation: op,
		Query:     values,
		Out:       out,
		Client:    c.client,
		// The shared transport reads unbounded when MaxResponseBytes is zero,
		// so the cap stays explicit: a body past it fails the request with
		// transport.ErrResponseTooLarge, which classifies terminal.
		MaxResponseBytes: maxResponseBytes,
		Headers: func(req *http.Request) {
			req.Header.Set("Authorization", "Token token="+c.token)
		},
	})
	status := http.StatusOK
	if err != nil {
		var pdErr transport.HTTPError
		if errors.As(err, &pdErr) {
			status = pdErr.StatusCode
		} else {
			status = 0
		}
	}
	if endRequest != nil {
		endRequest(status)
	}
	if c.onRequest != nil {
		c.onRequest(op, status)
	}
	return err
}

// operationForPath maps a PagerDuty REST path to its bounded failure operation
// token. Per-incident and per-service paths carry provider IDs, so the token
// is matched by exact path or by prefix and suffix and never derived from the
// raw path: an unknown path keeps a blank token.
func operationForPath(path string) string {
	switch path {
	case "/incidents":
		return "list_incidents"
	case "/services":
		return "list_services"
	case "/change_events":
		return "list_standalone_change_events"
	case "/vendors":
		return "list_vendors"
	case "/teams":
		return "list_teams"
	case "/escalation_policies":
		return "list_escalation_policies"
	case "/schedules":
		return "list_schedules"
	case "/oncalls":
		return "list_oncalls"
	case "/business_services":
		return "list_business_services"
	case "/service_dependencies":
		return "list_service_dependencies"
	}
	if strings.HasPrefix(path, "/incidents/") {
		switch {
		case strings.HasSuffix(path, "/log_entries"):
			return "list_log_entries"
		case strings.HasSuffix(path, "/related_change_events"):
			return "list_change_events"
		case strings.HasSuffix(path, "/alerts"):
			return "list_incident_alerts"
		}
		return ""
	}
	if strings.HasPrefix(path, "/services/") {
		if strings.HasSuffix(path, "/integrations") {
			return "list_service_integrations"
		}
		if !strings.Contains(strings.TrimPrefix(path, "/services/"), "/") {
			return "read_service"
		}
	}
	if strings.HasPrefix(path, "/service_dependencies/technical_services/") ||
		strings.HasPrefix(path, "/service_dependencies/business_services/") {
		return "list_service_dependencies"
	}
	return ""
}
