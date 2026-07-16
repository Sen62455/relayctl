package observability

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	collectortracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"
)

func TestObserverRecordsBoundedHTTPMetricsAndBuildInfo(t *testing.T) {
	observer, err := New(context.Background(), Config{
		ServiceName: "relayctl-api",
		Environment: "test",
	}, BuildInfo{
		Version:   "1.2.3",
		Revision:  "abc123",
		BuildTime: "2026-07-16T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/items/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	handler := observer.Middleware(mux)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/items/private-id", nil))

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusCreated)
	}
	labels := map[string]string{"method": http.MethodGet, "route": "/api/v1/items/{id}", "code": "201"}
	if value := metricValue(t, observer.Gatherer(), "relayctl_http_requests_total", labels); value != 1 {
		t.Fatalf("request counter = %v, want 1", value)
	}
	histogram := metricHistogramCount(t, observer.Gatherer(), "relayctl_http_request_duration_seconds", map[string]string{
		"method": http.MethodGet,
		"route":  "/api/v1/items/{id}",
	})
	if histogram != 1 {
		t.Fatalf("duration histogram count = %d, want 1", histogram)
	}
	buildLabels := map[string]string{
		"version":     "1.2.3",
		"revision":    "abc123",
		"build_time":  "2026-07-16T00:00:00Z",
		"service":     "relayctl-api",
		"environment": "test",
	}
	if value := metricValue(t, observer.Gatherer(), "relayctl_build_info", buildLabels); value != 1 {
		t.Fatalf("build info = %v, want 1", value)
	}
}

