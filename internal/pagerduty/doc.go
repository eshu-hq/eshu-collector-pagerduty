// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pagerduty reads PagerDuty incident and live-configuration evidence
// through the PagerDuty REST API and converts it into collector SDK facts.
//
// The package handles PagerDuty API reading, normalization, pagination,
// redaction, and fact construction, and imports only the standard library,
// the published SDK modules, and this module's internal helpers.
package pagerduty
