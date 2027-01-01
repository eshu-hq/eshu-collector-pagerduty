// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/health"
	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"
	"github.com/eshu-hq/eshu-sdk/collector/transport"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"

	collector "github.com/eshu-hq/eshu-collector-pagerduty"
)

// serviceVersion mirrors manifest.yaml metadata.version for the OTEL
// service.version resource attribute.
const serviceVersion = "0.2.1"

// deps are the process inputs the command reads, injectable for tests.
type deps struct {
	getenv     func(string) string
	now        func() time.Time
	httpClient transport.HTTPDoer
	executable func() (string, error)
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, deps{
		getenv:     os.Getenv,
		executable: os.Executable,
	}))
}

// run executes the command and returns the process exit code: 0 for a written
// Result of any state, 1 for a protocol or I/O failure, 2 for a usage error.
func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(args[1:], stdout, stderr, d)
	}
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	// --sdk-stdio is accepted for activation files that name it explicitly;
	// reading the Request from standard input is the only serving mode.
	_ = flags.Bool("sdk-stdio", false, "read one collector SDK host request from stdin (the default)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "collector: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	return serve(ctx, stdin, stdout, stderr, d)
}

func serve(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	monitor := health.NewMonitor(collector.DefaultResourceUse())
	request, err := collector.DecodeRequest(stdin)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "collector: %v\n", err)
		return 1
	}
	signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// BootstrapCollector extracts W3C trace context from the request (or the
	// TRACEPARENT/TRACESTATE environment fallback), records metrics for
	// Result.Telemetry, exports bounded OTLP spans, and logs canonical JSON
	// to stderr only, so stdout stays pure JSON collector.Result.
	rtCtx, rt := bootstrapTelemetry(signalCtx, stderr, request, d)

	handler := collector.Handler{Getenv: d.getenv, Now: d.now}
	if d.httpClient != nil {
		handler.HTTPClient = d.httpClient
	}
	if rt != nil {
		handler.Meter = rt.Meter("eshu-collector-pagerduty")
		handler.Tracer = rt.Tracer("eshu-collector-pagerduty")
		handler.Logger = rt.Logger
		defer func() { _ = rt.Shutdown(context.Background()) }()
	}
	result, summary := handler.Handle(rtCtx, request)
	maxResultBytes := summary.MaxResultBytes
	if maxResultBytes <= 0 {
		maxResultBytes = collector.DefaultMaxResultBytes
	}
	if rt != nil {
		attachTelemetry(rt, rtCtx, &result, maxResultBytes)
	}
	monitor.SetResource(collector.ResourceUse{MaxResultBytes: maxResultBytes})
	if summary.FailureClass != "" {
		monitor.ObserveFailure(summary.FailureClass)
	} else {
		now := time.Now
		if d.now != nil {
			now = d.now
		}
		monitor.ObserveSuccess(summary.FreshnessHint, now().UTC())
	}
	logSummary(rtCtx, stderr, rt, monitor, summary)

	if err := json.NewEncoder(stdout).Encode(result); err != nil {
		_, _ = fmt.Fprintf(stderr, "collector: write result: %v\n", errors.Unwrap(err))
		return 1
	}
	return 0
}

// attachTelemetry snapshots the claim's OTEL deltas into result.Telemetry.
// Collection runs on a context without cancellation: the claim context is
// routinely canceled (signal, deadline, host stop) by the time Handle
// returns, and the metrics recorded so far - above all the canceled claim's
// own claims_total delta - must still reach the host. After attaching, the
// marshaled result is re-checked against maxResultBytes (the Handler check
// predates telemetry): if telemetry would push the payload over budget it
// is omitted so the facts survive within budget. Every drop is a bounded
// warning on the canonical logger; no error text is logged, so nothing
// provider-shaped can reach stderr through this path.
func attachTelemetry(rt *sdkotel.CollectorRuntime, rtCtx context.Context, result *sdk.Result, maxResultBytes int) {
	collectCtx := context.WithoutCancel(rtCtx)
	tel, telErr := rt.CollectTelemetry(collectCtx)
	switch {
	case telErr != nil:
		warnTelemetry(rt, collectCtx, "collector telemetry collection failed; continuing without Result.Telemetry")
		return
	case tel == nil:
		return
	case tel.Validate() != nil:
		warnTelemetry(rt, collectCtx, "collector telemetry snapshot invalid; continuing without Result.Telemetry")
		return
	}
	result.Telemetry = tel
	if encoded, err := json.Marshal(result); err != nil || len(encoded) > maxResultBytes {
		result.Telemetry = nil
		warnTelemetry(rt, collectCtx, "collector telemetry omitted: result would exceed max_result_bytes")
	}
}

