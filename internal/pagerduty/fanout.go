// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/httpx"
)

const (
	// fanoutWorkers bounds how many per-incident child fetches run at once.
	fanoutWorkers = 8
	// fanoutRequestsPerSecond caps the shared PagerDuty request rate across
	// list pages and per-incident child reads.
	fanoutRequestsPerSecond = 10
	// fanoutRateBurst is the token bucket burst for outbound PagerDuty calls.
	fanoutRateBurst = 10
	// fanoutBudgetFraction is the share of the claim-deadline budget the
	// per-incident fan-out may consume before stopping new dispatches.
	fanoutBudgetFraction = 0.8
	// maxChildRetryWait caps a provider Retry-After wait so a pathological
	// guidance value cannot stall a worker past any sane budget.
	maxChildRetryWait = 60 * time.Second
	// maxDeadlineSkipWarnings bounds per-incident deadline-budget skip
	// warnings emitted when the 80% fan-out cutoff triggers on a large sweep.
	maxDeadlineSkipWarnings = 100
)

// fanoutStopAt returns the instant the per-incident fan-out must stop starting
// new incidents: fanoutBudgetFraction of the ctx deadline budget. It reports
// false when ctx carries no deadline, in which case the fan-out runs to
// completion.
func fanoutStopAt(ctx context.Context, start time.Time) (time.Time, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return time.Time{}, false
	}
	budget := deadline.Sub(start)
	if budget <= 0 {
		return start, true
	}
	return start.Add(time.Duration(float64(budget) * fanoutBudgetFraction)), true
}

// incidentOutcome is one incident's parallel child-read result. Workers write
// only their own index; the caller assembles outcomes in incident order so
// warning and fact order stay deterministic.
type incidentOutcome struct {
	logs       []LifecycleEvent
	changes    []ChangeEvent
	alerts     []IncidentAlert
	alertsOK   bool
	logPages   int
	logTrunc   bool
	chgPages   int
	chgTrunc   bool
	alertPages int
	alertTrunc bool
	logWarn    []ConfigWarning
	chgWarn    []ConfigWarning
	alertWarn  []ConfigWarning
	fatal      error
	cancelled  bool
}

