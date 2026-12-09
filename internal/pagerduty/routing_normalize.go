// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"strings"
)

type vendorListResponse struct {
	Vendors []vendorJSON `json:"vendors"`
	More    bool         `json:"more"`
}

type vendorJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type teamListResponse struct {
	Teams []teamJSON `json:"teams"`
	More  bool       `json:"more"`
}

type teamJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type escalationPolicyListResponse struct {
	EscalationPolicies []escalationPolicyJSON `json:"escalation_policies"`
	More               bool                   `json:"more"`
}

type escalationPolicyJSON struct {
	ID              string               `json:"id"`
	Name            string               `json:"name"`
	Summary         string               `json:"summary"`
	Description     string               `json:"description"`
	NumLoops        *int                 `json:"num_loops"`
	Teams           []referenceJSON      `json:"teams"`
	Services        []referenceJSON      `json:"services"`
	EscalationRules []escalationRuleJSON `json:"escalation_rules"`
	HTMLURL         string               `json:"html_url"`
}

type escalationRuleJSON struct {
	ID                       string          `json:"id"`
	EscalationDelayInMinutes *int            `json:"escalation_delay_in_minutes"`
	Targets                  []referenceJSON `json:"targets"`
}

type scheduleListResponse struct {
	Schedules []scheduleJSON `json:"schedules"`
	More      bool           `json:"more"`
}

type scheduleJSON struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Summary            string          `json:"summary"`
	Description        string          `json:"description"`
	TimeZone           string          `json:"time_zone"`
	Teams              []referenceJSON `json:"teams"`
	EscalationPolicies []referenceJSON `json:"escalation_policies"`
	HTMLURL            string          `json:"html_url"`
}

type oncallListResponse struct {
	OnCalls []oncallJSON `json:"oncalls"`
	More    bool         `json:"more"`
}

// oncallUserJSON intentionally omits email, phone, sms, and contact_methods
// so responder contact PII never enters the normalized domain model.
type oncallUserJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
}

type oncallJSON struct {
	EscalationPolicy referenceJSON  `json:"escalation_policy"`
	EscalationLevel  int            `json:"escalation_level"`
	Schedule         referenceJSON  `json:"schedule"`
	User             oncallUserJSON `json:"user"`
	Start            string         `json:"start"`
	End              string         `json:"end"`
}

type businessServiceListResponse struct {
	BusinessServices []businessServiceJSON `json:"business_services"`
	More             bool                  `json:"more"`
}

type businessServiceJSON struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Summary        string          `json:"summary"`
	Description    string          `json:"description"`
	PointOfContact string          `json:"point_of_contact"`
	Team           *referenceJSON  `json:"team"`
	Teams          []referenceJSON `json:"teams"`
	HTMLURL        string          `json:"html_url"`
}

type serviceDependencyListResponse struct {
	Relationships       []serviceDependencyJSON `json:"relationships"`
	ServiceDependencies []serviceDependencyJSON `json:"service_dependencies"`
	More                bool                    `json:"more"`
}

type serviceDependencyJSON struct {
	ID                string        `json:"id"`
	Type              string        `json:"type"`
	DependentService  referenceJSON `json:"dependent_service"`
	SupportingService referenceJSON `json:"supporting_service"`
}

type alertListResponse struct {
	Alerts []alertJSON `json:"alerts"`
	More   bool        `json:"more"`
}

type alertJSON struct {
	ID          string        `json:"id"`
	Summary     string        `json:"summary"`
	Status      string        `json:"status"`
	Severity    string        `json:"severity"`
	AlertKey    string        `json:"alert_key"`
	CreatedAt   string        `json:"created_at"`
	Service     referenceJSON `json:"service"`
	Integration referenceJSON `json:"integration"`
	HTMLURL     string        `json:"html_url"`
	Body        alertBodyJSON `json:"body"`
}

type alertBodyJSON struct {
	CEFDetails alertCEFDetailsJSON `json:"cef_details"`
	Details    map[string]any      `json:"details"`
}

type alertCEFDetailsJSON struct {
	SourceOrigin    string         `json:"source_origin"`
	SourceComponent string         `json:"source_component"`
	Client          string         `json:"client"`
	ClientURL       string         `json:"client_url"`
	Details         map[string]any `json:"details"`
}

