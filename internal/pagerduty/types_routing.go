// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import "time"

const (
	// ConfigResourceClassAlert marks per-incident alert enrichment coverage.
	ConfigResourceClassAlert = "alert"
	// ConfigResourceClassChangeEvent marks standalone change-event list coverage.
	ConfigResourceClassChangeEvent = "change_event"
	// ConfigResourceClassVendor marks vendor lookup catalog coverage.
	ConfigResourceClassVendor = "vendor"
	// ConfigResourceClassTeam marks team lookup catalog coverage.
	ConfigResourceClassTeam = "team"
	// ConfigResourceClassEscalationPolicy marks escalation policy list coverage.
	ConfigResourceClassEscalationPolicy = "escalation_policy"
	// ConfigResourceClassSchedule marks schedule list coverage.
	ConfigResourceClassSchedule = "schedule"
	// ConfigResourceClassOnCall marks current on-call list coverage.
	ConfigResourceClassOnCall = "oncall"
	// ConfigResourceClassBusinessService marks business service list coverage.
	ConfigResourceClassBusinessService = "business_service"
	// ConfigResourceClassServiceDependency marks service dependency list coverage.
	ConfigResourceClassServiceDependency = "service_dependency"

	// ServiceTypeTechnical marks a PagerDuty technical service (/services).
	ServiceTypeTechnical = "service"
	// ServiceTypeBusiness marks a PagerDuty business service (/business_services).
	ServiceTypeBusiness = "business_service"
)

// IncidentAlert is one credential-redacted PagerDuty alert grouped under an
// incident (/incidents/{id}/alerts).
type IncidentAlert struct {
	ID              string
	IncidentID      string
	ServiceID       string
	ServiceName     string
	Status          string
	Severity        string
	Summary         string
	AlertKey        string
	Source          string
	IntegrationID   string
	IntegrationName string
	RuleName        string
	SourceURL       string
	CreatedAt       time.Time
}

// EscalationPolicy is one live PagerDuty escalation policy normalized before
// fact emission.
type EscalationPolicy struct {
	ID          string
	Name        string
	Description string
	NumLoops    *int
	Teams       []Reference
	Services    []Reference
	Rules       []EscalationRule
	HTMLURL     string
}

// EscalationRule is one ordered tier in an EscalationPolicy.
type EscalationRule struct {
	ID                       string
	EscalationDelayInMinutes *int
	Targets                  []EscalationTarget
}

// EscalationTarget identifies one schedule or user in an EscalationRule using
// display names and IDs only.
type EscalationTarget struct {
	ID   string
	Type string
	Name string
}

// Schedule is one live PagerDuty on-call schedule normalized before fact
// emission.
type Schedule struct {
	ID                 string
	Name               string
	Description        string
	TimeZone           string
	Teams              []Reference
	EscalationPolicies []Reference
	CurrentOnCalls     []OnCallEntry
	HTMLURL            string
}

// OnCallEntry is one active responder shift on a Schedule, carrying user IDs
// and sanitized display names only — never phone, SMS, or private email.
type OnCallEntry struct {
	ScheduleID         string
	UserID             string
	DisplayName        string
	EscalationLevel    int
	EscalationPolicyID string
	Start              time.Time
	End                time.Time
}

// ServiceDependency is one live PagerDuty service dependency relationship.
type ServiceDependency struct {
	ID                    string
	DependencyType        string
	DependentServiceID    string
	DependentServiceType  string
	DependentServiceName  string
	SupportingServiceID   string
	SupportingServiceType string
	SupportingServiceName string
}
