package observability

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	defaultServiceName = "relayctl"
	defaultEnvironment = "production"

	AuthRejectionMissingCredentials      = "missing_credentials"
	AuthRejectionInvalidCredentials      = "invalid_credentials"
	AuthRejectionExpiredSession          = "expired_session"
	AuthRejectionInsufficientPermissions = "insufficient_permissions"
	AuthRejectionOriginForbidden         = "origin_forbidden"
	AuthRejectionCSRF                    = "csrf_rejected"
	AuthRejectionAccountDisabled         = "account_disabled"
	AuthRejectionRateLimited             = "rate_limited"
	AuthRejectionOther                   = "other"
)

// Config controls metric identity and optional OTLP/HTTP trace export. A blank
// OTLPTraceEndpoint completely disables tracing and does not create an SDK.
type Config struct {
	ServiceName       string
	Environment       string
	OTLPTraceEndpoint string
	OTLPTraceHeaders  map[string]string
	OTLPTraceInsecure bool
	TraceSampleRatio  float64
}

// BuildInfo contains values normally injected with -ldflags at release time.
type BuildInfo struct {
	Version   string
	Revision  string
	BuildTime string
}

// Observer owns the process-local Prometheus registry and optional tracer SDK.
type Observer struct {
	registry       *prometheus.Registry
	httpRequests   *prometheus.CounterVec
	httpDuration   *prometheus.HistogramVec
	authRejections *prometheus.CounterVec
	ready          prometheus.Gauge
	tracer         trace.Tracer
	tracerProvider *sdktrace.TracerProvider
	propagator     propagation.TextMapPropagator
	shutdownOnce   sync.Once
	shutdownErr    error
}

// New constructs an isolated registry so tests and multiple in-process servers
// do not collide with Prometheus' global registry.
func New(ctx context.Context, config Config, build BuildInfo) (*Observer, error) {
	config.ServiceName = valueOr(config.ServiceName, defaultServiceName)
	config.Environment = valueOr(config.Environment, defaultEnvironment)
	if config.TraceSampleRatio < 0 || config.TraceSampleRatio > 1 {
		return nil, fmt.Errorf("trace sample ratio must be between 0 and 1")
	}

	registry := prometheus.NewRegistry()
	observer := &Observer{
		registry: registry,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "relayctl",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests handled by method, route template, and response code.",
		}, []string{"method", "route", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "relayctl",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request duration in seconds by method and route template.",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}, []string{"method", "route"}),
		authRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "relayctl",
			Name:      "auth_rejections_total",
			Help:      "Total authentication or authorization rejections by bounded reason.",
		}, []string{"reason"}),
		ready: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "relayctl",
			Name:      "ready",
			Help:      "Whether the most recent readiness check succeeded (1 ready, 0 not ready).",
		}),
	}

	buildMetric := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "relayctl",
		Name:      "build_info",
		Help:      "RelayCtl build and runtime information.",
	}, []string{"version", "revision", "build_time", "go_version", "service", "environment"})
	buildMetric.WithLabelValues(
		valueOr(build.Version, "dev"),
		valueOr(build.Revision, "unknown"),
		valueOr(build.BuildTime, "unknown"),
		runtime.Version(),
		config.ServiceName,
		config.Environment,
	).Set(1)
	observer.ready.Set(0)
	registry.MustRegister(
		observer.httpRequests,
		observer.httpDuration,
		observer.authRejections,
		observer.ready,
		buildMetric,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	if strings.TrimSpace(config.OTLPTraceEndpoint) == "" {
		return observer, nil
	}
	if err := validateOTLPEndpoint(config.OTLPTraceEndpoint); err != nil {
		return nil, err
	}
	exporterOptions := []otlptracehttp.Option{
		otlptracehttp.WithEndpointURL(strings.TrimSpace(config.OTLPTraceEndpoint)),
	}
	if config.OTLPTraceInsecure {
		exporterOptions = append(exporterOptions, otlptracehttp.WithInsecure())
	}
	if len(config.OTLPTraceHeaders) > 0 {
		exporterOptions = append(exporterOptions, otlptracehttp.WithHeaders(config.OTLPTraceHeaders))
	}
	exporter, err := otlptracehttp.New(ctx, exporterOptions...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP/HTTP trace exporter: %w", err)
	}
	tracerResource := resource.NewSchemaless(
		attribute.String("service.name", config.ServiceName),
		attribute.String("service.version", valueOr(build.Version, "dev")),
		attribute.String("deployment.environment.name", config.Environment),
	)
	var sampler sdktrace.Sampler = sdktrace.NeverSample()
	if config.TraceSampleRatio > 0 {
		sampler = sdktrace.ParentBased(sdktrace.TraceIDRatioBased(config.TraceSampleRatio))
	}
	observer.tracerProvider = sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(tracerResource),
		sdktrace.WithSampler(sampler),
	)
	observer.tracer = observer.tracerProvider.Tracer("github.com/Sen62455/relayctl/internal/observability")
	observer.propagator = propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
	return observer, nil
}

