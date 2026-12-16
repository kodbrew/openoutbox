package obs

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// ErrRetry marks a job error as "will be retried": wrap it (fmt.Errorf("%w: ...", obs.ErrRetry)) and job.finished
// gets outcome retry at warn level instead of error.
var ErrRetry = errors.New("retry")

// JobOption configures Run.
type JobOption func(*jobConfig)

type jobConfig struct{ id string }

// WithJobID sets the job_id log field.
func WithJobID(id string) JobOption { return func(c *jobConfig) { c.id = id } }

// Run executes fn as a background job: a CONSUMER span "process <name>" (a child of the carrier's trace, or for a
// link-mode job such as JobSend a new root span linked to it; a root span when the carrier has none), job / job_id on
// every log line inside it, db_count / out_count accounting, the kb.job.duration histogram and one job.finished line
// (ok → info, or debug for a quiet job such as JobSend; retry → warn; error → error with the err object). A panic in
// fn is logged on job.finished (outcome error, err with the stack) and re-raised for the goroutine's Recover. fn's
// error is returned. Without Init, Run only calls fn.
func Run(ctx context.Context, name string, carrier map[string]string, fn func(ctx context.Context) error, opts ...JobOption) (err error) {
	rt := cur()
	if !rt.ready {
		return fn(ctx)
	}
	var cfg jobConfig
	for _, o := range opts {
		o(&cfg)
	}
	if parent := accFrom(ctx); parent != nil {
		parent.jobsCount.Add(1)
	}
	a := &acc{job: name, jobID: cfg.id}
	link := linkJobs[name]
	var origin trace.SpanContext
	if len(carrier) > 0 {
		origin = trace.SpanContextFromContext(propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier(carrier)))
	}
	scheduled := !origin.IsValid()
	if !scheduled && !link {
		ctx = trace.ContextWithRemoteSpanContext(ctx, origin)
	} else {
		ctx = trace.ContextWithSpanContext(ctx, trace.SpanContext{}) // never inherit an unrelated span
	}
	ctx = withAcc(ctx, a)
	startOpts := []trace.SpanStartOption{
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.operation.type", "process"),
			attribute.String("messaging.operation.name", "process"),
			attribute.String("messaging.destination.name", name),
			attribute.String("messaging.system", "kodbrew"),
			attribute.String("kb.job.name", name),
			attribute.Bool("kb.job.scheduled", scheduled),
		),
	}
	if link {
		startOpts = append(startOpts, trace.WithNewRoot())
		if origin.IsValid() {
			startOpts = append(startOpts, trace.WithLinks(trace.Link{SpanContext: origin}))
		}
	}
	ctx, span := rt.tracer.Start(ctx, "process "+name, startOpts...)
	start := time.Now()

	defer func() {
		outcome := "ok"
		var logErr error
		p := recover()
		if p != nil {
			a.setErrType("panic")
			outcome, logErr = "error", newPanicError(p)
		} else if err != nil {
			outcome, logErr = "error", err
			if errors.Is(err, ErrRetry) {
				outcome = "retry"
			}
		}
		if outcome != "ok" {
			span.SetStatus(codes.Error, "")
			span.SetAttributes(attribute.String("error.type", firstNonEmpty(a.failureType(), "_OTHER")))
		}
		d := time.Since(start)
		la := []slog.Attr{slog.String("event", "job.finished"), slog.String("job", name)}
		if cfg.id != "" {
			la = append(la, slog.String("job_id", cfg.id))
		}
		la = append(la,
			slog.Float64("duration_ms", ms(d)),
			slog.String("outcome", outcome),
			slog.Int64("db_count", a.dbCount.Load()),
			slog.Float64("db_ms", ms(time.Duration(a.dbNanos.Load()))),
			slog.Int64("out_count", a.outCount.Load()),
			slog.Float64("out_ms", ms(time.Duration(a.outNanos.Load()))),
			slog.Int64("jobs_count", a.jobsCount.Load()),
		)
		if logErr != nil {
			la = append(la, Err(logErr))
		}
		level := slog.LevelInfo
		switch {
		case outcome == "retry":
			level = slog.LevelWarn
		case outcome == "error":
			level = slog.LevelError
		case quietJobs[name]:
			level = slog.LevelDebug
		}
		rt.log.LogAttrs(ctx, level, "job finished", la...)
		metricOutcome := outcomeOK
		if outcome != "ok" {
			metricOutcome = outcomeError // a retry is a failed run
		}
		rt.jobDur.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("kb.job.name", name),
			attribute.String("kb.outcome", metricOutcome)))
		span.End()
		if p != nil {
			// Re-raised: the goroutine's Recover writes process.crashed and the process exits (restart, alert).
			panic(p)
		}
	}()
	return fn(ctx)
}

// exitProcess ends the process after a crash line (replaced in tests).
var exitProcess = os.Exit

// crashFlushTimeout bounds the span / metric flush before the process exits.
const crashFlushTimeout = 2 * time.Second

// Go runs fn in a new goroutine with Recover deferred (the service's long-running loops).
func Go(ctx context.Context, name string, fn func(ctx context.Context)) {
	go func() {
		defer Recover(ctx, name)
		fn(ctx)
	}()
}

// Recover is the first deferred call of a goroutine the service starts itself: without a panic it does nothing;
// after one it writes ONE process.crashed line (goroutine name, err with the stack as one escaped string) instead of
// the runtime's multi-line stack on stderr, flushes the telemetry (at most 2 s) and exits with code 2, as an
// unrecovered panic would.
func Recover(ctx context.Context, name string) {
	v := recover()
	if v == nil {
		return
	}
	crash(ctx, name, v)
}

func crash(ctx context.Context, name string, v any) {
	defer exitProcess(2)
	if ctx == nil {
		ctx = context.Background()
	}
	rt := cur()
	log := rt.log
	if !rt.ready {
		log = slog.Default()
	}
	func() {
		defer func() { _ = recover() }() // a broken handler must not stop the exit
		log.LogAttrs(ctx, slog.LevelError, "goroutine panicked",
			slog.String("event", "process.crashed"),
			slog.String("origin", "panic"),
			slog.String("goroutine", name),
			Err(newPanicError(v)))
	}()
	if rt.flush != nil {
		fctx, cancel := context.WithTimeout(context.Background(), crashFlushTimeout)
		defer cancel()
		_ = rt.flush(fctx)
	}
}
