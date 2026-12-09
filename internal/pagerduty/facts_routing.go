// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"fmt"
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/stableid"
)

// NewIncidentAlertFact converts one credential-redacted PagerDuty alert into
// an incident.alert fact.
func NewIncidentAlertFact(ctx EnvelopeContext, alert IncidentAlert) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	alertID := strings.TrimSpace(alert.ID)
	if alertID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty alert id must not be blank")
	}
	incidentID := strings.TrimSpace(alert.IncidentID)
	if incidentID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty alert incident_id must not be blank")
	}
	stableKey := stableid.StableID(FactKindIncidentAlert, map[string]any{
		"provider":    ProviderPagerDuty,
		"scope_id":    strings.TrimSpace(ctx.ScopeID),
		"incident_id": incidentID,
		"alert_id":    alertID,
	})
	sanitizedURL := strictSourceURI(alert.SourceURL)
	payload, err := factschema.EncodeIncidentAlert(incidentv1.IncidentAlert{
		Provider:            ProviderPagerDuty,
		AlertID:             alertID,
		IncidentID:          incidentID,
		ServiceID:           optionalStringPtr(alert.ServiceID),
		ServiceName:         optionalStringPtr(alert.ServiceName),
		Status:              optionalStringPtr(alert.Status),
		Severity:            optionalStringPtr(alert.Severity),
		Summary:             optionalStringPtr(sanitizeAlertText(alert.Summary)),
		AlertKey:            optionalStringPtr(sanitizeAlertKey(alert.AlertKey)),
		Source:              optionalStringPtr(sanitizeAlertText(alert.Source)),
		IntegrationName:     optionalStringPtr(sanitizeAlertText(alert.IntegrationName)),
		RuleName:            optionalStringPtr(sanitizeAlertText(alert.RuleName)),
		SanitizedSourceURL:  optionalStringPtr(sanitizedURL),
		CreatedAt:           optionalStringPtr(timeString(alert.CreatedAt)),
		CollectorInstanceID: stringPtr(ctx.CollectorInstanceID),
	})
	if err != nil {
		return sdk.Fact{}, fmt.Errorf("encode incident alert: %w", err)
	}
	return newFact(ctx, FactKindIncidentAlert, stableKey, payload, firstNonBlank(sanitizedURL, strictSourceURI(ctx.SourceURI)), alertID, nil)
}

// NewObservedEscalationPolicyFact converts one live PagerDuty escalation policy
// into an incident_routing.observed_pagerduty_escalation_policy fact.
func NewObservedEscalationPolicyFact(ctx EnvelopeContext, policy EscalationPolicy) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	policyID := strings.TrimSpace(policy.ID)
	if policyID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty escalation policy id must not be blank")
	}
	var numLoops *int
	if policy.NumLoops != nil && *policy.NumLoops >= 0 {
		v := *policy.NumLoops
		numLoops = &v
	}
	rules := make([]incidentv1.EscalationRule, 0, len(policy.Rules))
	for _, r := range policy.Rules {
		var delay *int
		if r.EscalationDelayInMinutes != nil && *r.EscalationDelayInMinutes >= 0 {
			v := *r.EscalationDelayInMinutes
			delay = &v
		}
		targets := make([]incidentv1.EscalationTarget, 0, len(r.Targets))
		for _, t := range r.Targets {
			targetName := sanitizeDisplayName(t.Name)
			if strings.TrimSpace(t.ID) == "" && targetName == "" {
				continue
			}
			targets = append(targets, incidentv1.EscalationTarget{
				TargetID:   optionalStringPtr(t.ID),
				TargetType: optionalStringPtr(t.Type),
				TargetName: optionalStringPtr(targetName),
			})
		}
		rules = append(rules, incidentv1.EscalationRule{
			RuleID:                   optionalStringPtr(r.ID),
			EscalationDelayInMinutes: delay,
			Targets:                  targets,
		})
	}
	sanitizedURL := strictSourceURI(policy.HTMLURL)
	payload, err := factschema.EncodeIncidentRoutingObservedPagerDutyEscalationPolicy(incidentv1.ObservedPagerDutyEscalationPolicy{
		Provider:            ProviderPagerDuty,
		PolicyID:            policyID,
		Name:                optionalStringPtr(policy.Name),
		Description:         optionalStringPtr(policy.Description),
		NumLoops:            numLoops,
		TeamIDs:             referenceIDs(policy.Teams),
		TeamNames:           referenceNames(policy.Teams),
		ServiceIDs:          referenceIDs(policy.Services),
		ServiceNames:        referenceNames(policy.Services),
		Rules:               rules,
		SanitizedHTMLURL:    optionalStringPtr(sanitizedURL),
		CollectorInstanceID: stringPtr(ctx.CollectorInstanceID),
	})
	if err != nil {
		return sdk.Fact{}, fmt.Errorf("encode observed escalation policy: %w", err)
	}
	stableKey := providerStableKey(FactKindObservedEscalationPolicy, ctx.ScopeID, policyID)
	return newFact(ctx, FactKindObservedEscalationPolicy, stableKey, payload, firstNonBlank(sanitizedURL, strictSourceURI(ctx.SourceURI)), policyID, nil)
}