func normalizeVendors(input []vendorJSON) map[string]string {
	out := make(map[string]string, len(input))
	for _, v := range input {
		id := strings.TrimSpace(v.ID)
		name := firstNonBlank(v.Name, v.Summary)
		if id != "" && name != "" {
			out[id] = name
		}
	}
	return out
}

func normalizeTeams(input []teamJSON) map[string]string {
	out := make(map[string]string, len(input))
	for _, t := range input {
		id := strings.TrimSpace(t.ID)
		name := firstNonBlank(t.Name, t.Summary)
		if id != "" && name != "" {
			out[id] = name
		}
	}
	return out
}

func normalizeEscalationPolicies(input []escalationPolicyJSON) []EscalationPolicy {
	out := make([]EscalationPolicy, 0, len(input))
	for _, p := range input {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		var numLoops *int
		if p.NumLoops != nil && *p.NumLoops >= 0 {
			v := *p.NumLoops
			numLoops = &v
		}
		rules := make([]EscalationRule, 0, len(p.EscalationRules))
		for _, r := range p.EscalationRules {
			var delay *int
			if r.EscalationDelayInMinutes != nil && *r.EscalationDelayInMinutes >= 0 {
				v := *r.EscalationDelayInMinutes
				delay = &v
			}
			targets := make([]EscalationTarget, 0, len(r.Targets))
			for _, t := range r.Targets {
				targetID := strings.TrimSpace(t.ID)
				targetType := strings.TrimSpace(t.Type)
				targetName := sanitizeDisplayName(t.Summary)
				if targetID == "" && targetName == "" {
					continue
				}
				targets = append(targets, EscalationTarget{
					ID:   targetID,
					Type: targetType,
					Name: targetName,
				})
			}
			rules = append(rules, EscalationRule{
				ID:                       strings.TrimSpace(r.ID),
				EscalationDelayInMinutes: delay,
				Targets:                  targets,
			})
		}
		out = append(out, EscalationPolicy{
			ID:          id,
			Name:        firstNonBlank(p.Name, p.Summary),
			Description: strings.TrimSpace(p.Description),
			NumLoops:    numLoops,
			Teams:       normalizeReferences(p.Teams),
			Services:    normalizeReferences(p.Services),
			Rules:       rules,
			HTMLURL:     strictSourceURI(p.HTMLURL),
		})
	}
	return out
}

func normalizeSchedules(input []scheduleJSON, oncalls []oncallJSON) []Schedule {
	bySchedule := map[string][]OnCallEntry{}
	for _, oc := range oncalls {
		schedID := strings.TrimSpace(oc.Schedule.ID)
		if schedID == "" {
			continue
		}
		entry := OnCallEntry{
			ScheduleID:         schedID,
			UserID:             strings.TrimSpace(oc.User.ID),
			DisplayName:        sanitizeDisplayName(firstNonBlank(oc.User.Name, oc.User.Summary)),
			EscalationLevel:    oc.EscalationLevel,
			EscalationPolicyID: strings.TrimSpace(oc.EscalationPolicy.ID),
			Start:              parseTime(oc.Start),
			End:                parseTime(oc.End),
		}
		if entry.UserID == "" && entry.DisplayName == "" {
			continue
		}
		bySchedule[schedID] = append(bySchedule[schedID], entry)
	}
	out := make([]Schedule, 0, len(input))
	for _, s := range input {
		id := strings.TrimSpace(s.ID)
		if id == "" {
			continue
		}
		out = append(out, Schedule{
			ID:                 id,
			Name:               firstNonBlank(s.Name, s.Summary),
			Description:        strings.TrimSpace(s.Description),
			TimeZone:           strings.TrimSpace(s.TimeZone),
			Teams:              normalizeReferences(s.Teams),
			EscalationPolicies: normalizeReferences(s.EscalationPolicies),
			CurrentOnCalls:     bySchedule[id],
			HTMLURL:            strictSourceURI(s.HTMLURL),
		})
	}
	return out
}

