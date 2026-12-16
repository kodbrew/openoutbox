package obs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/trace"
)

// Line fields written by the handler itself; an attribute with one of these names is dropped.
var reservedKeys = map[string]bool{"ts": true, "level": true, "msg": true, "service_version": true, "trace_id": true, "span_id": true}

// maxDepth bounds nested groups and values.
const maxDepth = 8

// Err is the error attribute, written as {"type", "message", "fingerprint"} (+ "code" for a Postgres error, "stack"
// for a recovered panic).
func Err(err error) slog.Attr { return slog.Any("err", err) }

// ParseLevel maps LOG_LEVEL (debug | info | warn | warning | error, any case) to a level; anything else is info.
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

func levelName(l slog.Level) string {
	switch {
	case l < slog.LevelInfo:
		return "debug"
	case l < slog.LevelWarn:
		return "info"
	case l < slog.LevelError:
		return "warn"
	}
	return "error"
}

// NewLogger returns a logger writing the service's JSON lines to w (nil: stdout) at level (nil: info), without
// service_version (operator commands, tests). Init builds the service's logger itself.
func NewLogger(w io.Writer, level slog.Leveler) *slog.Logger { return newLogger(w, level, "") }

func newLogger(w io.Writer, level slog.Leveler, version string) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	if level == nil {
		level = slog.LevelInfo
	}
	return slog.New(&handler{out: &syncWriter{w: w}, level: level, version: version})
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) write(b []byte) {
	s.mu.Lock()
	_, _ = s.w.Write(b)
	s.mu.Unlock()
}

// handler writes one JSON object per record: ts, level, msg, service_version, trace_id, span_id, err, then the
// record's attributes in order (job / job_id inside Run). Every string value is scrubbed; a value under a secret key
// is [Filtered].
type handler struct {
	out     *syncWriter
	level   slog.Leveler
	version string
	pre     []preAttr
	groups  []string
}

type preAttr struct {
	groups []string
	attr   slog.Attr
}

func (h *handler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level.Level() }

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	c := *h
	c.pre = slices.Clone(h.pre)
	for _, a := range attrs {
		c.pre = append(c.pre, preAttr{groups: h.groups, attr: a})
	}
	return &c
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.groups = append(slices.Clone(h.groups), name)
	return &c
}

var bufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func (h *handler) Handle(ctx context.Context, r slog.Record) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("obs: log handler: %v", p)
		}
	}()
	buf := bufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer bufPool.Put(buf)

	t := r.Time
	if t.IsZero() {
		t = time.Now()
	}
	buf.WriteString(`{"ts":"`)
	buf.WriteString(t.UTC().Format("2006-01-02T15:04:05.000Z"))
	buf.WriteString(`","level":"`)
	buf.WriteString(levelName(r.Level))
	buf.WriteString(`","msg":`)
	msg := strings.TrimSpace(scrubString(r.Message))
	if msg == "" {
		msg = "log"
	}
	writeString(buf, msg)
	if h.version != "" {
		buf.WriteString(`,"service_version":`)
		writeString(buf, h.version)
	}
	if ctx != nil {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			buf.WriteString(`,"trace_id":"` + sc.TraceID().String() + `","span_id":"` + sc.SpanID().String() + `"`)
		}
	}

	root := newObject()
	var errV *object
	for _, p := range h.pre {
		place(root, p.groups, p.attr, &errV)
	}
	r.Attrs(func(a slog.Attr) bool {
		place(root, h.groups, a, &errV)
		return true
	})
	if a := accFrom(ctx); a != nil && a.job != "" {
		root.setIfAbsent("job", scrubString(a.job))
		if a.jobID != "" {
			root.setIfAbsent("job_id", scrubString(a.jobID))
		}
	}
	if errV != nil {
		buf.WriteString(`,"err":`)
		writeValue(buf, errV)
	}
	for _, k := range root.keys {
		buf.WriteByte(',')
		writeString(buf, k)
		buf.WriteByte(':')
		writeValue(buf, root.vals[k])
	}
	buf.WriteString("}\n")
	h.out.write(buf.Bytes())
	return nil
}

