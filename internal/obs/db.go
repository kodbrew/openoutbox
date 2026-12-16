package obs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// maxQueryText bounds db.query.text (bytes).
const maxQueryText = 2048

// Tracer is the pgx tracer (pgx.ConnConfig.Tracer): queries, batches and COPY FROM.
type Tracer struct{}

var (
	_ pgx.QueryTracer    = Tracer{}
	_ pgx.BatchTracer    = Tracer{}
	_ pgx.CopyFromTracer = Tracer{}
)

// DBTracer returns the pgx tracer. Inside a request or job every statement counts in db_count / db_ms and in the
// kb.db.calls counter (kb.outcome ok | error); a CLIENT span is added only under a recording parent span, so
// background loops never start root traces. Spans carry the SQL text as given (parameter placeholders, never the
// arguments) and, on failure, the SQLSTATE (never the server's message, which can quote a value).
func DBTracer() Tracer { return Tracer{} }

type dbCallKey struct{}

type dbCall struct {
	start      time.Time
	acc        *acc
	span       trace.Span
	statements int   // batch: statements seen
	err        error // batch: first failed statement
}

// TraceQueryStart implements pgx.QueryTracer.
func (Tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	op := dbOperation(data.SQL)
	return dbStart(ctx, firstNonEmpty(op, "db.query"), data.SQL, op)
}

// TraceQueryEnd implements pgx.QueryTracer.
func (Tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	dbEnd(ctx, data.Err, 1)
}

// TraceBatchStart implements pgx.BatchTracer: one span "BATCH" over the whole batch.
func (Tracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	ctx = dbStart(ctx, "BATCH", "", "BATCH")
	if call, _ := ctx.Value(dbCallKey{}).(*dbCall); call != nil && call.span != nil && data.Batch != nil {
		call.span.SetAttributes(attribute.Int("db.operation.batch.size", data.Batch.Len()))
	}
	return ctx
}

// TraceBatchQuery implements pgx.BatchTracer: every statement of a batch counts.
func (Tracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	call, _ := ctx.Value(dbCallKey{}).(*dbCall)
	if call == nil {
		return
	}
	call.statements++
	if data.Err != nil && !errors.Is(data.Err, pgx.ErrNoRows) && call.err == nil {
		call.err = data.Err
	}
}

// TraceBatchEnd implements pgx.BatchTracer.
func (Tracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchEndData) {
	call, _ := ctx.Value(dbCallKey{}).(*dbCall)
	if call == nil {
		return
	}
	err := data.Err
	if err == nil {
		err = call.err
	}
	dbEnd(ctx, err, max(call.statements, 1))
}

// TraceCopyFromStart implements pgx.CopyFromTracer: a span "COPY" (table name, no rows).
func (Tracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromStartData) context.Context {
	return dbStart(ctx, "COPY", "COPY "+data.TableName.Sanitize(), "COPY")
}

// TraceCopyFromEnd implements pgx.CopyFromTracer.
func (Tracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromEndData) {
	dbEnd(ctx, data.Err, 1)
}

func dbStart(ctx context.Context, name, text, op string) context.Context {
	call := &dbCall{start: time.Now(), acc: accFrom(ctx)}
	if trace.SpanFromContext(ctx).IsRecording() {
		attrs := []attribute.KeyValue{attribute.String("db.system.name", "postgresql")}
		if text != "" {
			if len(text) > maxQueryText {
				text = strings.ToValidUTF8(text[:maxQueryText], "")
			}
			attrs = append(attrs, attribute.String("db.query.text", text))
		}
		if op != "" {
			attrs = append(attrs, attribute.String("db.operation.name", op))
		}
		ctx, call.span = cur().tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	} else if call.acc == nil {
		return ctx
	}
	return context.WithValue(ctx, dbCallKey{}, call)
}

// dbEnd closes a call that ran n statements.
func dbEnd(ctx context.Context, err error, n int) {
	call, _ := ctx.Value(dbCallKey{}).(*dbCall)
	if call == nil {
		return
	}
	failed := err != nil && !errors.Is(err, pgx.ErrNoRows)
	if a := call.acc; a != nil {
		a.dbCount.Add(int64(n))
		a.dbNanos.Add(int64(time.Since(call.start)))
		outcome := outcomeOK
		if failed {
			outcome = outcomeError
			var pg *pgconn.PgError
			if errors.As(err, &pg) {
				a.setDBErr(pg.Code)
			}
		}
		cur().dbCalls.Add(ctx, int64(n), metric.WithAttributes(attribute.String("kb.outcome", outcome)))
	}
	if call.span != nil {
		if failed {
			typ, desc := queryError(err)
			call.span.SetAttributes(attribute.String("error.type", typ))
			call.span.SetStatus(codes.Error, desc)
		}
		call.span.End()
	}
}

// dbOperation is the SQL statement's first keyword ("SELECT"), "" when there is none.
func dbOperation(sql string) string {
	s := strings.TrimLeft(sql, " \t\r\n(")
	i := 0
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
		i++
	}
	if i == 0 || i > 12 {
		return ""
	}
	return strings.ToUpper(s[:i])
}

func queryError(err error) (typ, desc string) {
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg):
		return pg.Code, "SQLSTATE " + pg.Code
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", "context deadline exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled", "context canceled"
	}
	return "_OTHER", "query failed"
}
