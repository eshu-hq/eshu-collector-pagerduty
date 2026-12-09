// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"strings"
)

// collectRoutingConfig enriches a ConfigCollectionResult with cached vendor
// names, team names, escalation policies, schedules with current on-calls,
// business services (when not service-allowlist restricted), and per-service
// dependencies. Plan-gated or missing endpoints degrade cleanly on 403/404.
func (c *Client) collectRoutingConfig(
	ctx context.Context,
	target TargetConfig,
	limit int,
	bounds paginationBounds,
	result *ConfigCollectionResult,
) error {
	defer hydrateConfigMetadata(result)

	if hasVendorID(result.Integrations) {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		vendors, pages, truncated, err := c.resolveVendorNames(ctx, limit, bounds)
		result.PagesFetched += pages
		if err != nil {
			if ctx.Err() != nil {
				markConfigDeadlinePartial(result)
				return nil
			}
			if handleErr := handleOptionalConfigError(ConfigResourceClassVendor, "", err, result); handleErr != nil {
				return handleErr
			}
		} else {
			result.VendorNames = vendors
			if truncated {
				result.Truncated = true
				result.Warnings = append(result.Warnings, ConfigWarning{
					ResourceClass: ConfigResourceClassVendor,
					Reason:        ConfigWarningTruncated,
				})
			}
		}
	}

	if ctx.Err() != nil {
		markConfigDeadlinePartial(result)
		return nil
	}
	teams, pages, truncated, err := c.listTeams(ctx, limit, bounds)
	result.PagesFetched += pages
	if err != nil {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		if handleErr := handleOptionalConfigError(ConfigResourceClassTeam, "", err, result); handleErr != nil {
			return handleErr
		}
	} else {
		result.TeamNames = teams
		if truncated {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassTeam,
				Reason:        ConfigWarningTruncated,
			})
		}
	}

	if len(target.AllowedServiceIDs) == 0 {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		bizServices, pages, truncated, err := c.listBusinessServices(ctx, limit, bounds)
		result.PagesFetched += pages
		if err != nil {
			if ctx.Err() != nil {
				markConfigDeadlinePartial(result)
				return nil
			}
			if handleErr := handleOptionalConfigError(ConfigResourceClassBusinessService, "", err, result); handleErr != nil {
				return handleErr
			}
		} else {
			result.Services = append(result.Services, bizServices...)
			if truncated {
				result.Truncated = true
				result.Warnings = append(result.Warnings, ConfigWarning{
					ResourceClass: ConfigResourceClassBusinessService,
					Reason:        ConfigWarningTruncated,
				})
			}
		}
	}

	if ctx.Err() != nil {
		markConfigDeadlinePartial(result)
		return nil
	}
	policies, pages, truncated, err := c.listEscalationPolicies(ctx, limit, bounds)
	result.PagesFetched += pages
	if err != nil {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		if handleErr := handleOptionalConfigError(ConfigResourceClassEscalationPolicy, "", err, result); handleErr != nil {
			return handleErr
		}
	} else {
		if len(target.AllowedServiceIDs) > 0 {
			policies = filterPoliciesForServices(policies, result.Services)
		}
		result.EscalationPolicies = policies
		if truncated {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassEscalationPolicy,
				Reason:        ConfigWarningTruncated,
			})
		}
	}

	if ctx.Err() != nil {
		markConfigDeadlinePartial(result)
		return nil
	}
	rawSchedules, pages, truncated, err := c.listSchedules(ctx, limit, bounds)
	result.PagesFetched += pages
	if err != nil {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		if handleErr := handleOptionalConfigError(ConfigResourceClassSchedule, "", err, result); handleErr != nil {
			return handleErr
		}
	} else {
		if truncated {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassSchedule,
				Reason:        ConfigWarningTruncated,
			})
		}
		var rawOnCalls []oncallJSON
		if len(rawSchedules) > 0 {
			if ctx.Err() != nil {
				markConfigDeadlinePartial(result)
				return nil
			}
			oc, ocPages, ocTrunc, ocErr := c.listOnCalls(ctx, limit, bounds)
			result.PagesFetched += ocPages
			if ocErr != nil {
				if ctx.Err() != nil {
					markConfigDeadlinePartial(result)
					return nil
				}
				if handleErr := handleOptionalConfigError(ConfigResourceClassOnCall, "", ocErr, result); handleErr != nil {
					return handleErr
				}
			} else {
				rawOnCalls = oc
				if ocTrunc {
					result.Truncated = true
					result.Warnings = append(result.Warnings, ConfigWarning{
						ResourceClass: ConfigResourceClassOnCall,
						Reason:        ConfigWarningTruncated,
					})
				}
			}
		}
		schedules := normalizeSchedules(rawSchedules, rawOnCalls)
		if len(target.AllowedServiceIDs) > 0 {
			schedules = filterSchedulesForPolicies(schedules, result.EscalationPolicies)
		}
		result.Schedules = schedules
	}

	if err := c.collectServiceDependencies(ctx, result); err != nil {
		return err
	}
	return nil
}