// object is a JSON object that keeps its keys in insertion order.
type object struct {
	keys []string
	vals map[string]any
}

func newObject() *object { return &object{vals: map[string]any{}} }

// set writes k; a repeated key keeps its first position and takes the last value.
func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *object) setIfAbsent(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.set(k, v)
	}
}

// child returns the group object under k, creating it (a group replaces a scalar of the same name).
func (o *object) child(k string) *object {
	if c, ok := o.vals[k].(*object); ok {
		return c
	}
	c := newObject()
	o.set(k, c)
	return c
}

// place puts one record attribute (under groups) into root; a top-level "err" becomes the line's err object.
func place(root *object, groups []string, a slog.Attr, errV **object) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	o := root
	for _, g := range groups {
		if secretKey(g) {
			o.set(g, filtered) // a group under a secret name is masked whole
			return
		}
		o = o.child(scrubKey(g))
	}
	if a.Key == "" && a.Value.Kind() == slog.KindGroup { // inline group
		for _, ga := range a.Value.Group() {
			place(root, groups, ga, errV)
		}
		return
	}
	if len(groups) == 0 {
		if reservedKeys[a.Key] {
			return
		}
		if a.Key == "err" {
			if *errV == nil && !nilValue(a.Value) {
				*errV = errField(a.Value)
			}
			return
		}
	}
	setField(o, a.Key, a.Value, len(groups))
}

// setField writes k = v into o: the secret-key rule, then the converted value.
func setField(o *object, k string, v slog.Value, d int) {
	v = v.Resolve()
	key := scrubKey(k)
	if secretKey(k) && !keptUnderSecretKey(k, v) {
		o.set(key, filtered)
		return
	}
	if v.Kind() == slog.KindGroup {
		attrs := v.Group()
		if len(attrs) == 0 {
			return
		}
		if d >= maxDepth {
			o.set(key, "[too deep]")
			return
		}
		c := newObject()
		for _, ga := range attrs {
			ga.Value = ga.Value.Resolve()
			if ga.Equal(slog.Attr{}) {
				continue
			}
			if ga.Key == "" && ga.Value.Kind() == slog.KindGroup {
				for _, ia := range ga.Value.Group() {
					setField(c, ia.Key, ia.Value, d+1)
				}
				continue
			}
			setField(c, ga.Key, ga.Value, d+1)
		}
		if len(c.keys) > 0 {
			o.set(key, c)
		}
		return
	}
	o.set(key, slogValue(v, d))
}

// keptUnderSecretKey: booleans and empty strings say nothing secret; a number under a counter-like key (token_count)
// is a measure.
func keptUnderSecretKey(k string, v slog.Value) bool {
	switch v.Kind() {
	case slog.KindBool:
		return true
	case slog.KindString:
		return v.String() == ""
	case slog.KindInt64, slog.KindUint64, slog.KindFloat64, slog.KindDuration:
		return counterKey(k)
	}
	return false
}