func TestObserverCollapsesUnknownMethodsRoutesAndAuthReasons(t *testing.T) {
	observer, err := New(context.Background(), Config{}, BuildInfo{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	handler := observer.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("NONSTANDARD-PRIVATE-ID", "/private/tenant-id", nil))
	observer.RecordAuthRejection("customer@example.test")
	observer.RecordAuthRejection(AuthRejectionInvalidCredentials)

	if value := metricValue(t, observer.Gatherer(), "relayctl_http_requests_total", map[string]string{
		"method": "OTHER", "route": "unmatched", "code": "418",
	}); value != 1 {
		t.Fatalf("bounded request counter = %v, want 1", value)
	}
	if value := metricValue(t, observer.Gatherer(), "relayctl_auth_rejections_total", map[string]string{
		"reason": AuthRejectionOther,
	}); value != 1 {
		t.Fatalf("other rejection counter = %v, want 1", value)
	}
	if value := metricValue(t, observer.Gatherer(), "relayctl_auth_rejections_total", map[string]string{
		"reason": AuthRejectionInvalidCredentials,
	}); value != 1 {
		t.Fatalf("invalid credential rejection counter = %v, want 1", value)
	}
}

func TestObserverWrapReadinessTracksLatestResult(t *testing.T) {
	observer, err := New(context.Background(), Config{}, BuildInfo{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	var fail atomic.Bool
	fail.Store(true)
	check := observer.WrapReadiness(func(context.Context) error {
		if fail.Load() {
			return errors.New("database unavailable")
		}
		return nil
	})
	if err := check(context.Background()); err == nil {
		t.Fatal("first readiness check unexpectedly succeeded")
	}
	if value := metricValue(t, observer.Gatherer(), "relayctl_ready", nil); value != 0 {
		t.Fatalf("ready gauge after failure = %v, want 0", value)
	}
	fail.Store(false)
	if err := check(context.Background()); err != nil {
		t.Fatalf("second readiness check error = %v", err)
	}
	if value := metricValue(t, observer.Gatherer(), "relayctl_ready", nil); value != 1 {
		t.Fatalf("ready gauge after success = %v, want 1", value)
	}
}

func TestObserverRecordsPanicAsServerErrorBeforeRepanic(t *testing.T) {
	observer, err := New(context.Background(), Config{}, BuildInfo{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /panic/{id}", func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})
	handler := observer.Middleware(mux)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("middleware did not repanic")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic/secret", nil))
	}()
	if value := metricValue(t, observer.Gatherer(), "relayctl_http_requests_total", map[string]string{
		"method": http.MethodGet, "route": "/panic/{id}", "code": "500",
	}); value != 1 {
		t.Fatalf("panic request counter = %v, want 1", value)
	}
}

func TestObserverMetricsHandlerAndNoopTraceShutdown(t *testing.T) {
	observer, err := New(context.Background(), Config{}, BuildInfo{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if observer.TracingEnabled() {
		t.Fatal("tracing enabled without an endpoint")
	}
	for range 2 {
		if err := observer.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown() error = %v", err)
		}
	}
	response := httptest.NewRecorder()
	observer.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want 200", response.Code)
	}
	if body := response.Body.String(); !strings.Contains(body, "relayctl_build_info") || !strings.Contains(body, "relayctl_ready") {
		t.Fatalf("metrics body missing RelayCtl metrics: %s", body)
	}
}

func TestObserverExportsOTLPHTTPTraceOnShutdown(t *testing.T) {
	requests := make(chan *http.Request, 1)
	bodies := make(chan []byte, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- r.Clone(context.Background())
		bodies <- body
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	observer, err := New(context.Background(), Config{
		OTLPTraceEndpoint: collector.URL + "/v1/traces",
		OTLPTraceHeaders:  map[string]string{"X-RelayCtl-Test": "trace-export"},
		TraceSampleRatio:  1,
	}, BuildInfo{Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if !observer.TracingEnabled() {
		t.Fatal("tracing not enabled with an endpoint")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /traced/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/traced/one", nil)
	request.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	observer.Middleware(mux).ServeHTTP(httptest.NewRecorder(), request)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := observer.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	select {
	case request := <-requests:
		if request.URL.Path != "/v1/traces" {
			t.Fatalf("trace export path = %q, want /v1/traces", request.URL.Path)
		}
		if value := request.Header.Get("X-RelayCtl-Test"); value != "trace-export" {
			t.Fatalf("trace export header = %q", value)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trace export")
	}
	select {
	case body := <-bodies:
		if len(body) == 0 {
			t.Fatal("trace export body is empty")
		}
		var batch collectortracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &batch); err != nil {
			t.Fatalf("decode OTLP trace export: %v", err)
		}
		if len(batch.ResourceSpans) != 1 || len(batch.ResourceSpans[0].ScopeSpans) != 1 || len(batch.ResourceSpans[0].ScopeSpans[0].Spans) != 1 {
			t.Fatalf("exported span shape = %+v, want one span", batch.ResourceSpans)
		}
		span := batch.ResourceSpans[0].ScopeSpans[0].Spans[0]
		if span.Name != "GET /traced/{id}" {
			t.Fatalf("span name = %q, want route template", span.Name)
		}
		if got := hex.EncodeToString(span.TraceId); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Fatalf("trace ID = %q, want propagated trace ID", got)
		}
		if got := hex.EncodeToString(span.ParentSpanId); got != "00f067aa0ba902b7" {
			t.Fatalf("parent span ID = %q, want propagated parent", got)
		}
		if value := spanStringAttribute(span.Attributes, "http.route"); value != "/traced/{id}" {
			t.Fatalf("http.route = %q, want route template", value)
		}
		if value := spanIntAttribute(span.Attributes, "http.response.status_code"); value != http.StatusNoContent {
			t.Fatalf("http.response.status_code = %d, want %d", value, http.StatusNoContent)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trace export body")
	}
	if err := observer.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown() error = %v", err)
	}
}

func TestObserverZeroTraceSampleRatioExportsNoSpans(t *testing.T) {
	var requests atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	observer, err := New(context.Background(), Config{
		OTLPTraceEndpoint: collector.URL + "/v1/traces",
		TraceSampleRatio:  0,
	}, BuildInfo{Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if !observer.TracingEnabled() {
		t.Fatal("tracing pipeline not enabled with an endpoint")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /unsampled", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/unsampled", nil)
	// A zero ratio is an explicit off switch, even when an upstream parent was sampled.
	request.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	observer.Middleware(mux).ServeHTTP(httptest.NewRecorder(), request)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := observer.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("OTLP export requests = %d, want 0", got)
	}
}

func TestObserverRejectsInvalidTraceConfiguration(t *testing.T) {
	for _, test := range []Config{
		{OTLPTraceEndpoint: "localhost:4318"},
		{OTLPTraceEndpoint: "ftp://collector.example.test"},
		{OTLPTraceEndpoint: "https://user:pass@collector.example.test"},
		{OTLPTraceEndpoint: "https://collector.example.test?token=secret"},
		{OTLPTraceEndpoint: "https://collector.example.test", TraceSampleRatio: 1.1},
	} {
		if _, err := New(context.Background(), test, BuildInfo{}); err == nil {
			t.Fatalf("New(%+v) unexpectedly succeeded", test)
		}
	}
}

func metricValue(t *testing.T, gatherer prometheus.Gatherer, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := gatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			if !metricHasLabels(metric.Label, labels) {
				continue
			}
			switch family.GetType().String() {
			case "COUNTER":
				return metric.GetCounter().GetValue()
			case "GAUGE":
				return metric.GetGauge().GetValue()
			default:
				t.Fatalf("metric %s has unsupported type %s", name, family.GetType())
			}
		}
	}
	t.Fatalf("metric %s with labels %v not found", name, labels)
	return 0
}

func metricHistogramCount(t *testing.T, gatherer prometheus.Gatherer, name string, labels map[string]string) uint64 {
	t.Helper()
	families, err := gatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			if metricHasLabels(metric.Label, labels) {
				return metric.GetHistogram().GetSampleCount()
			}
		}
	}
	t.Fatalf("histogram %s with labels %v not found", name, labels)
	return 0
}

func metricHasLabels(pairs []*dto.LabelPair, labels map[string]string) bool {
	if len(labels) == 0 {
		return len(pairs) == 0
	}
	for key, value := range labels {
		found := false
		for _, pair := range pairs {
			if pair.GetName() == key && pair.GetValue() == value {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func spanStringAttribute(attributes []*commonpb.KeyValue, key string) string {
	for _, attribute := range attributes {
		if attribute.GetKey() == key {
			return attribute.GetValue().GetStringValue()
		}
	}
	return ""
}

func spanIntAttribute(attributes []*commonpb.KeyValue, key string) int64 {
	for _, attribute := range attributes {
		if attribute.GetKey() == key {
			return attribute.GetValue().GetIntValue()
		}
	}
	return 0
}
