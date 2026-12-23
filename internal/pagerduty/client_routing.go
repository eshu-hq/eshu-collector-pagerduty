// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/httpx"
)

func (c *Client) listActiveIncidents(
	ctx context.Context,
	target TargetConfig,
	bounds paginationBounds,
) ([]Incident, int, bool, error) {
	var all []incidentJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		values.Add("statuses[]", "triggered")
		values.Add("statuses[]", "acknowledged")
		values.Set("date_range", "all")
		values.Set("sort_by", incidentSortByNewestFirst)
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

// mergeIncidents deduplicates windowed and active open incidents by ID,
// preserving windowed order and refreshing any matched incident when the active
// query returned a newer UpdatedAt timestamp.
func mergeIncidents(windowed, active []Incident) []Incident {
	out := make([]Incident, 0, len(windowed)+len(active))
	indexByID := make(map[string]int, len(windowed))
	for _, inc := range windowed {
		id := strings.TrimSpace(inc.ID)
		if id != "" {
			if _, exists := indexByID[id]; exists {
				continue
			}
			indexByID[id] = len(out)
		}
		out = append(out, inc)
	}
	for _, inc := range active {
		id := strings.TrimSpace(inc.ID)
		if id == "" {
			out = append(out, inc)
			continue
		}
		if idx, exists := indexByID[id]; exists {
			if inc.UpdatedAt.After(out[idx].UpdatedAt) {
				out[idx] = inc
			}
			continue
		}
		indexByID[id] = len(out)
		out = append(out, inc)
	}
	return out
}

func (c *Client) listIncidentAlerts(
	ctx context.Context,
	incidentID string,
	limit int,
	bounds paginationBounds,
) ([]IncidentAlert, int, bool, error) {
	var all []alertJSON
	path := "/incidents/" + url.PathEscape(incidentID) + "/alerts"
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded alertListResponse
		if err := c.getJSON(ctx, path, values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.Alerts...)
		return len(decoded.Alerts), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeIncidentAlerts(incidentID, all), pages, truncated, nil
}

func (c *Client) listStandaloneChangeEvents(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
	bounds paginationBounds,
) ([]ChangeEvent, int, bool, error) {
	var all []changeEventJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if !window.Since.IsZero() {
			values.Set("since", window.Since.UTC().Format(time.RFC3339))
		}
		if !window.Until.IsZero() {
			values.Set("until", window.Until.UTC().Format(time.RFC3339))
		}
		if effective := paginationRequestLimit(target.ChangeEventLimit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded changeEventListResponse
		if err := c.getJSON(ctx, "/change_events", values, &decoded); err != nil {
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
	events := normalizeChangeEvents(all)
	if len(target.AllowedServiceIDs) > 0 {
		events = filterChangeEventsByServices(events, target.AllowedServiceIDs)
	}
	return events, pages, truncated, nil
}

func filterChangeEventsByServices(events []ChangeEvent, allowed []string) []ChangeEvent {
	set := make(map[string]struct{}, len(allowed))
	for _, id := range allowed {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	out := make([]ChangeEvent, 0, len(events))
	for _, event := range events {
		for _, svc := range event.Services {
			if _, ok := set[strings.TrimSpace(svc.ID)]; ok {
				out = append(out, event)
				break
			}
		}
	}
	return out
}

// resolveVendorNames fetches and caches GET /vendors once per Client instance.
func (c *Client) resolveVendorNames(
	ctx context.Context,
	limit int,
	bounds paginationBounds,
) (map[string]string, int, bool, error) {
	c.vendorMu.Lock()
	if c.vendorLoaded {
		cloned := make(map[string]string, len(c.vendorNames))
		for k, v := range c.vendorNames {
			cloned[k] = v
		}
		truncated := c.vendorTruncated
		c.vendorMu.Unlock()
		return cloned, 0, truncated, nil
	}
	c.vendorMu.Unlock()

	var all []vendorJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded vendorListResponse
		if err := c.getJSON(ctx, "/vendors", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.Vendors...)
		return len(decoded.Vendors), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	names := normalizeVendors(all)
	c.vendorMu.Lock()
	c.vendorNames = names
	c.vendorTruncated = truncated
	c.vendorLoaded = true
	cloned := make(map[string]string, len(names))
	for k, v := range names {
		cloned[k] = v
	}
	c.vendorMu.Unlock()
	return cloned, pages, truncated, nil
}

func (c *Client) listTeams(ctx context.Context, limit int, bounds paginationBounds) (map[string]string, int, bool, error) {
	var all []teamJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded teamListResponse
		if err := c.getJSON(ctx, "/teams", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.Teams...)
		return len(decoded.Teams), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeTeams(all), pages, truncated, nil
}

func (c *Client) listEscalationPolicies(ctx context.Context, limit int, bounds paginationBounds) ([]EscalationPolicy, int, bool, error) {
	var all []escalationPolicyJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded escalationPolicyListResponse
		if err := c.getJSON(ctx, "/escalation_policies", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.EscalationPolicies...)
		return len(decoded.EscalationPolicies), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeEscalationPolicies(all), pages, truncated, nil
}

func (c *Client) listSchedules(ctx context.Context, limit int, bounds paginationBounds) ([]scheduleJSON, int, bool, error) {
	var all []scheduleJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded scheduleListResponse
		if err := c.getJSON(ctx, "/schedules", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.Schedules...)
		return len(decoded.Schedules), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return all, pages, truncated, nil
}

func (c *Client) listOnCalls(ctx context.Context, limit int, bounds paginationBounds) ([]oncallJSON, int, bool, error) {
	var all []oncallJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded oncallListResponse
		if err := c.getJSON(ctx, "/oncalls", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.OnCalls...)
		return len(decoded.OnCalls), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return all, pages, truncated, nil
}

func (c *Client) listBusinessServices(ctx context.Context, limit int, bounds paginationBounds) ([]ConfigService, int, bool, error) {
	var all []businessServiceJSON
	pages, records, truncated, err := paginateOffset(ctx, bounds, func(ctx context.Context, offset int, requestLimit int) (int, bool, error) {
		values := url.Values{}
		if effective := paginationRequestLimit(limit, requestLimit); effective > 0 {
			values.Set("limit", strconv.Itoa(effective))
		}
		if offset > 0 {
			values.Set("offset", strconv.Itoa(offset))
		}
		var decoded businessServiceListResponse
		if err := c.getJSON(ctx, "/business_services", values, &decoded); err != nil {
			return 0, false, err
		}
		all = append(all, decoded.BusinessServices...)
		return len(decoded.BusinessServices), decoded.More, nil
	})
	if err != nil {
		return nil, pages, truncated, err
	}
	if records < len(all) {
		all = all[:records]
	}
	return normalizeBusinessServices(all), pages, truncated, nil
}

func (c *Client) listServiceDependencies(
	ctx context.Context,
	serviceType string,
	serviceID string,
) ([]ServiceDependency, int, error) {
	if !safePathID.MatchString(serviceID) {
		return nil, 0, nil
	}
	segment := "technical_services"
	if serviceType == ServiceTypeBusiness {
		segment = "business_services"
	}
	path := "/service_dependencies/" + segment + "/" + url.PathEscape(serviceID)
	var decoded serviceDependencyListResponse
	if err := c.getJSON(ctx, path, nil, &decoded); err != nil {
		return nil, 1, err
	}
	items := decoded.Relationships
	if len(items) == 0 && len(decoded.ServiceDependencies) > 0 {
		items = decoded.ServiceDependencies
	}
	return normalizeServiceDependencies(items), 1, nil
}

// isNotFoundError reports whether err is a PagerDuty 404 Not Found error.
func isNotFoundError(err error) bool {
	var pdErr httpx.HTTPError
	return errors.As(err, &pdErr) && pdErr.StatusCode == http.StatusNotFound
}

// handleOptionalConfigError degrades 404 silently (plan-gated or unconfigured
// endpoint) and degrades 403/other 4xx to a coverage warning + Partial=true.
// Retryable errors (429/5xx/transport) are returned so the caller fails or
// preserves partial progress on deadline expiry.
func handleOptionalConfigError(resourceClass, resourceID string, err error, result *ConfigCollectionResult) error {
	if err == nil || isNotFoundError(err) {
		return nil
	}
	if retryableConfigError(err) {
		return err
	}
	if warning, ok := configWarningFromError(resourceClass, resourceID, err); ok {
		result.Warnings = append(result.Warnings, warning)
		result.Partial = true
		return nil
	}
	return err
}