// warnTelemetry logs one bounded telemetry warning through the
// BootstrapCollector logger when one is available.
func warnTelemetry(rt *sdkotel.CollectorRuntime, ctx context.Context, msg string) {
	if rt != nil && rt.Logger != nil {
		rt.Logger.WarnContext(ctx, msg)
	}
}

// bootstrapTelemetry runs BootstrapCollector for one claim. Telemetry is
// strictly non-fatal: a bootstrap failure degrades to a JSON stderr warning
// with no Result.Telemetry rather than failing the claim. TRACEPARENT/TRACESTATE
// are read through the injectable getenv when the request carries no
// trace_context, so hosts on legacy protocols still propagate via the
// process environment.
func bootstrapTelemetry(ctx context.Context, stderr io.Writer, request collector.Request, d deps) (context.Context, *sdkotel.CollectorRuntime) {
	traceContext := request.TraceContext
	if (traceContext == nil || strings.TrimSpace(traceContext.Traceparent) == "") && d.getenv != nil {
		if tp := strings.TrimSpace(d.getenv("TRACEPARENT")); tp != "" {
			traceContext = &sdk.TraceContext{Traceparent: tp, Tracestate: strings.TrimSpace(d.getenv("TRACESTATE"))}
		}
	}
	sdkReq := sdk.Request{
		ProtocolVersion: request.ProtocolVersion,
		Claim:           request.Claim,
		Contract:        request.Contract,
		Config:          request.Config,
		TraceContext:    traceContext,
	}
	rtCtx, rt, err := sdkotel.BootstrapCollector(ctx, sdkotel.CollectorConfig{
		ServiceName:    "eshu-collector-pagerduty",
		ServiceVersion: serviceVersion,
		Component:      "collector",
		RuntimeRole:    "collector",
		LogWriter:      stderr,
	}, sdkReq)
	if err != nil {
		// No runtime logger exists yet, so fall back to a plain JSON slog
		// line: stderr stays canonical JSON even on bootstrap failure.
		slog.New(slog.NewJSONHandler(stderr, nil)).Warn("collector: telemetry bootstrap failed; continuing without Result.Telemetry")
		return ctx, nil
	}
	return rtCtx, rt
}

// logSummary writes one bounded canonical health line to stderr through the
// BootstrapCollector Logger (rt.Logger, telemetrycontract.NewLogger) when
// available, falling back to a minimal JSON slog line. The summary carries
// counts and bounded identifiers only: never a token, URL, or provider body.
// Stdout is never written here; it carries only the JSON collector.Result.
func logSummary(ctx context.Context, stderr io.Writer, rt *sdkotel.CollectorRuntime, monitor *health.Monitor[collector.ResourceUse], summary collector.Summary) {
	snapshot, resource := monitor.Snapshot()
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	if rt != nil && rt.Logger != nil {
		logger = rt.Logger
	}
	logger.InfoContext(ctx, "collector health",
		slog.Any("health", snapshot),
		slog.Any("resource", resource),
		slog.Any("claim", summary),
	)
}

// runSeed implements the `seed` subcommand used by the component-extension
// host init container: it stages this binary and the embedded component
// manifest into the --dest directory through the shared SDK seed command,
// stamping --image-ref (or COLLECTOR_IMAGE_REF) into the manifest. It returns
// 2 for a usage or image-reference mistake and 1 for any other failure.
func runSeed(args []string, stdout, stderr io.Writer, d deps) int {
	exe, err := d.executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "collector: locate executable: %v\n", err)
		return 1
	}
	if err := sdkseed.Run(args, stdout, d.getenv, exe, collector.ManifestYAML()); err != nil {
		_, _ = fmt.Fprintf(stderr, "collector: %v\n", err)
		if errors.Is(err, sdkseed.ErrUsage) || errors.Is(err, sdkseed.ErrInvalidImageRef) {
			return 2
		}
		return 1
	}
	return 0
}
