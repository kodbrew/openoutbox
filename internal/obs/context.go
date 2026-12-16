package obs

import (
	"context"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// acc is the per-request (Middleware) or per-job (Run) accumulator: the DB tracer, the transport and Inject add to
// it; the request's http.request line and the job's job.finished line write it.
type acc struct {
	dbCount, dbNanos, outCount, outNanos, jobsCount atomic.Int64

	job, jobID string // set for a job: every log line inside it carries job / job_id

	mu      sync.Mutex
	errType string // SetErrorType (the last one wins)
	dbErr   string // the first failed statement's SQLSTATE
}

type accKey struct{}

func withAcc(ctx context.Context, a *acc) context.Context { return context.WithValue(ctx, accKey{}, a) }

func accFrom(ctx context.Context) *acc {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(accKey{}).(*acc)
	return a
}

func (a *acc) addDB(d time.Duration) {
	a.dbCount.Add(1)
	a.dbNanos.Add(int64(d))
}

func (a *acc) setDBErr(code string) {
	a.mu.Lock()
	if a.dbErr == "" {
		a.dbErr = code
	}
	a.mu.Unlock()
}

func (a *acc) setErrType(t string) {
	a.mu.Lock()
	a.errType = t
	a.mu.Unlock()
}

// failureType is the error class of a failed request or job: SetErrorType, else the SQLSTATE of a failed statement.
func (a *acc) failureType() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.errType != "" {
		return a.errType
	}
	return a.dbErr
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// errTypeRe is the format of an error class: lower case, [a-z0-9_.-], at most 64 characters.
var errTypeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// SetErrorType records the error class of the current request or job (e.g. "ses.throttled"): error.type on the
// current span at once, and err_type on the request's line / error.type on the job's span when it fails. A class that
// is not lower-case [a-z0-9_.-] (at most 64 characters) or that the scrubber would change is ignored.
func SetErrorType(ctx context.Context, class string) {
	if !errTypeRe.MatchString(class) || scrubString(class) != class {
		return
	}
	if a := accFrom(ctx); a != nil {
		a.setErrType(class)
	}
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(attribute.String("error.type", class))
	}
}

// Inject returns the W3C trace context of ctx as a carrier ({"traceparent": …}) to store with a queued job, so Run can
// link to it later; nil when ctx has no span. It counts the job on the current request (jobs_count).
func Inject(ctx context.Context) map[string]string {
	if a := accFrom(ctx); a != nil {
		a.jobsCount.Add(1)
	}
	carrier := map[string]string{}
	propagation.TraceContext{}.Inject(ctx, propagation.MapCarrier(carrier))
	if len(carrier) == 0 {
		return nil
	}
	return carrier
}
