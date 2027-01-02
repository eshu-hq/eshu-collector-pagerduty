// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// BuildFacts converts one incident collection and one optional configuration
// collection into SDK facts in deterministic order: per incident the record,
// its lifecycle events, its alerts, then its related change events; standalone
// change events (deduped against incident-related change events); observed
// services (technical and business), observed integrations, escalation
// policies, schedules, and service dependencies (each emitted in both the
// legacy observed_pagerduty_* and vendor-neutral canonical observed_* kinds);
// then incident-collection warnings and configuration warnings.
//
// A fact whose kind and stable key repeat an earlier fact is dropped and the
// first occurrence wins.
func BuildFacts(ctx EnvelopeContext, result CollectionResult, configResult ConfigCollectionResult) ([]sdk.Fact, error) {
	serviceNames := make(map[string]string, len(configResult.Services))
	for _, svc := range configResult.Services {
		if name := firstNonBlank(svc.Name, svc.Summary); svc.ID != "" && name != "" {
			serviceNames[svc.ID] = name
		}
	}
	policyNames := make(map[string]string, len(configResult.EscalationPolicies))
	for _, p := range configResult.EscalationPolicies {
		if p.ID != "" && p.Name != "" {
			policyNames[p.ID] = p.Name
		}
	}
	integrationNames := make(map[string]string, len(configResult.Integrations))
	for _, integ := range configResult.Integrations {
		if name := firstNonBlank(integ.Name, integ.SanitizedSummary); integ.ID != "" && name != "" {
			integrationNames[integ.ID] = name
		}
	}

	builder := factBuilder{seen: map[string]struct{}{}}
	builder.facts = make([]sdk.Fact, 0,
		len(result.Incidents)+len(result.StandaloneChangeEvents)+
			2*(len(configResult.Services)+len(configResult.Integrations)+
				len(configResult.EscalationPolicies)+len(configResult.Schedules)+
				len(configResult.ServiceDependencies))+
			len(result.Warnings)+len(configResult.Warnings))

	for _, incident := range result.Incidents {
		hydrated := hydrateIncident(incident, serviceNames, policyNames, configResult.TeamNames)
		incidentCtx := ctx
		incidentCtx.SourceURI = firstNonBlank(hydrated.HTMLURL, ctx.SourceURI)
		builder.add(NewIncidentRecordFact(incidentCtx, hydrated))
		for _, event := range result.LifecycleEvents[hydrated.ID] {
			eventCtx := ctx
			eventCtx.SourceURI = firstNonBlank(event.HTMLURL, hydrated.HTMLURL, ctx.SourceURI)
			builder.add(NewLifecycleEventFact(eventCtx, event))
		}
		for _, alert := range result.Alerts[hydrated.ID] {
			hydratedAlert := hydrateAlert(alert, hydrated, serviceNames, integrationNames)
			alertCtx := ctx
			alertCtx.SourceURI = firstNonBlank(strictSourceURI(hydratedAlert.SourceURL), strictSourceURI(hydrated.HTMLURL), strictSourceURI(ctx.SourceURI))
			builder.add(NewIncidentAlertFact(alertCtx, hydratedAlert))
		}
		for _, change := range result.RelatedChangeEvents[hydrated.ID] {
			changeCtx := ctx
			changeCtx.SourceURI = firstNonBlank(change.HTMLURL, hydrated.HTMLURL, ctx.SourceURI)
			builder.add(NewChangeRecordFact(changeCtx, change))
		}
	}
	for _, change := range result.StandaloneChangeEvents {
		changeCtx := ctx
		changeCtx.SourceURI = firstNonBlank(change.HTMLURL, ctx.SourceURI)
		builder.add(NewChangeRecordFact(changeCtx, change))
	}
	for _, service := range configResult.Services {
		builder.add(NewObservedServiceFact(ctx, service))
		builder.add(NewCanonicalObservedServiceFact(ctx, service))
	}
	for _, integration := range configResult.Integrations {
		builder.add(NewObservedIntegrationFact(ctx, integration))
		builder.add(NewCanonicalObservedIntegrationFact(ctx, integration))
	}
	for _, policy := range configResult.EscalationPolicies {
		builder.add(NewObservedEscalationPolicyFact(ctx, policy))
		builder.add(NewCanonicalObservedEscalationPolicyFact(ctx, policy))
	}
	for _, schedule := range configResult.Schedules {
		builder.add(NewObservedScheduleFact(ctx, schedule))
		builder.add(NewCanonicalObservedScheduleFact(ctx, schedule))
	}
	for _, dep := range configResult.ServiceDependencies {
		builder.add(NewObservedServiceDependencyFact(ctx, dep))
		builder.add(NewCanonicalObservedServiceDependencyFact(ctx, dep))
	}
	for _, warning := range result.Warnings {
		builder.add(NewCoverageWarningFact(ctx, warning))
	}
	for _, warning := range configResult.Warnings {
		builder.add(NewCoverageWarningFact(ctx, warning))
	}
	return builder.facts, builder.err
}

func hydrateIncident(
	incident Incident,
	serviceNames map[string]string,
	policyNames map[string]string,
	teamNames map[string]string,
) Incident {
	if incident.Service.ID != "" && strings.TrimSpace(incident.Service.Summary) == "" {
		if name, ok := serviceNames[incident.Service.ID]; ok {
			incident.Service.Summary = name
		}
	}
	if incident.Escalation.ID != "" && strings.TrimSpace(incident.Escalation.Summary) == "" {
		if name, ok := policyNames[incident.Escalation.ID]; ok {
			incident.Escalation.Summary = name
		}
	}
	if len(incident.Teams) > 0 && len(teamNames) > 0 {
		teams := make([]Reference, len(incident.Teams))
		copy(teams, incident.Teams)
		hydrateTeamReferences(teams, teamNames)
		incident.Teams = teams
	}
	return incident
}

func hydrateAlert(
	alert IncidentAlert,
	incident Incident,
	serviceNames map[string]string,
	integrationNames map[string]string,
) IncidentAlert {
	if alert.ServiceID == "" {
		alert.ServiceID = strings.TrimSpace(incident.Service.ID)
	}
	if alert.ServiceName == "" {
		alert.ServiceName = firstNonBlank(serviceNames[alert.ServiceID], incident.Service.Summary)
	}
	if alert.IntegrationName == "" && alert.IntegrationID != "" {
		alert.IntegrationName = integrationNames[alert.IntegrationID]
	}
	return alert
}

type factBuilder struct {
	facts []sdk.Fact
	seen  map[string]struct{}
	err   error
}

func (b *factBuilder) add(fact sdk.Fact, err error) {
	if b.err != nil {
		return
	}
	if err != nil {
		b.err = err
		return
	}
	key := fact.Kind + "\x00" + fact.StableKey
	if _, duplicate := b.seen[key]; duplicate {
		return
	}
	b.seen[key] = struct{}{}
	b.facts = append(b.facts, fact)
}
