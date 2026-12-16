package obs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// staleServer answers OTLP requests with 200 but closes every connection when its second request arrives, without
// answering: the keep-alive race where the collector (or the Swarm VIP) drops an idle connection just as the client
// reuses it.
func staleServer(t *testing.T) (endpoint string, served *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	served = &atomic.Int32{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for n := 1; ; n++ {
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, req.Body)
					req.Body.Close()
					if n == 2 {
						return // the server side of the connection went away
					}
					served.Add(1)
					_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/x-protobuf\r\nContent-Length: 0\r\n\r\n")
				}
			}(c)
		}
	}()
	return "http://" + ln.Addr().String() + "/v1/traces", served
}

func testSpans() []sdktrace.ReadOnlySpan {
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	return tracetest.SpanStubs{{
		Name:        "op",
		SpanContext: trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid}),
		StartTime:   time.Now(), EndTime: time.Now(),
		Resource: resource.Empty(),
	}}.Snapshots()
}

func exportTwice(t *testing.T, client *http.Client) (logs string, served int32) {
	t.Helper()
	endpoint, srv := staleServer(t)
	exp, err := otlptracehttp.New(context.Background(), otlptracehttp.WithEndpointURL(endpoint), otlptracehttp.WithHTTPClient(client))
	if err != nil {
		t.Fatal(err)
	}
	var buf syncBuffer
	se := &spanExporter{next: exp, report: &exportReporter{log: newLogger(&buf, slog.LevelDebug, "")}}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := se.ExportSpans(ctx, testSpans()); err != nil {
			t.Fatal(err)
		}
		cancel()
	}
	return buf.String(), srv.Load()
}

func TestExportSurvivesClosedKeepAliveConnection(t *testing.T) {
	logs, served := exportTwice(t, mustClient(t, "TRACES", noEnv))
	if served != 2 || strings.Contains(logs, "telemetry.export_failed") {
		t.Fatalf("served %d exports, logs: %s", served, logs)
	}

	// Control: the same race without the retry loses the second export (the exporter's own retry covers only
	// HTTP 429/502/503/504 and temporary network errors, and net/http does not replay a POST).
	plain := &http.Client{Transport: &http.Transport{IdleConnTimeout: exportIdleTimeout}, Timeout: exportTimeout}
	logs, served = exportTwice(t, plain)
	if served != 1 || !strings.Contains(logs, "telemetry.export_failed") {
		t.Fatalf("control: served %d, logs: %s", served, logs)
	}
}

func noEnv(string) (string, bool) { return "", false }

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func mustClient(t *testing.T, signal string, lookup func(string) (string, bool)) *http.Client {
	t.Helper()
	c, err := exportHTTPClient(signal, lookup)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestExportHTTPClient(t *testing.T) {
	c := mustClient(t, "TRACES", noEnv)
	tr := c.Transport.(*staleConnRetry).base.(*http.Transport)
	if tr.IdleConnTimeout != 30*time.Second || tr.Proxy == nil || c.Timeout != exportTimeout {
		t.Fatalf("client: idle %v proxy %v timeout %v", tr.IdleConnTimeout, tr.Proxy != nil, c.Timeout)
	}

	// OTEL_EXPORTER_OTLP_TIMEOUT (ms), the signal-specific variable wins.
	if c := mustClient(t, "TRACES", envMap(map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "2500"})); c.Timeout != 2500*time.Millisecond {
		t.Errorf("generic timeout %v", c.Timeout)
	}
	env := envMap(map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_METRICS_TIMEOUT": "700"})
	if c := mustClient(t, "METRICS", env); c.Timeout != 700*time.Millisecond {
		t.Errorf("metrics timeout %v", c.Timeout)
	}
	if c := mustClient(t, "TRACES", env); c.Timeout != 2500*time.Millisecond {
		t.Errorf("traces timeout %v", c.Timeout)
	}
	// A bad value keeps the default and is reported.
	c, err := exportHTTPClient("TRACES", envMap(map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "soon"}))
	if err == nil || c == nil || c.Timeout != exportTimeout {
		t.Errorf("bad timeout: %v %v", c, err)
	}
	c, err = exportHTTPClient("TRACES", envMap(map[string]string{"OTEL_EXPORTER_OTLP_CERTIFICATE": filepath.Join(t.TempDir(), "missing.pem")}))
	if err == nil || c == nil {
		t.Errorf("missing CA file: %v %v", c, err)
	}
}