func normalizeBusinessServices(input []businessServiceJSON) []ConfigService {
	out := make([]ConfigService, 0, len(input))
	for _, bs := range input {
		id := strings.TrimSpace(bs.ID)
		if id == "" {
			continue
		}
		var teams []Reference
		seenTeams := map[string]int{}
		addTeam := func(ref Reference) {
			if ref.ID == "" && ref.Summary == "" {
				return
			}
			if ref.ID != "" {
				if idx, dup := seenTeams[ref.ID]; dup {
					if teams[idx].Summary == "" && ref.Summary != "" {
						teams[idx].Summary = ref.Summary
					}
					return
				}
				seenTeams[ref.ID] = len(teams)
			}
			teams = append(teams, ref)
		}
		if bs.Team != nil {
			addTeam(normalizeReference(*bs.Team))
		}
		for _, ref := range normalizeReferences(bs.Teams) {
			addTeam(ref)
		}
		name := firstNonBlank(bs.Name, bs.Summary)
		out = append(out, ConfigService{
			ID:             id,
			Name:           name,
			Summary:        firstNonBlank(bs.Summary, bs.Name),
			Description:    strings.TrimSpace(bs.Description),
			ServiceType:    ServiceTypeBusiness,
			PointOfContact: sanitizePointOfContact(bs.PointOfContact),
			Teams:          teams,
			HTMLURL:        safeSourceURI(bs.HTMLURL),
		})
	}
	return out
}

func normalizeServiceDependencies(input []serviceDependencyJSON) []ServiceDependency {
	out := make([]ServiceDependency, 0, len(input))
	for _, d := range input {
		id := strings.TrimSpace(d.ID)
		depID := strings.TrimSpace(d.DependentService.ID)
		supID := strings.TrimSpace(d.SupportingService.ID)
		if id == "" || depID == "" || supID == "" {
			continue
		}
		depType := normalizeDependencyServiceType(d.DependentService.Type)
		supType := normalizeDependencyServiceType(d.SupportingService.Type)
		relType := strings.TrimSpace(d.Type)
		if relType == "" || relType == "service_dependency" {
			if depType == ServiceTypeBusiness {
				relType = "business_service_dependency"
			} else {
				relType = "technical_service_dependency"
			}
		}
		out = append(out, ServiceDependency{
			ID:                    id,
			DependencyType:        relType,
			DependentServiceID:    depID,
			DependentServiceType:  depType,
			DependentServiceName:  strings.TrimSpace(d.DependentService.Summary),
			SupportingServiceID:   supID,
			SupportingServiceType: supType,
			SupportingServiceName: strings.TrimSpace(d.SupportingService.Summary),
		})
	}
	return out
}

func normalizeDependencyServiceType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "business_service", "business_service_reference":
		return ServiceTypeBusiness
	case "service", "service_reference", "technical_service", "technical_service_reference":
		return ServiceTypeTechnical
	default:
		return strings.TrimSpace(raw)
	}
}

func normalizeIncidentAlerts(incidentID string, input []alertJSON) []IncidentAlert {
	out := make([]IncidentAlert, 0, len(input))
	trimmedIncident := strings.TrimSpace(incidentID)
	for _, a := range input {
		id := strings.TrimSpace(a.ID)
		if id == "" {
			continue
		}
		source := firstNonBlank(
			a.Body.CEFDetails.SourceOrigin,
			a.Body.CEFDetails.Client,
			a.Body.CEFDetails.SourceComponent,
		)
		ruleName := extractAlertRuleName(a.Body)
		out = append(out, IncidentAlert{
			ID:              id,
			IncidentID:      trimmedIncident,
			ServiceID:       strings.TrimSpace(a.Service.ID),
			ServiceName:     strings.TrimSpace(a.Service.Summary),
			Status:          strings.TrimSpace(a.Status),
			Severity:        strings.TrimSpace(a.Severity),
			Summary:         sanitizeAlertText(a.Summary),
			AlertKey:        sanitizeAlertKey(a.AlertKey),
			Source:          sanitizeAlertText(source),
			IntegrationID:   strings.TrimSpace(a.Integration.ID),
			IntegrationName: sanitizeAlertText(a.Integration.Summary),
			RuleName:        sanitizeAlertText(ruleName),
			SourceURL:       strictSourceURI(firstNonBlank(a.Body.CEFDetails.ClientURL, a.HTMLURL)),
			CreatedAt:       parseTime(a.CreatedAt),
		})
	}
	return out
}

func extractAlertRuleName(body alertBodyJSON) string {
	for _, details := range []map[string]any{body.CEFDetails.Details, body.Details} {
		if len(details) == 0 {
			continue
		}
		for _, key := range []string{"rule_name", "alertname", "rule", "monitor_name", "check_name"} {
			if raw, ok := details[key].(string); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	return ""
}