// Handler exposes this Observer's registry in Prometheus/OpenMetrics format.
func (o *Observer) Handler() http.Handler {
	return promhttp.HandlerFor(o.registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
		ErrorHandling:     promhttp.ContinueOnError,
	})
}

// Gatherer is useful for integrating the registry with an existing metrics
// endpoint or for programmatic verification.
func (o *Observer) Gatherer() prometheus.Gatherer {
	return o.registry
}

// Middleware records bounded-cardinality request metrics. When tracing is
// enabled, it also extracts W3C trace context and emits server spans.
func (o *Observer) Middleware(next http.Handler) http.Handler {
	if o.tracerProvider == nil {
		return o.metricsMiddleware(next)
	}
	return o.tracedMetricsMiddleware(next)
}

func (o *Observer) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		capture := &responseCapture{ResponseWriter: w}
		defer func() {
			panicValue := recover()
			status := capture.Status()
			if panicValue != nil && !capture.wroteHeader {
				status = http.StatusInternalServerError
			}
			o.observeRequest(r, status, time.Since(started))
			if panicValue != nil {
				panic(panicValue)
			}
		}()
		next.ServeHTTP(capture, r)
	})
}

func (o *Observer) tracedMetricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		parent := o.propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := o.tracer.Start(parent, requestSpanName(r.Method, ""), trace.WithSpanKind(trace.SpanKindServer))
		r = r.WithContext(ctx)
		capture := &responseCapture{ResponseWriter: w}
		defer func() {
			panicValue := recover()
			status := capture.Status()
			if panicValue != nil && !capture.wroteHeader {
				status = http.StatusInternalServerError
			}
			duration := time.Since(started)
			route := requestRoute(r)
			o.observeRequestWithRoute(r.Method, route, status, duration)
			span.SetName(requestSpanName(r.Method, route))
			span.SetAttributes(
				attribute.String("http.request.method", normalizeMethod(r.Method)),
				attribute.String("http.route", route),
				attribute.String("url.path", r.URL.Path),
				attribute.String("server.address", requestHost(r)),
				attribute.Int("http.response.status_code", status),
			)
			if status >= http.StatusInternalServerError || panicValue != nil {
				span.SetStatus(codes.Error, http.StatusText(status))
			}
			span.End()
			if panicValue != nil {
				panic(panicValue)
			}
		}()
		next.ServeHTTP(capture, r)
	})
}

func (o *Observer) observeRequest(r *http.Request, status int, duration time.Duration) {
	o.observeRequestWithRoute(r.Method, requestRoute(r), status, duration)
}

func (o *Observer) observeRequestWithRoute(method, route string, status int, duration time.Duration) {
	method = normalizeMethod(method)
	o.httpRequests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	o.httpDuration.WithLabelValues(method, route).Observe(duration.Seconds())
}