// writePEM writes PEM blocks to a file in the test's temp directory.
func writePEM(t *testing.T, name string, blocks ...*pem.Block) string {
	t.Helper()
	var b bytes.Buffer
	for _, bl := range blocks {
		if err := pem.Encode(&b, bl); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestExportHTTPClientTLS: OTEL_EXPORTER_OTLP_CERTIFICATE trusts the collector's CA, and
// OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE / _CLIENT_KEY present a client certificate (mTLS).
func TestExportHTTPClientTLS(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "otel-client"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	clientCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	var gotClient atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotClient.Store(r.TLS != nil && len(r.TLS.PeerCertificates) == 1 && r.TLS.PeerCertificates[0].Subject.CommonName == "otel-client")
	}))
	pool := x509.NewCertPool()
	pool.AddCert(clientCert)
	srv.TLS = &tls.Config{ClientCAs: pool, ClientAuth: tls.VerifyClientCertIfGiven}
	srv.StartTLS()
	defer srv.Close()

	ca := writePEM(t, "ca.pem", &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	cert := writePEM(t, "client.pem", &pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyFile := writePEM(t, "client.key", &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	// Without the CA the collector's certificate is not trusted.
	if resp, err := mustClient(t, "TRACES", noEnv).Get(srv.URL); err == nil {
		resp.Body.Close()
		t.Fatal("untrusted collector certificate accepted")
	}
	c := mustClient(t, "TRACES", envMap(map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE": ca,
		"OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE": cert,
		"OTEL_EXPORTER_OTLP_CLIENT_KEY":         keyFile,
	}))
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !gotClient.Load() {
		t.Fatal("client certificate not presented")
	}
}

// otlpCollector counts OTLP requests per path.
func otlpCollector(t *testing.T) (*httptest.Server, func() map[string]int) {
	var mu sync.Mutex
	got := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		got[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]int{}
		for k, v := range got {
			out[k] = v
		}
		return out
	}
}

func TestInitEnvironment(t *testing.T) {
	srv, received := otlpCollector(t)
	for _, tc := range []struct {
		name            string
		env             map[string]string
		traces, metrics bool
	}{
		{"no endpoint", nil, false, false},
		{"endpoint", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL}, true, true},
		{"metrics none", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_METRICS_EXPORTER": "none"}, true, false},
		{"traces none", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_TRACES_EXPORTER": "none"}, false, true},
		{"sdk disabled", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_SDK_DISABLED": "true"}, false, false},
		{"traces endpoint only", map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": srv.URL + "/v1/traces"}, true, false},
		{"metrics endpoint only", map[string]string{"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": srv.URL + "/v1/metrics"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
				"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER", "OTEL_SDK_DISABLED"} {
				t.Setenv(k, tc.env[k])
			}
			before := received()
			tel := initForTest(t)
			traces, metrics := tel.Exporting()
			if traces != tc.traces || metrics != tc.metrics {
				t.Fatalf("exporting traces %v metrics %v, want %v %v", traces, metrics, tc.traces, tc.metrics)
			}
			_, span := cur().tracer.Start(context.Background(), "x")
			span.End()
			NewMetrics(tel.MeterProvider(), "").Message(context.Background(), "shop", 2, "queued")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := tel.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			after := received()
			if got := after["/v1/traces"] > before["/v1/traces"]; got != tc.traces {
				t.Errorf("traces received %v", got)
			}
			if got := after["/v1/metrics"] > before["/v1/metrics"]; got != tc.metrics {
				t.Errorf("metrics received %v", got)
			}
		})
	}
}

// initForTest runs Init with its output in a buffer and restores the package and slog defaults afterwards.
func initForTest(t *testing.T) *Telemetry {
	t.Helper()
	prev, prevSlog := current.Load(), slog.Default()
	t.Cleanup(func() { current.Store(prev); slog.SetDefault(prevSlog) })
	tel, err := initWith(context.Background(), "abc1234", os.LookupEnv, &syncBuffer{})
	if err != nil {
		t.Fatal(err)
	}
	return tel
}

func TestResource(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	res, err := newResource(context.Background(), "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"service.name": "openoutbox", "service.namespace": "openoutbox", "service.version": "abc1234"}
	got := attrMap(*res.Set())
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}

	t.Setenv("OTEL_SERVICE_NAME", "openoutbox-edge")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=production,service.instance.id=openoutbox-app-1")
	res, _ = newResource(context.Background(), "")
	got = attrMap(*res.Set())
	if got["service.name"] != "openoutbox-edge" || got["deployment.environment.name"] != "production" ||
		got["service.instance.id"] != "openoutbox-app-1" || got["service.namespace"] != "openoutbox" {
		t.Errorf("environment not applied: %v", got)
	}
	if _, ok := got["service.version"]; ok {
		t.Error("service.version without a version")
	}
}