func slogValue(v slog.Value, d int) any {
	switch v.Kind() {
	case slog.KindString:
		return scrubString(v.String())
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return ms(v.Duration())
	case slog.KindTime:
		return v.Time().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return anyValue(v.Any(), d)
}

// anyValue converts an arbitrary value without %v: an error is {type, message}, bytes are never written (only
// counted), structs (exported fields, json names), maps and slices are walked with the secret-key rule and scrubbing
// at every level. A value with its own JSON form (json.Marshaler) is walked through that form.
func anyValue(x any, d int) (out any) {
	defer func() {
		if recover() != nil {
			out = "[unprintable]"
		}
	}()
	return walk(reflect.ValueOf(x), d)
}

var (
	errorIface     = reflect.TypeFor[error]()
	marshalerIface = reflect.TypeFor[json.Marshaler]()
	textIface      = reflect.TypeFor[encoding.TextMarshaler]()
)

func walk(v reflect.Value, d int) any {
	if d > maxDepth {
		return "[too deep]"
	}
	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) {
		if v.IsNil() {
			return nil
		}
		if v.Type().Implements(errorIface) || v.Type().Implements(marshalerIface) || v.Type().Implements(textIface) {
			break
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}
	if v.Type().Implements(errorIface) && v.CanInterface() {
		e := v.Interface().(error)
		o := newObject()
		o.set("type", errorType(e))
		o.set("message", errMessage(e))
		return o
	}
	if v.Type().Implements(marshalerIface) && v.CanInterface() {
		b, err := v.Interface().(json.Marshaler).MarshalJSON()
		if err != nil {
			return "[unprintable]"
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var g any
		if err := dec.Decode(&g); err != nil {
			return "[unprintable]"
		}
		return walk(reflect.ValueOf(g), d)
	}
	if v.Type().Implements(textIface) && v.CanInterface() {
		b, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return "[unprintable]"
		}
		return scrubString(string(b))
	}
	switch v.Kind() {
	case reflect.String:
		if v.Type() == reflect.TypeFor[json.Number]() {
			return json.Number(v.String())
		}
		return scrubString(v.String())
	case reflect.Bool:
		return v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint()
	case reflect.Float32, reflect.Float64:
		return v.Float()
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return "[binary " + strconv.Itoa(v.Len()) + " bytes]"
		}
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		out := make([]any, v.Len())
		for i := range out {
			out[i] = walk(v.Index(i), d+1)
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		type entry struct {
			k string
			v reflect.Value
		}
		entries := make([]entry, 0, v.Len())
		for it := v.MapRange(); it.Next(); {
			entries = append(entries, entry{mapKey(it.Key()), it.Value()})
		}
		slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.k, b.k) })
		o := newObject()
		for _, e := range entries {
			walkField(o, e.k, e.v, d)
		}
		return o
	case reflect.Struct:
		o := newObject()
		walkStruct(o, v, d, 0)
		return o
	}
	return "[unprintable]"
}

// walkField writes one walked field: the secret-key rule on the key, e-mail addresses in the key masked.
func walkField(o *object, k string, v reflect.Value, d int) {
	if secretKey(k) && !keptReflect(k, v) {
		o.set(scrubKey(k), filtered)
		return
	}
	o.set(scrubKey(k), walk(v, d+1))
}

// walkStruct writes a struct's exported fields under their json names, embedded structs flattened.
func walkStruct(o *object, v reflect.Value, d, embed int) {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() && !f.Anonymous {
			continue
		}
		name, skip := f.Name, false
		if tag := f.Tag.Get("json"); tag != "" {
			n, _, _ := strings.Cut(tag, ",")
			if n == "-" {
				skip = true
			} else if n != "" {
				name = n
			}
		}
		if skip {
			continue
		}
		fv := v.Field(i)
		if f.Anonymous && f.Tag.Get("json") == "" && embed < 4 {
			for fv.Kind() == reflect.Pointer && !fv.IsNil() {
				fv = fv.Elem()
			}
			if fv.Kind() == reflect.Struct {
				walkStruct(o, fv, d, embed+1)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		walkField(o, name, fv, d)
	}
}

func mapKey(k reflect.Value) string {
	if k.Kind() == reflect.String {
		return k.String()
	}
	if k.CanInterface() {
		if tm, ok := k.Interface().(encoding.TextMarshaler); ok {
			if b, err := tm.MarshalText(); err == nil {
				return string(b)
			}
		}
	}
	switch k.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(k.Uint(), 10)
	}
	return "[key]"
}

// keptReflect: the log rule for a value under a secret key (booleans, empty strings, nil, and numbers under a
// counter-like key stay).
func keptReflect(k string, v reflect.Value) bool {
	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) {
		if v.IsNil() {
			return true
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Bool:
		return true
	case reflect.String:
		if v.Type() == reflect.TypeFor[json.Number]() {
			return counterKey(k)
		}
		return v.Len() == 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8,
		reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return counterKey(k)
	}
	return false
}