// RecordAuthRejection increments a bounded reason label. Arbitrary values are
// deliberately collapsed to "other" to avoid leaking identities or creating
// unbounded Prometheus series.
func (o *Observer) RecordAuthRejection(reason string) {
	o.authRejections.WithLabelValues(normalizeAuthRejection(reason)).Inc()
}

// SetReady updates the readiness gauge directly.
func (o *Observer) SetReady(ready bool) {
	if ready {
		o.ready.Set(1)
		return
	}
	o.ready.Set(0)
}

// WrapReadiness keeps the gauge aligned with the latest readiness result.
func (o *Observer) WrapReadiness(check func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if check == nil {
			o.SetReady(false)
			return fmt.Errorf("readiness check is not configured")
		}
		err := check(ctx)
		o.SetReady(err == nil)
		return err
	}
}

// TracingEnabled reports whether an OTLP exporter and tracer SDK were created.
func (o *Observer) TracingEnabled() bool {
	return o.tracerProvider != nil
}

// Shutdown flushes pending spans and is safe to call repeatedly. It is a no-op
// when tracing is disabled.
func (o *Observer) Shutdown(ctx context.Context) error {
	if o.tracerProvider == nil {
		return nil
	}
	o.shutdownOnce.Do(func() {
		o.shutdownErr = o.tracerProvider.Shutdown(ctx)
	})
	return o.shutdownErr
}

func validateOTLPEndpoint(endpoint string) error {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid OTLP trace endpoint %q", endpoint)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("OTLP trace endpoint scheme must be http or https")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("OTLP trace endpoint must not contain credentials, query, or fragment")
	}
	return nil
}

func requestRoute(r *http.Request) string {
	pattern := strings.TrimSpace(r.Pattern)
	if pattern == "" {
		return "unmatched"
	}
	if slash := strings.Index(pattern, "/"); slash >= 0 {
		return pattern[slash:]
	}
	return "unmatched"
}

func requestSpanName(method, route string) string {
	method = normalizeMethod(method)
	if route == "" || route == "unmatched" {
		return method + " HTTP request"
	}
	return method + " " + route
}

func requestHost(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		return parsed
	}
	return strings.Trim(host, "[]")
}

func normalizeMethod(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet:
		return http.MethodGet
	case http.MethodHead:
		return http.MethodHead
	case http.MethodPost:
		return http.MethodPost
	case http.MethodPut:
		return http.MethodPut
	case http.MethodPatch:
		return http.MethodPatch
	case http.MethodDelete:
		return http.MethodDelete
	case http.MethodConnect:
		return http.MethodConnect
	case http.MethodOptions:
		return http.MethodOptions
	case http.MethodTrace:
		return http.MethodTrace
	default:
		return "OTHER"
	}
}

func normalizeAuthRejection(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case AuthRejectionMissingCredentials:
		return AuthRejectionMissingCredentials
	case AuthRejectionInvalidCredentials:
		return AuthRejectionInvalidCredentials
	case AuthRejectionExpiredSession:
		return AuthRejectionExpiredSession
	case AuthRejectionInsufficientPermissions:
		return AuthRejectionInsufficientPermissions
	case AuthRejectionOriginForbidden:
		return AuthRejectionOriginForbidden
	case AuthRejectionCSRF:
		return AuthRejectionCSRF
	case AuthRejectionAccountDisabled:
		return AuthRejectionAccountDisabled
	case AuthRejectionRateLimited:
		return AuthRejectionRateLimited
	default:
		return AuthRejectionOther
	}
}

func valueOr(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

type responseCapture struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *responseCapture) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseCapture) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *responseCapture) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *responseCapture) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *responseCapture) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *responseCapture) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *responseCapture) Push(target string, options *http.PushOptions) error {
	pusher, ok := w.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, options)
}

func (w *responseCapture) ReadFrom(reader io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(reader)
	}
	return io.Copy(struct{ io.Writer }{w.ResponseWriter}, reader)
}