func (c *Client) collectServiceDependencies(ctx context.Context, result *ConfigCollectionResult) error {
	seen := map[string]struct{}{}
	for _, svc := range result.Services {
		if ctx.Err() != nil {
			markConfigDeadlinePartial(result)
			return nil
		}
		deps, pages, err := c.listServiceDependencies(ctx, svc.ServiceType, svc.ID)
		result.PagesFetched += pages
		if err != nil {
			if ctx.Err() != nil {
				markConfigDeadlinePartial(result)
				return nil
			}
			if handleErr := handleOptionalConfigError(ConfigResourceClassServiceDependency, svc.ID, err, result); handleErr != nil {
				return handleErr
			}
			continue
		}
		for _, dep := range deps {
			if _, dup := seen[dep.ID]; dup {
				continue
			}
			seen[dep.ID] = struct{}{}
			result.ServiceDependencies = append(result.ServiceDependencies, dep)
		}
	}
	return nil
}

func hydrateConfigMetadata(result *ConfigCollectionResult) {
	serviceNames := make(map[string]string, len(result.Services))
	for _, svc := range result.Services {
		if name := firstNonBlank(svc.Name, svc.Summary); svc.ID != "" && name != "" {
			serviceNames[svc.ID] = name
		}
	}
	policyNames := make(map[string]string, len(result.EscalationPolicies))
	for _, p := range result.EscalationPolicies {
		if p.ID != "" && p.Name != "" {
			policyNames[p.ID] = p.Name
		}
	}
	for i := range result.Services {
		svc := &result.Services[i]
		if svc.Escalation.ID != "" && strings.TrimSpace(svc.Escalation.Summary) == "" {
			if name, ok := policyNames[svc.Escalation.ID]; ok {
				svc.Escalation.Summary = name
			}
		}
		hydrateTeamReferences(svc.Teams, result.TeamNames)
	}
	for i := range result.Integrations {
		integ := &result.Integrations[i]
		if integ.ServiceName == "" {
			integ.ServiceName = serviceNames[integ.ServiceID]
		}
		if integ.VendorID != "" {
			if name, ok := result.VendorNames[integ.VendorID]; ok && name != "" {
				integ.VendorName = name
			}
		}
	}
	for i := range result.EscalationPolicies {
		p := &result.EscalationPolicies[i]
		hydrateTeamReferences(p.Teams, result.TeamNames)
		for j := range p.Services {
			if strings.TrimSpace(p.Services[j].Summary) == "" {
				if name, ok := serviceNames[p.Services[j].ID]; ok {
					p.Services[j].Summary = name
				}
			}
		}
	}
	for i := range result.Schedules {
		hydrateTeamReferences(result.Schedules[i].Teams, result.TeamNames)
	}
	for i := range result.ServiceDependencies {
		dep := &result.ServiceDependencies[i]
		if dep.DependentServiceName == "" {
			dep.DependentServiceName = serviceNames[dep.DependentServiceID]
		}
		if dep.SupportingServiceName == "" {
			dep.SupportingServiceName = serviceNames[dep.SupportingServiceID]
		}
	}
}

func hydrateTeamReferences(refs []Reference, teamNames map[string]string) {
	if len(teamNames) == 0 {
		return
	}
	for i := range refs {
		if strings.TrimSpace(refs[i].Summary) == "" {
			if name, ok := teamNames[refs[i].ID]; ok {
				refs[i].Summary = name
			}
		}
	}
}

func hasVendorID(integrations []ConfigIntegration) bool {
	for _, integ := range integrations {
		if strings.TrimSpace(integ.VendorID) != "" {
			return true
		}
	}
	return false
}

func filterPoliciesForServices(policies []EscalationPolicy, services []ConfigService) []EscalationPolicy {
	policyIDs := map[string]struct{}{}
	serviceIDs := map[string]struct{}{}
	for _, svc := range services {
		if svc.ID != "" {
			serviceIDs[svc.ID] = struct{}{}
		}
		if svc.Escalation.ID != "" {
			policyIDs[svc.Escalation.ID] = struct{}{}
		}
	}
	out := make([]EscalationPolicy, 0, len(policies))
	for _, p := range policies {
		if _, ok := policyIDs[p.ID]; ok {
			out = append(out, p)
			continue
		}
		for _, svc := range p.Services {
			if _, ok := serviceIDs[svc.ID]; ok {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func filterSchedulesForPolicies(schedules []Schedule, policies []EscalationPolicy) []Schedule {
	schedIDs := map[string]struct{}{}
	policyIDs := map[string]struct{}{}
	for _, p := range policies {
		policyIDs[p.ID] = struct{}{}
		for _, r := range p.Rules {
			for _, t := range r.Targets {
				if t.ID != "" && strings.Contains(strings.ToLower(t.Type), "schedule") {
					schedIDs[t.ID] = struct{}{}
				}
			}
		}
	}
	out := make([]Schedule, 0, len(schedules))
	for _, s := range schedules {
		if _, ok := schedIDs[s.ID]; ok {
			out = append(out, s)
			continue
		}
		for _, ep := range s.EscalationPolicies {
			if _, ok := policyIDs[ep.ID]; ok {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func markConfigDeadlinePartial(result *ConfigCollectionResult) {
	result.Partial = true
	result.Truncated = true
	for _, w := range result.Warnings {
		if w.ResourceClass == ConfigResourceClassService && w.Reason == ConfigWarningDeadlineBudget {
			return
		}
	}
	result.Warnings = append(result.Warnings, ConfigWarning{
		ResourceClass: ConfigResourceClassService,
		Reason:        ConfigWarningDeadlineBudget,
	})
}