// nilValue: an absent error (obs.Err(nil)) writes no err field. A typed nil error is still written (errField).
func nilValue(v slog.Value) bool {
	return v.Kind() == slog.KindAny && v.Any() == nil
}

// ── errors ────────────────────────────────────────────────────────────────────────────────────────

// PanicError is a recovered panic as an error (Run's result after a panic in its function). Its err object has type
// "panic" and the stack.
type PanicError struct {
	Value any
	Stack string
}

func (p *PanicError) Error() string {
	switch v := p.Value.(type) {
	case error:
		return v.Error()
	case string:
		return v
	}
	return fmt.Sprint(p.Value)
}

// newPanicError captures the stack where the panic is recovered (the panicking frames are still on it).
func newPanicError(v any) *PanicError {
	return &PanicError{Value: v, Stack: capBytes(string(debug.Stack()), maxStackBytes)}
}

func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + truncatedMark
}

// errorType is the Go type of err, skipping pure wrappers (fmt.Errorf with %w, errors.Join, *url.Error): the first
// error they wrap names the class. A recovered panic is "panic".
func errorType(err error) (s string) {
	defer func() {
		if recover() != nil {
			s = "[unprintable]"
		}
	}()
	for range 16 {
		if _, ok := err.(*PanicError); ok {
			return "panic"
		}
		var next error
		switch e := err.(type) {
		case *url.Error:
			next = e.Err
		case interface{ Unwrap() []error }:
			if l := e.Unwrap(); len(l) > 0 {
				next = l[0]
			}
		default:
			if reflect.TypeOf(err).String() == "*fmt.wrapError" {
				next = errors.Unwrap(err)
			}
		}
		if next == nil {
			break
		}
		err = next
	}
	return reflect.TypeOf(err).String()
}

func errMessage(err error) (s string) {
	defer func() {
		if recover() != nil {
			s = "[unprintable]"
		}
	}()
	return scrubString(err.Error())
}

// errField is the line's err object; a value that is not an error is written as {type, message}.
func errField(v slog.Value) *object {
	if v.Kind() == slog.KindAny {
		if e, ok := v.Any().(error); ok && e != nil {
			if rv := reflect.ValueOf(e); rv.Kind() == reflect.Pointer && rv.IsNil() {
				// A typed nil error (a nil *T returned as error): its methods may panic; the line is still written.
				o := newObject()
				o.set("type", rv.Type().String())
				o.set("message", "<nil>")
				o.set("fingerprint", fingerprint(rv.Type().String(), "<nil>", ""))
				return o
			}
			return errObject(e)
		}
	}
	val := slogValue(v, 1)
	var b bytes.Buffer
	if s, ok := val.(string); ok {
		b.WriteString(s)
	} else {
		writeValue(&b, val)
	}
	o := newObject()
	o.set("type", v.Kind().String())
	o.set("message", capRunes(b.String(), maxValueRunes))
	o.set("fingerprint", fingerprint(v.Kind().String(), b.String(), ""))
	return o
}

func errObject(err error) *object {
	o := newObject()
	typ := errorType(err)
	msg := errMessage(err)
	o.set("type", typ)
	o.set("message", msg)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code != "" {
		o.set("code", scrubString(pg.Code))
	}
	stack := ""
	var pe *PanicError
	if errors.As(err, &pe) && pe.Stack != "" {
		stack = scrubText(pe.Stack)
		o.set("stack", stack)
	}
	o.set("fingerprint", fingerprint(typ, msg, appFrame(stack)))
	return o
}

var (
	fpUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	fpHexID  = regexp.MustCompile(`(?i)\b[0-9a-f]{8,}\b`)
	fpDigits = regexp.MustCompile(`[0-9]+`)
	fpSpaces = regexp.MustCompile(`\s+`)
)

