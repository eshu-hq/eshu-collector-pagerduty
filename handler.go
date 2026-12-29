// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otelmetric "go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu-collector-pagerduty/internal/pagerduty"
	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

var pagerDutyStatusPolicy = transport.StatusPolicy{
	AuthDeniedClass: transport.FailureAuthDenied,
	NotFoundClass:   transport.FailureNotFound,
	// The client refuses redirects (transport.NoRedirectHTTPClient), so a 3xx
	// is a misconfigured provider endpoint, not a transient fault.
	TerminalRedirects: true,
}

// Handler turns one host Request into one SDK Result.
type Handler struct {
	// Getenv reads the process environment; nil selects os.Getenv. The
	// activation config names the variable that holds the API token.
	Getenv func(string) string
	// Now is the collection clock; nil selects time.Now. The incident window,
	// the generation observation time, and every fact observation time come
	// from it.
	Now func() time.Time
	// HTTPClient performs PagerDuty requests; nil selects a bounded client
	// that does not follow redirects.
	HTTPClient transport.HTTPDoer
	// Metrics collects eshu_dp_pagerduty_collector_* telemetry across claims;
	// nil creates a per-claim recorder so Summary.Metrics is always populated.
	Metrics *Metrics
	// Meter, when set, binds the claim's Metrics recorder to OTEL instruments
	// (Metrics.BindMeter) so observations also land in sdk.Result.Telemetry
	// through the command's BootstrapCollector runtime. Binding is
	// non-fatal: a bind failure keeps legacy Snapshot/FormatPrometheus
	// recording. Nil keeps legacy-only recording.
	Meter otelmetric.Meter
	// Tracer, when set, emits the bounded pagerduty.collect root span and one
	// pagerduty.api child span per provider call, carrying only closed-set
	// operation, status-class, state, and failure-class tokens plus counts.
	// Nil selects a no-op tracer.
	Tracer trace.Tracer
	// Logger, when set, receives one bounded canonical claim log line per
	// Handle call (state, failure class, counts, duration). The command
	// passes the BootstrapCollector Logger, which writes JSON to stderr.
	// Nil disables Handler-level logging.
	Logger *slog.Logger
}

func (h Handler) tracer() trace.Tracer {
	if h.Tracer != nil {
		return h.Tracer
	}
	return noop.NewTracerProvider().Tracer("pagerduty-collector")
}

// Summary is the bounded view of one Handle call, written to stderr for a
// local run. The durable metric path is sdk.Result.Telemetry (the host's
// process runner keeps only a byte count of stderr), so this is the local
// debugging view. It carries counts and bounded identifiers only, so it is
// safe to log.
type Summary struct {
	State            sdk.ResultState    `json:"state"`
	FailureClass     string             `json:"failure_class,omitempty"`
	FailureOperation string             `json:"failure_operation,omitempty"`
	HTTPStatus       int                `json:"http_status,omitempty"`
	FactCount        int                `json:"fact_count"`
	FactsByKind      map[string]int     `json:"facts_by_kind,omitempty"`
	WarningCount     int                `json:"warning_count,omitempty"`
	PagesFetched     int                `json:"pages_fetched,omitempty"`
	Redactions       int                `json:"redactions,omitempty"`
	DeadlineSkips    int                `json:"deadline_skips,omitempty"`
	Truncated        bool               `json:"truncated,omitempty"`
	ResultBytes      int                `json:"result_bytes,omitempty"`
	MaxResultBytes   int                `json:"max_result_bytes,omitempty"`
	FreshnessHint    string             `json:"freshness_hint,omitempty"`
	DurationMS       int64              `json:"duration_ms"`
	Metrics          map[string]float64 `json:"metrics,omitempty"`
}

func (h Handler) getenv(key string) string {
	if h.Getenv != nil {
		return h.Getenv(key)
	}
	return os.Getenv(key)
}