// NewObservedScheduleFact converts one live PagerDuty on-call schedule and its
// active responder entries into an incident_routing.observed_pagerduty_schedule
// fact. Responder entries carry user IDs and sanitized display names only.
func NewObservedScheduleFact(ctx EnvelopeContext, schedule Schedule) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	scheduleID := strings.TrimSpace(schedule.ID)
	if scheduleID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty schedule id must not be blank")
	}
	policyIDs := referenceIDs(schedule.EscalationPolicies)
	onCalls := make([]incidentv1.OnCallEntry, 0, len(schedule.CurrentOnCalls))
	for _, oc := range schedule.CurrentOnCalls {
		displayName := sanitizeDisplayName(oc.DisplayName)
		userID := strings.TrimSpace(oc.UserID)
		if userID == "" && displayName == "" {
			continue
		}
		var level *int
		if oc.EscalationLevel >= 1 {
			v := oc.EscalationLevel
			level = &v
		}
		if epID := strings.TrimSpace(oc.EscalationPolicyID); epID != "" {
			policyIDs = append(policyIDs, epID)
		}
		onCalls = append(onCalls, incidentv1.OnCallEntry{
			UserID:             optionalStringPtr(userID),
			DisplayName:        optionalStringPtr(displayName),
			EscalationLevel:    level,
			EscalationPolicyID: optionalStringPtr(oc.EscalationPolicyID),
			Start:              optionalStringPtr(timeString(oc.Start)),
			End:                optionalStringPtr(timeString(oc.End)),
		})
	}
	sanitizedURL := strictSourceURI(schedule.HTMLURL)
	payload, err := factschema.EncodeIncidentRoutingObservedPagerDutySchedule(incidentv1.ObservedPagerDutySchedule{
		Provider:            ProviderPagerDuty,
		ScheduleID:          scheduleID,
		Name:                optionalStringPtr(schedule.Name),
		Description:         optionalStringPtr(schedule.Description),
		TimeZone:            optionalStringPtr(schedule.TimeZone),
		TeamIDs:             referenceIDs(schedule.Teams),
		TeamNames:           referenceNames(schedule.Teams),
		EscalationPolicyIDs: dedupeStrings(policyIDs),
		CurrentOnCalls:      onCalls,
		SanitizedHTMLURL:    optionalStringPtr(sanitizedURL),
		CollectorInstanceID: stringPtr(ctx.CollectorInstanceID),
	})
	if err != nil {
		return sdk.Fact{}, fmt.Errorf("encode observed schedule: %w", err)
	}
	stableKey := providerStableKey(FactKindObservedSchedule, ctx.ScopeID, scheduleID)
	return newFact(ctx, FactKindObservedSchedule, stableKey, payload, firstNonBlank(sanitizedURL, strictSourceURI(ctx.SourceURI)), scheduleID, nil)
}

// NewObservedServiceDependencyFact converts one live PagerDuty service
// dependency relationship into an
// incident_routing.observed_pagerduty_service_dependency fact.
func NewObservedServiceDependencyFact(ctx EnvelopeContext, dep ServiceDependency) (sdk.Fact, error) {
	if err := validateEnvelopeContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	depID := strings.TrimSpace(dep.ID)
	if depID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty service dependency id must not be blank")
	}
	dependentID := strings.TrimSpace(dep.DependentServiceID)
	if dependentID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty service dependency dependent_service_id must not be blank")
	}
	supportingID := strings.TrimSpace(dep.SupportingServiceID)
	if supportingID == "" {
		return sdk.Fact{}, fmt.Errorf("pagerduty service dependency supporting_service_id must not be blank")
	}
	payload, err := factschema.EncodeIncidentRoutingObservedPagerDutyServiceDependency(incidentv1.ObservedPagerDutyServiceDependency{
		Provider:              ProviderPagerDuty,
		DependencyID:          depID,
		DependencyType:        optionalStringPtr(dep.DependencyType),
		DependentServiceID:    dependentID,
		DependentServiceType:  optionalStringPtr(dep.DependentServiceType),
		DependentServiceName:  optionalStringPtr(dep.DependentServiceName),
		SupportingServiceID:   supportingID,
		SupportingServiceType: optionalStringPtr(dep.SupportingServiceType),
		SupportingServiceName: optionalStringPtr(dep.SupportingServiceName),
		CollectorInstanceID:   stringPtr(ctx.CollectorInstanceID),
	})
	if err != nil {
		return sdk.Fact{}, fmt.Errorf("encode observed service dependency: %w", err)
	}
	stableKey := providerStableKey(FactKindObservedServiceDependency, ctx.ScopeID, depID)
	return newFact(ctx, FactKindObservedServiceDependency, stableKey, payload, ctx.SourceURI, depID, nil)
}
