// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package pagerduty reads PagerDuty incident and live-configuration evidence
// through the PagerDuty REST API and converts it into collector SDK facts.
//
// The reader, normalization, pagination, redaction, and fact-construction
// logic is ported from go/internal/collector/pagerduty in eshu-hq/eshu so the
// extracted collector emits the same fact kinds, stable keys, and payloads.
// The package imports only the standard library, the published SDK modules,
// and this module's internal helpers.
package pagerduty