func (h Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

const (
	// maxDeadlineMargin caps how long before the claim deadline the collector
	// stops starting provider calls.
	maxDeadlineMargin = 2 * time.Second
	// deadlineMarginDivisor makes the margin 5% of the remaining claim time.
	deadlineMarginDivisor = 20
)

// clampedDeadlineTimeout returns how long the collector may work on a claim:
// the time left until deadline minus a safety margin of min(2s, 5% of the
// time left). The host kills the process at the claim deadline, which is the
// initial lease expiry and is not extended by heartbeats, so the collector
// stops a little earlier and ends with a retryable result of its own instead
// of being killed mid-request. It reports false when there is no deadline or
// none left; the caller's expired-deadline check handles the latter.
func clampedDeadlineTimeout(now, deadline time.Time) (time.Duration, bool) {
	if deadline.IsZero() {
		return 0, false
	}
	remaining := deadline.Sub(now)
	if remaining <= 0 {
		return 0, false
	}
	margin := min(maxDeadlineMargin, remaining/deadlineMarginDivisor)
	return remaining - margin, true
}

// Handle runs one claim. It never returns an error: every outcome, including
// a configuration problem or a provider failure, is a Result whose state the
// host maps to a claim action. The returned claim equals the request claim, as
// the host requires.
func (h Handler) Handle(ctx context.Context, request Request) (sdk.Result, Summary) {
	claim := request.Claim
	startedAt := h.now().UTC()
	wallStart := time.Now()
	metrics := h.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	if h.Meter != nil {
		// Binding is non-fatal: legacy recording continues either way.
		_ = metrics.BindMeter(h.Meter)
	}
	tracer := h.tracer()
	ctx, span := tracer.Start(ctx, "pagerduty.collect", trace.WithAttributes(
		attribute.String("collector_kind", CollectorKind),
	))
	defer span.End()
	effectiveMaxResultBytes := DefaultMaxResultBytes
	if timeout, ok := clampedDeadlineTimeout(startedAt, claim.Deadline); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	finish := func(result sdk.Result, summary Summary) (sdk.Result, Summary) {
		summary.State = result.State
		summary.DurationMS = h.now().UTC().Sub(startedAt).Milliseconds()
		if summary.MaxResultBytes <= 0 {
			summary.MaxResultBytes = effectiveMaxResultBytes
		}
		metrics.observeClaim(ctx, summary)
		summary.Metrics = metrics.Snapshot()
		span.SetAttributes(
			attribute.String("state", boundedLabelValue(string(result.State), "unknown")),
			attribute.String("failure_class", boundedLabelValue(summary.FailureClass, "none")),
			attribute.Int("fact_count", summary.FactCount),
		)
		if summary.FailureClass != "" {
			span.SetStatus(codes.Error, boundedLabelValue(summary.FailureClass, "unknown"))
		} else {
			span.SetStatus(codes.Ok, "")
		}
		if h.Logger != nil {
			h.Logger.InfoContext(ctx, "pagerduty claim handled",
				slog.String("state", boundedLabelValue(string(result.State), "unknown")),
				slog.String("failure_class", boundedLabelValue(summary.FailureClass, "none")),
				slog.Int("fact_count", summary.FactCount),
				slog.Int("warning_count", summary.WarningCount),
				slog.Int64("duration_ms", summary.DurationMS),
			)
		}
		return result, summary
	}
	fail := func(class string, terminal bool, retryAfter time.Duration) (sdk.Result, Summary) {
		return finish(failureResult(claim, startedAt, class, terminal, retryAfter), Summary{FailureClass: class})
	}

	if claim.CollectorKind != CollectorKind {
		return fail(FailureClassInvalidClaim, true, 0)
	}
	if !claim.Deadline.IsZero() && !startedAt.Before(claim.Deadline) {
		return fail(FailureClassDeadlineExceeded, false, 0)
	}
	config, err := ParseConfig(request.Config, h.getenv)
	if err != nil {
		var cfgErr configError
		if errors.As(err, &cfgErr) {
			return fail(cfgErr.class, true, 0)
		}
		return fail(FailureClassConfigInvalid, true, 0)
	}
	effectiveMaxResultBytes = config.MaxResultBytes
	if claim.Scope.ID != config.Target.ScopeID {
		return fail(FailureClassScopeNotConfigured, true, 0)
	}
	clientNow := func() time.Time {
		if h.Now == nil {
			return time.Now()
		}
		if delta := h.Now().UTC().Sub(startedAt); delta > 0 {
			return wallStart.Add(delta)
		}
		return time.Now()
	}
	// startRequest opens the pagerduty.api span before the HTTP exchange
	// and closes it with the bounded status class (Error at 4xx/5xx or on a
	// transport failure), so span durations cover the real provider call.
	startRequest := func(reqCtx context.Context, operation string) (context.Context, func(int)) {
		reqCtx, apiSpan := tracer.Start(reqCtx, "pagerduty.api", trace.WithAttributes(
			attribute.String("operation", boundedLabelValue(operation, "unknown")),
		))
		return reqCtx, func(statusCode int) {
			statusClass := statusCodeClass(statusCode)
			apiSpan.SetAttributes(attribute.String("status_class", statusClass))
			if statusCode <= 0 || statusCode >= 400 {
				apiSpan.SetStatus(codes.Error, statusClass)
			} else {
				apiSpan.SetStatus(codes.Ok, "")
			}
			apiSpan.End()
		}
	}
	onRequest := func(operation string, statusCode int) {
		metrics.observeAPIRequest(ctx, operation, statusCode)
	}
	client, err := pagerduty.NewClient(pagerduty.ClientConfig{
		BaseURL:      config.Target.APIBaseURL,
		Token:        config.Token,
		Client:       h.HTTPClient,
		Now:          clientNow,
		OnRequest:    onRequest,
		StartRequest: startRequest,
	})
	if err != nil {
		return fail(FailureClassConfigInvalid, true, 0)
	}

	window := pagerduty.CollectionWindow{Since: startedAt.Add(-config.Target.IncidentLookback), Until: startedAt}
	evidence, err := client.CollectIncidentEvidence(ctx, config.Target, window)
	if err != nil {
		return h.providerFailure(ctx, claim, startedAt, err, finish)
	}
	var configEvidence pagerduty.ConfigCollectionResult
	if config.Target.ConfigValidationEnabled || len(config.Target.AllowedServiceIDs) > 0 {
		if ctx.Err() != nil {
			configEvidence.Partial = true
			configEvidence.Truncated = true
			configEvidence.Warnings = append(configEvidence.Warnings, pagerduty.ConfigWarning{
				ResourceClass: pagerduty.ConfigResourceClassService,
				Reason:        pagerduty.ConfigWarningDeadlineBudget,
			})
		} else {
			configEvidence, err = client.CollectConfigEvidence(ctx, config.Target)
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) && (len(evidence.Incidents) > 0 || len(evidence.Warnings) > 0) {
					configEvidence.Partial = true
					configEvidence.Truncated = true
					configEvidence.Warnings = append(configEvidence.Warnings, pagerduty.ConfigWarning{
						ResourceClass: pagerduty.ConfigResourceClassService,
						Reason:        pagerduty.ConfigWarningDeadlineBudget,
					})
				} else {
					return h.providerFailure(ctx, claim, startedAt, err, finish)
				}
			}
		}
	}

	facts, err := pagerduty.BuildFacts(pagerduty.EnvelopeContext{
		ScopeID:             config.Target.ScopeID,
		GenerationID:        claim.GenerationID,
		CollectorInstanceID: claim.InstanceID,
		SourceSystem:        claim.SourceSystem,
		ObservedAt:          startedAt,
		SourceURI:           config.Target.SourceURI,
		RefFallbackURI:      firstNonBlank(config.Target.SourceURI, config.Target.APIBaseURL, pagerduty.DefaultAPIBaseURL),
	}, evidence, configEvidence)
	if err != nil {
		return fail(FailureClassFactInvalid, true, 0)
	}

	summary := Summary{
		FactCount:      len(facts),
		FactsByKind:    countByKind(facts),
		WarningCount:   len(evidence.Warnings) + len(configEvidence.Warnings),
		PagesFetched:   evidence.PagesFetched + configEvidence.PagesFetched,
		Redactions:     configEvidence.Redactions,
		DeadlineSkips:  evidence.DeadlineSkips,
		Truncated:      evidence.Truncated || configEvidence.Truncated,
		MaxResultBytes: config.MaxResultBytes,
	}
	hint := pagerduty.FreshnessHint(facts)
	summary.FreshnessHint = hint
	generation := sdk.Generation{ID: claim.GenerationID, ObservedAt: startedAt, FreshnessHint: hint}
	latencyMS := int(h.now().UTC().Sub(startedAt).Milliseconds())

	result := sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           sdk.ResultComplete,
		Claim:           claim,
		Generation:      generation,
		Facts:           facts,
		Statuses:        []sdk.Status{{Class: sdk.StatusComplete, FactCount: len(facts), SourceLatencyMS: latencyMS}},
	}
	if summary.WarningCount > 0 || configEvidence.Partial {
		result.State = sdk.ResultPartial
		result.Statuses = []sdk.Status{{
			Class:           sdk.StatusWarning,
			Partial:         true,
			WarningCount:    summary.WarningCount,
			FactCount:       len(facts),
			SourceLatencyMS: latencyMS,
		}}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return fail(FailureClassFactInvalid, true, 0)
	}
	summary.ResultBytes = len(encoded)
	if len(encoded) > config.MaxResultBytes {
		return fail(FailureClassResultTooLarge, true, 0)
	}
	return finish(result, summary)
}

// providerFailure maps a PagerDuty read failure to a bounded Result.
func (h Handler) providerFailure(
	ctx context.Context,
	claim sdk.Claim,
	observedAt time.Time,
	err error,
	finish func(sdk.Result, Summary) (sdk.Result, Summary),
) (sdk.Result, Summary) {
	failure := transport.ClassifyProviderFailure("pagerduty", err, pagerDutyStatusPolicy, transport.FailureRetryable)
	class := failure.FailureClass()
	terminal := failure.TerminalFailure()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		class, terminal = FailureClassDeadlineExceeded, false
	case errors.Is(ctx.Err(), context.Canceled):
		class, terminal = FailureClassCanceled, false
	}
	return finish(
		failureResult(claim, observedAt, class, terminal, failure.RetryAfterDelay()),
		Summary{FailureClass: class, FailureOperation: failure.FailureOperation(), HTTPStatus: failure.FailureStatusCode()},
	)
}

func countByKind(facts []sdk.Fact) map[string]int {
	counts := map[string]int{}
	for _, fact := range facts {
		counts[fact.Kind]++
	}
	return counts
}