// fingerprint groups occurrences of the same error: the first 16 hex characters of SHA-256 over the type, the message
// with ids and numbers replaced by placeholders, and the application frame of a panic.
func fingerprint(typ, msg, frame string) string {
	m := fpUUID.ReplaceAllString(msg, "<uuid>")
	m = fpHexID.ReplaceAllStringFunc(m, func(s string) string {
		if strings.ContainsAny(s, "0123456789") {
			return "<hex>"
		}
		return s // a word such as "deadbeefcafe"-like text without digits stays
	})
	m = fpDigits.ReplaceAllString(m, "<n>")
	m = strings.TrimSpace(fpSpaces.ReplaceAllString(m, " "))
	if len(m) > 256 {
		m = strings.ToValidUTF8(m[:256], "")
	}
	sum := sha256.Sum256([]byte(typ + "\n" + m + "\n" + frame))
	return hex.EncodeToString(sum[:])[:16]
}

// frameSkip are function prefixes that are never the application frame of a panic stack.
var frameSkip = []string{"runtime.", "runtime/debug.", "panic(", "net/http.", "testing.", "github.com/kodbrew/openoutbox/internal/obs."}

// appFrame is the first application function of a Go stack ("dispatch.(*Dispatcher).deliver"), without arguments and
// import path; "" when there is none.
func appFrame(stack string) string {
	for line := range strings.SplitSeq(stack, "\n") {
		if line == "" || line[0] == '\t' || strings.HasPrefix(line, "goroutine ") || strings.HasPrefix(line, "created by ") {
			continue
		}
		i := strings.LastIndexByte(line, '(')
		if i <= 0 {
			continue
		}
		if slices.ContainsFunc(frameSkip, func(p string) bool { return strings.HasPrefix(line, p) }) {
			continue
		}
		fn := line[:i]
		return fn[strings.LastIndexByte(fn, '/')+1:]
	}
	return ""
}

// ── JSON writing ──────────────────────────────────────────────────────────────────────────────────

func writeValue(buf *bytes.Buffer, v any) {
	switch t := v.(type) {
	case nil:
		buf.WriteString("null")
	case string:
		writeString(buf, t)
	case bool:
		buf.WriteString(strconv.FormatBool(t))
	case int64:
		buf.WriteString(strconv.FormatInt(t, 10))
	case uint64:
		buf.WriteString(strconv.FormatUint(t, 10))
	case float64:
		writeFloat(buf, t)
	case json.Number:
		buf.WriteString(t.String())
	case *object:
		buf.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeString(buf, k)
			buf.WriteByte(':')
			writeValue(buf, t.vals[k])
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeValue(buf, e)
		}
		buf.WriteByte(']')
	default:
		writeString(buf, "[unprintable]")
	}
}

func writeFloat(buf *bytes.Buffer, f float64) {
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		writeString(buf, strconv.FormatFloat(f, 'g', -1, 64))
	case f != 0 && (math.Abs(f) < 1e-6 || math.Abs(f) >= 1e21):
		buf.WriteString(strconv.FormatFloat(f, 'e', -1, 64))
	default:
		buf.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
	}
}

const hexDigits = "0123456789abcdef"

// writeString writes s as a JSON string: control characters escaped (a line never breaks), invalid UTF-8 as U+FFFD,
// no HTML escaping.
func writeString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\':
				buf.WriteByte('\\')
				buf.WriteByte(c)
			case c == '\n':
				buf.WriteString(`\n`)
			case c == '\r':
				buf.WriteString(`\r`)
			case c == '\t':
				buf.WriteString(`\t`)
			case c < 0x20 || c == 0x7f:
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[c>>4])
				buf.WriteByte(hexDigits[c&0xf])
			default:
				buf.WriteByte(c)
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			buf.WriteString(`�`)
		case r == ' ' || r == ' ':
			buf.WriteString(`\u202`)
			buf.WriteByte(hexDigits[r&0xf])
		default:
			buf.WriteString(s[i : i+size])
		}
		i += size
	}
	buf.WriteByte('"')
}