// collectChildren fans out per-incident log-entry, related change-event, and
// alert reads over fanoutWorkers goroutines and assembles results in incident
// order. A first fatal error cancels siblings. When the 80% deadline budget
// stops new dispatches (or ctx expires mid-flight), the collected remainder
// ships as partial with bounded per-incident deadline_budget skip warnings plus
// a summary deadline_budget warning instead of failing the claim.
func (c *Client) collectChildren(
	ctx context.Context,
	target TargetConfig,
	bounds paginationBounds,
	incidents []Incident,
) (result CollectionResult, err error) {
	start := c.now()
	if deadline, ok := ctx.Deadline(); ok && !start.Before(deadline) {
		return CollectionResult{}, context.DeadlineExceeded
	}
	stopAt, hasBudget := fanoutStopAt(ctx, start)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	outcomes := make([]incidentOutcome, len(incidents))
	fetch := make([]bool, len(incidents))
	for i, incident := range incidents {
		fetch[i] = safePathID.MatchString(incident.ID)
	}

	sem := make(chan struct{}, fanoutWorkers)
	var wg sync.WaitGroup
	stoppedAt := -1
dispatch:
	for i := range incidents {
		if !fetch[i] {
			continue
		}
		if hasBudget && c.now().After(stopAt) {
			stoppedAt = i
			break
		}
		select {
		case <-runCtx.Done():
			if stoppedAt < 0 {
				stoppedAt = i
			}
			break dispatch
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			outcomes[idx] = c.fetchIncidentChildren(runCtx, target, bounds, incidents[idx].ID, cancel)
		}(i)
	}
	wg.Wait()

	for _, outcome := range outcomes {
		if outcome.fatal != nil {
			return CollectionResult{}, outcome.fatal
		}
	}

	outIncidents := make([]Incident, len(incidents))
	copy(outIncidents, incidents)
	result.Incidents = outIncidents
	result.LifecycleEvents = map[string][]LifecycleEvent{}
	result.RelatedChangeEvents = map[string][]ChangeEvent{}
	result.Alerts = map[string][]IncidentAlert{}
	stopped := stoppedAt >= 0
	skipWarningsEmitted := 0
	recordSkip := func(incidentID string) {
		stopped = true
		result.DeadlineSkips++
		if skipWarningsEmitted < maxDeadlineSkipWarnings && strings.TrimSpace(incidentID) != "" {
			skipWarningsEmitted++
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassIncident,
				ResourceID:    incidentID,
				Reason:        ConfigWarningDeadlineBudget,
			})
		}
	}

	for i, incident := range outIncidents {
		if stoppedAt >= 0 && i >= stoppedAt && fetch[i] {
			recordSkip(incident.ID)
			continue
		}
		if !fetch[i] {
			result.Warnings = append(result.Warnings,
				ConfigWarning{ResourceClass: ConfigResourceClassLogEntry, Reason: ConfigWarningUnsupported},
				ConfigWarning{ResourceClass: ConfigResourceClassRelatedChangeEvent, Reason: ConfigWarningUnsupported},
			)
			continue
		}
		outcome := outcomes[i]
		if outcome.cancelled {
			recordSkip(incident.ID)
			continue
		}
		result.Warnings = append(result.Warnings, outcome.logWarn...)
		logs, droppedLogs := keepIdentified(outcome.logs, func(e LifecycleEvent) string { return e.ID })
		if droppedLogs {
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassLogEntry,
				ResourceID:    incident.ID,
				Reason:        ConfigWarningUnsupported,
			})
		}
		result.LifecycleEvents[incident.ID] = logs
		result.PagesFetched += outcome.logPages
		if outcome.logTrunc {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassLogEntry,
				ResourceID:    incident.ID,
				Reason:        ConfigWarningTruncated,
			})
		}

		result.Warnings = append(result.Warnings, outcome.chgWarn...)
		changes, droppedChanges := keepIdentified(outcome.changes, func(ch ChangeEvent) string { return ch.ID })
		if droppedChanges {
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassRelatedChangeEvent,
				ResourceID:    incident.ID,
				Reason:        ConfigWarningUnsupported,
			})
		}
		result.RelatedChangeEvents[incident.ID] = changes
		result.PagesFetched += outcome.chgPages
		if outcome.chgTrunc {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassRelatedChangeEvent,
				ResourceID:    incident.ID,
				Reason:        ConfigWarningTruncated,
			})
		}

		result.Warnings = append(result.Warnings, outcome.alertWarn...)
		result.PagesFetched += outcome.alertPages
		if outcome.alertsOK {
			alerts, droppedAlerts := keepIdentified(outcome.alerts, func(a IncidentAlert) string { return a.ID })
			if droppedAlerts {
				result.Warnings = append(result.Warnings, ConfigWarning{
					ResourceClass: ConfigResourceClassAlert,
					ResourceID:    incident.ID,
					Reason:        ConfigWarningUnsupported,
				})
			}
			result.Alerts[incident.ID] = alerts
			count := len(alerts)
			if outIncidents[i].AlertCount == nil || count > *outIncidents[i].AlertCount {
				outIncidents[i].AlertCount = &count
			}
			for _, a := range alerts {
				if strings.TrimSpace(a.RuleName) != "" {
					outIncidents[i].TriggeredByRule = a.RuleName
					break
				}
			}
		}
		if outcome.alertTrunc {
			result.Truncated = true
			result.Warnings = append(result.Warnings, ConfigWarning{
				ResourceClass: ConfigResourceClassAlert,
				ResourceID:    incident.ID,
				Reason:        ConfigWarningTruncated,
			})
		}
	}
	if stopped || ctx.Err() != nil {
		result.Truncated = true
		result.Warnings = append(result.Warnings, ConfigWarning{
			ResourceClass: ConfigResourceClassIncident,
			Reason:        ConfigWarningDeadlineBudget,
		})
	}
	return result, nil
}

