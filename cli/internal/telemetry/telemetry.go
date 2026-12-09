// Package telemetry gives the CLI OpenTelemetry-shaped logs and traces.
//
// Logs go through log/slog and the official otelslog bridge. By default they
// are written as OTLP/JSON, one record per line, to
// $XDG_STATE_HOME/terrier/logs/terrier-cli-YYYY-MM-DD.jsonl. When the standard
// OTEL_EXPORTER_OTLP_ENDPOINT (or the _LOGS_/_TRACES_ variants) is set, logs
// and spans are also sent over OTLP/HTTP.
//
// Titles, URLs, bodies and paths stay out of the log unless
// TERRIER_LOG_CONTENT=1 (see Content and Err).
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Service is the service.name of the CLI.
const Service = "terrier-cli"

const scopeName = "dev.shiroinock.terrier/cli"

var current atomic.Pointer[slog.Logger]

func init() { current.Store(slog.New(slog.DiscardHandler)) }

// Logger is the process's logger: discards until Setup runs.
func Logger() *slog.Logger { return current.Load() }

// Options of Setup.
type Options struct {
	Version  string
	StateDir string // logs go to <StateDir>/logs
}

// Telemetry is what Setup started.
type Telemetry struct {
	lp *sdklog.LoggerProvider
	tp *sdktrace.TracerProvider

	mu      sync.Mutex
	rootCtx context.Context // the command's span, for records logged without a context
}

// Level reads TERRIER_LOG_LEVEL (debug, info, warn, error; default info).
// OTEL_LOG_LEVEL is deliberately not read: in OpenTelemetry it sets the SDK's
// own diagnostics, not what the application emits.
func Level() slog.Level {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TERRIER_LOG_LEVEL"))) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

func envSet(names ...string) bool {
	for _, n := range names {
		if strings.TrimSpace(os.Getenv(n)) != "" {
			return true
		}
	}
	return false
}

func protocolOK(signal string) bool {
	p := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_" + signal + "_PROTOCOL"))
	if p == "" {
		p = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	}
	return p == "" || p == "http/protobuf"
}

var (
	warnMu   sync.Mutex
	warnSeen = map[string]bool{}
)

// warn prints each distinct message once on stderr.
func warn(msg string) {
	warnMu.Lock()
	seen := warnSeen[msg]
	warnSeen[msg] = true
	warnMu.Unlock()
	if !seen {
		fmt.Fprintln(os.Stderr, "terrier: テレメトリ:", msg)
	}
}

func innerType(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return fmt.Sprintf("%T", err)
		}
		err = u
	}
}

// Setup starts logging and tracing and installs the result as Logger(). It
// never fails the command: problems are reported on stderr once and the
// affected part is skipped. OTEL_SDK_DISABLED=true turns everything off.
func Setup(ctx context.Context, o Options) *Telemetry {
	t := &Telemetry{rootCtx: context.Background()}
	if strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true") {
		return t
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		warn("送れなかった、または書けなかった: " + innerType(err))
	}))
	res := resource.NewSchemaless(
		attribute.String("service.name", Service),
		attribute.String("service.version", o.Version),
		attribute.String("os.type", runtime.GOOS),
	)

	var lopts []sdklog.LoggerProviderOption
	lopts = append(lopts, sdklog.WithResource(res))
	if o.StateDir != "" {
		fe := &fileExporter{w: newDailyFile(LogDir(o.StateDir), Service)}
		lopts = append(lopts, sdklog.WithProcessor(sdklog.NewSimpleProcessor(fe)))
	}
	if envSet("OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT") {
		if !protocolOK("LOGS") {
			warn("OTEL_EXPORTER_OTLP_PROTOCOL は http/protobuf だけに対応している(それで送る)")
		}
		if exp, err := otlploghttp.New(ctx); err != nil {
			warn("ログの送り先を作れない: " + fmt.Sprintf("%T", err))
		} else {
			lopts = append(lopts, sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)))
		}
	}
	t.lp = sdklog.NewLoggerProvider(lopts...)

	topts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if envSet("OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") {
		if exp, err := otlptracehttp.New(ctx); err != nil {
			warn("スパンの送り先を作れない: " + fmt.Sprintf("%T", err))
		} else {
			topts = append(topts, sdktrace.WithBatcher(exp))
		}
	}
	t.tp = sdktrace.NewTracerProvider(topts...)
	otel.SetTracerProvider(t.tp)

	lv := new(slog.LevelVar)
	lv.Set(Level())
	h := &handler{inner: otelslog.NewHandler(scopeName, otelslog.WithLoggerProvider(t.lp), otelslog.WithVersion(o.Version)),
		level: lv, fallback: t.root}
	current.Store(slog.New(h))
	return t
}

func (t *Telemetry) root() context.Context {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rootCtx
}

// Start opens the span of one command (one ingest, one import, one index build…)
// and makes it the trace that records logged without a context belong to.
// Call the returned func with the command's error when it finishes.
func (t *Telemetry) Start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, func(error)) {
	if t.tp == nil {
		return ctx, func(error) {}
	}
	ctx, span := t.tp.Tracer(scopeName).Start(ctx, name, trace.WithAttributes(attrs...))
	t.mu.Lock()
	t.rootCtx = ctx
	t.mu.Unlock()
	start := time.Now()
	Logger().InfoContext(ctx, "started", "command", name)
	return ctx, func(err error) {
		l := Logger()
		if err != nil {
			l.ErrorContext(ctx, "failed", "command", name, "duration_ms", time.Since(start).Milliseconds(), Err(err))
			span.SetStatus(codes.Error, "failed")
		} else {
			l.InfoContext(ctx, "finished", "command", name, "duration_ms", time.Since(start).Milliseconds())
		}
		span.End()
	}
}

// Shutdown flushes and stops the exporters (bounded to a few seconds).
func (t *Telemetry) Shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if t.tp != nil {
		_ = t.tp.Shutdown(ctx)
	}
	if t.lp != nil {
		_ = t.lp.Shutdown(ctx)
	}
	current.Store(slog.New(slog.DiscardHandler))
}

// handler applies TERRIER_LOG_LEVEL and, for records logged without a context,
// ties them to the command's span so the whole run shares one TraceId.
type handler struct {
	inner    slog.Handler
	level    *slog.LevelVar
	fallback func() context.Context
}

func (h *handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level.Level() }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		ctx = h.fallback()
	}
	return h.inner.Handle(ctx, r)
}

func (h *handler) WithAttrs(a []slog.Attr) slog.Handler {
	return &handler{inner: h.inner.WithAttrs(a), level: h.level, fallback: h.fallback}
}

func (h *handler) WithGroup(n string) slog.Handler {
	return &handler{inner: h.inner.WithGroup(n), level: h.level, fallback: h.fallback}
}