// fetchIncidentChildren reads one incident's log entries, related change
// events, and alerts. The first fatal error aborts the whole fan-out through
// abort; a cancelled context records a cancelled outcome so the caller ships
// the collected remainder as partial.
func (c *Client) fetchIncidentChildren(
	ctx context.Context,
	target TargetConfig,
	bounds paginationBounds,
	incidentID string,
	abort context.CancelFunc,
) incidentOutcome {
	var out incidentOutcome
	logs, logPages, logTrunc, logWarn, logFatal, logCancelled := readChildPages(
		ctx, c.now, ConfigResourceClassLogEntry, incidentID, true, false,
		func(ctx context.Context) ([]LifecycleEvent, int, bool, error) {
			return c.listLogEntries(ctx, incidentID, target.LogEntryLimit, bounds)
		})
	if logCancelled {
		out.cancelled = true
		return out
	}
	if logFatal != nil {
		abort()
		out.fatal = logFatal
		return out
	}
	changes, chgPages, chgTrunc, chgWarn, chgFatal, chgCancelled := readChildPages(
		ctx, c.now, ConfigResourceClassRelatedChangeEvent, incidentID, false, false,
		func(ctx context.Context) ([]ChangeEvent, int, bool, error) {
			return c.listRelatedChangeEvents(ctx, incidentID, target.ChangeEventLimit, bounds)
		})
	if chgCancelled {
		out.cancelled = true
		return out
	}
	if chgFatal != nil {
		abort()
		out.fatal = chgFatal
		return out
	}
	alerts, alertPages, alertTrunc, alertWarn, alertFatal, alertCancelled := readChildPages(
		ctx, c.now, ConfigResourceClassAlert, incidentID, false, true,
		func(ctx context.Context) ([]IncidentAlert, int, bool, error) {
			return c.listIncidentAlerts(ctx, incidentID, target.LogEntryLimit, bounds)
		})
	if alertCancelled {
		out.cancelled = true
		return out
	}
	if alertFatal != nil {
		abort()
		out.fatal = alertFatal
		return out
	}
	out.logs, out.logPages, out.logTrunc = logs, logPages, logTrunc
	out.changes, out.chgPages, out.chgTrunc = changes, chgPages, chgTrunc
	out.alerts, out.alertPages, out.alertTrunc = alerts, alertPages, alertTrunc
	out.alertsOK = len(alertWarn) == 0 && alertPages > 0
	out.logWarn, out.chgWarn, out.alertWarn = logWarn, chgWarn, alertWarn
	return out
}

// readChildPages runs one paginated child fetch, retrying a retryable provider
// failure once after its Retry-After guidance (bounded by the remaining claim
// budget). When ignoreNotFound is true, a 404 Not Found degrades silently with
// zero pages so optional endpoints (such as /incidents/{id}/alerts) do not
// force partial state on accounts without that feature.
func readChildPages[T any](
	ctx context.Context,
	nowFn func() time.Time,
	resourceClass, incidentID string,
	fatalOnClientError bool,
	ignoreNotFound bool,
	fetch func(context.Context) ([]T, int, bool, error),
) (items []T, pages int, truncated bool, warnings []ConfigWarning, fatal error, cancelled bool) {
	items, pages, truncated, err := fetch(ctx)
	if err == nil {
		return items, pages, truncated, nil, nil, false
	}
	if ctx.Err() != nil {
		return nil, 0, false, nil, nil, true
	}
	if ignoreNotFound && isNotFoundError(err) {
		return nil, 0, false, nil, nil, false
	}
	limited := false
	noteLimited := func(err error) {
		var pdErr httpx.HTTPError
		if !limited && errors.As(err, &pdErr) && pdErr.StatusCode == http.StatusTooManyRequests {
			limited = true
			warnings = append(warnings, ConfigWarning{
				ResourceClass: resourceClass,
				ResourceID:    incidentID,
				Reason:        ConfigWarningRateLimited,
			})
		}
	}
	noteLimited(err)
	if !retryableChildError(err) {
		if fatalOnClientError {
			return nil, 0, false, warnings, err, false
		}
		if warning, ok := configWarningFromError(resourceClass, incidentID, err); ok {
			return nil, 0, false, append(warnings, warning), nil, false
		}
		return nil, 0, false, warnings, err, false
	}
	if wait, ok := childRetryWaitAt(ctx, nowFn, err); ok {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, 0, false, warnings, nil, true
			case <-timer.C:
			}
		}
		retryItems, retryPages, retryTrunc, retryErr := fetch(ctx)
		if retryErr == nil {
			return retryItems, retryPages, retryTrunc, warnings, nil, false
		}
		if ctx.Err() != nil {
			return nil, 0, false, warnings, nil, true
		}
		noteLimited(retryErr)
	}
	if !limited {
		warnings = append(warnings, ConfigWarning{
			ResourceClass: resourceClass,
			ResourceID:    incidentID,
			Reason:        ConfigWarningPartial,
		})
	}
	return nil, 0, false, warnings, nil, false
}

func retryableChildError(err error) bool {
	return retryableConfigError(err)
}

func childRetryWait(ctx context.Context, err error) (time.Duration, bool) {
	return childRetryWaitAt(ctx, time.Now, err)
}

func childRetryWaitAt(ctx context.Context, nowFn func() time.Time, err error) (time.Duration, bool) {
	var wait time.Duration
	var pdErr httpx.HTTPError
	if errors.As(err, &pdErr) {
		wait = pdErr.RetryAfterDelay()
	}
	if wait > maxChildRetryWait {
		wait = maxChildRetryWait
	}
	if deadline, ok := ctx.Deadline(); ok {
		now := time.Now()
		if nowFn != nil {
			now = nowFn()
		}
		if remaining := deadline.Sub(now); wait >= remaining {
			return 0, false
		}
	}
	return wait, true
}
