package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

var (
	_ ResourceCollector = CPAMP{}
	_ UsageCollector    = CPAMP{}
)

func TestCPAMPCollectResourcesBuildsSafeSingleton(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("unexpected CPAMP request method %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer cpamp-admin" {
			t.Fatal("missing CPAMP admin bearer token")
		}
		switch r.URL.Path {
		case "/status":
			if r.Header.Get("If-None-Match") != "" {
				t.Fatalf("status used unsafe conditional caching %q", r.Header.Get("If-None-Match"))
			}
			w.Header().Set("ETag", `"status-v2"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"service":     "cpa-manager-plus",
				"dbPath":      "C:/private/cpamp.sqlite",
				"events":      42,
				"deadLetters": 3,
				"collector": map[string]any{
					"collector":      "running",
					"upstream":       "https://private-upstream.example/v0",
					"mode":           "auto",
					"transport":      "http",
					"queue":          "private-queue-name",
					"lastConsumedAt": int64(1_784_044_800_000),
					"lastInsertedAt": int64(1_784_044_801_000),
					"totalInserted":  40,
					"totalSkipped":   2,
					"deadLetters":    3,
					"lastError":      "private raw collector error",
				},
			})
		case "/v0/management/dashboard/summary":
			if r.Header.Get("If-None-Match") != "" {
				t.Fatalf("summary reused status ETag %q", r.Header.Get("If-None-Match"))
			}
			query := r.URL.Query()
			if query.Get("top_models") != "5" || query.Get("recent_failures") != "1" {
				t.Fatalf("unexpected dashboard limits: %s", r.URL.RawQuery)
			}
			todayStartMS, err := strconv.ParseInt(query.Get("today_start_ms"), 10, 64)
			if err != nil {
				t.Fatalf("invalid today_start_ms: %v", err)
			}
			nowMS, err := strconv.ParseInt(query.Get("now_ms"), 10, 64)
			if err != nil || nowMS < todayStartMS {
				t.Fatalf("invalid dashboard window: %s", r.URL.RawQuery)
			}
			start := time.UnixMilli(todayStartMS).UTC()
			if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 || start.Nanosecond() != 0 {
				t.Fatalf("dashboard day was not UTC aligned: %s", start)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"generated_at_ms": nowMS,
				"today": map[string]any{
					"total_calls": 12, "success_calls": 10, "failure_calls": 2,
					"total_tokens": 500, "total_cost": 2.5,
				},
				"rolling_30m": map[string]any{
					"total_calls": 3, "success_calls": 2, "failure_calls": 1,
					"total_tokens": 100, "total_cost": 0.4,
				},
				"top_models_today": []map[string]any{
					{"model": "private-model-a", "calls": 8, "trace": "private-top-model-trace"},
					{"model": "private-model-b", "calls": 4},
				},
				"traffic_timeline": []map[string]any{
					{"bucket_ms": todayStartMS, "calls": 8, "path": "/private/path"},
					{"bucket_ms": todayStartMS + int64(time.Hour/time.Millisecond), "calls": 4},
				},
				"today_request_health_timeline": map[string]any{
					"points": []map[string]any{{"calls": 4}, {"calls": 4}, {"calls": 4}},
				},
				"channel_health": []map[string]any{
					{"auth_index": "private-auth-1", "account": "private-account-1", "calls": 7, "failures": 1, "tokens": 300, "cost": 1.2},
					{"auth_index": "private-auth-2", "source": "private-source-2", "calls": 5, "failures": 1, "tokens": 200, "cost": 1.3},
				},
				"recent_failures": []map[string]any{{
					"model": "private-failed-model", "endpoint": "/private/failure/path",
					"header_trace_id": "private-trace-id", "fail_summary": "private failure body",
				}},
			})
		default:
			t.Fatalf("unexpected CPAMP request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	collection, err := (CPAMP{}).CollectResources(
		context.Background(),
		testTarget(server),
		Credential{"admin_key": "cpamp-admin"},
		`"status-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if collection.Kind != cpampCollectorResourceKind || collection.ETag != "" || len(collection.Resources) != 1 {
		t.Fatalf("unexpected CPAMP resource collection: %+v", collection)
	}
	resource := collection.Resources[0]
	if resource.Kind != "collector" || resource.ExternalID != "collector" || resource.DisplayName != "CPAMP Collector" {
		t.Fatalf("unexpected singleton collector identity: %+v", resource)
	}
	if resource.Status != "failed" {
		t.Fatalf("collector with a last error has status %q, want failed", resource.Status)
	}
	if resource.Attributes["collectorState"] != "running" || resource.Attributes["upstreamConfigured"] != true || resource.Attributes["errorPresent"] != true {
		t.Fatalf("unexpected safe status attributes: %#v", resource.Attributes)
	}
	if resource.Attributes["events"] != int64(42) || resource.Attributes["deadLetters"] != int64(3) || resource.Attributes["totalInserted"] != int64(40) {
		t.Fatalf("unexpected collector counters: %#v", resource.Attributes)
	}
	if resource.Attributes["todayCalls"] != int64(12) || resource.Attributes["todaySuccess"] != int64(10) || resource.Attributes["todayFailure"] != int64(2) || resource.Attributes["todayTokens"] != int64(500) || resource.Attributes["todayCostMicrounits"] != int64(2_500_000) {
		t.Fatalf("unexpected dashboard today summary: %#v", resource.Attributes)
	}
	if resource.Attributes["rolling30mCalls"] != int64(3) || resource.Attributes["rolling30mSuccess"] != int64(2) || resource.Attributes["rolling30mFailure"] != int64(1) || resource.Attributes["rolling30mTokens"] != int64(100) || resource.Attributes["rolling30mCostMicrounits"] != int64(400_000) {
		t.Fatalf("unexpected dashboard rolling summary: %#v", resource.Attributes)
	}
	if resource.Attributes["topModelCount"] != int64(2) || resource.Attributes["trafficTimelinePointCount"] != int64(2) || resource.Attributes["requestHealthTimelinePointCount"] != int64(3) || resource.Attributes["channelHealthCount"] != int64(2) {
		t.Fatalf("unexpected safe dashboard counts: %#v", resource.Attributes)
	}
	if resource.Attributes["channelHealthCalls"] != int64(12) || resource.Attributes["channelHealthSuccess"] != int64(10) || resource.Attributes["channelHealthFailure"] != int64(2) || resource.Attributes["channelHealthTokens"] != int64(500) || resource.Attributes["channelHealthCostMicrounits"] != int64(2_500_000) {
		t.Fatalf("unexpected channel health aggregates: %#v", resource.Attributes)
	}
	serialized, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"C:/private/cpamp.sqlite",
		"private-upstream.example",
		"private raw collector error",
		"private-queue-name",
		"dbPath",
		"upstream\"",
		"lastError",
		"private-model-a",
		"private-top-model-trace",
		"/private/path",
		"private-auth-1",
		"private-account-1",
		"private-source-2",
		"private-failed-model",
		"/private/failure/path",
		"private-trace-id",
		"private failure body",
	} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("CPAMP resource collection leaked %q: %s", forbidden, serialized)
		}
	}
}

func TestCPAMPCollectResourcesSupportsLegacyDashboardSummary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			_, _ = w.Write([]byte(`{"events":0,"deadLetters":0,"collector":{"collector":"running"}}`))
		case "/v0/management/dashboard/summary":
			_, _ = w.Write([]byte(`{
				"today":{"total_calls":4,"success_calls":3,"failure_calls":1,"total_tokens":90,"total_cost":0.25},
				"rolling_30m":{"total_calls":2,"total_tokens":30},
				"top_models_today":[],
				"recent_failures":[{"endpoint":"/must-not-persist","header_trace_id":"must-not-persist"}]
			}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	collection, err := (CPAMP{}).CollectResources(context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, "")
	if err != nil {
		t.Fatal(err)
	}
	attributes := collection.Resources[0].Attributes
	if attributes["todayCalls"] != int64(4) || attributes["rolling30mCalls"] != int64(2) || attributes["topModelCount"] != int64(0) {
		t.Fatalf("unexpected legacy dashboard attributes: %#v", attributes)
	}
	for _, unavailable := range []string{"rolling30mSuccess", "rolling30mFailure", "rolling30mCostMicrounits", "trafficTimelinePointCount", "requestHealthTimelinePointCount", "channelHealthCount"} {
		if _, exists := attributes[unavailable]; exists {
			t.Fatalf("legacy dashboard fabricated %s: %#v", unavailable, attributes)
		}
	}
	serialized, _ := json.Marshal(collection)
	if strings.Contains(string(serialized), "must-not-persist") {
		t.Fatalf("legacy dashboard leaked failure detail: %s", serialized)
	}
}

func TestCPAMPCollectResourcesDowngradesUnsupportedDashboardSummary(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/status" {
					w.Header().Set("ETag", `"status-only"`)
					_, _ = w.Write([]byte(`{"events":1,"collector":{"collector":"running"}}`))
					return
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"private unsupported route detail"}`))
			}))
			defer server.Close()

			collection, err := (CPAMP{}).CollectResources(context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, "")
			if err != nil {
				t.Fatal(err)
			}
			if collection.ETag != "" || len(collection.Resources) != 1 {
				t.Fatalf("unsupported summary changed status collection: %+v", collection)
			}
			for key := range collection.Resources[0].Attributes {
				if strings.HasPrefix(key, "today") || strings.HasPrefix(key, "rolling30m") || strings.HasPrefix(key, "channelHealth") || key == "topModelCount" {
					t.Fatalf("unsupported summary advertised data through %s", key)
				}
			}
		})
	}
}

func TestCPAMPCollectResourcesRejectsUnexpectedNotModified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			t.Fatalf("status used unsafe conditional caching %q", r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()

	_, err := (CPAMP{}).CollectResources(
		context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, `"status-v1"`,
	)
	if err == nil || !strings.Contains(err.Error(), "unexpectedly returned not modified") {
		t.Fatalf("unexpected CPAMP 304 error: %v", err)
	}
}

func TestCPAMPCollectUsageMapsFullAnalyticsTimeline(t *testing.T) {
	from := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v0/management/monitoring/analytics" {
			t.Fatalf("unexpected CPAMP analytics request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer cpamp-admin" {
			t.Fatal("missing CPAMP analytics bearer token")
		}
		if r.Header.Get("If-None-Match") != `"usage-v1"` {
			t.Fatalf("unexpected analytics ETag %q", r.Header.Get("If-None-Match"))
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request["from_ms"] != float64(from.UnixMilli()) || request["to_ms"] != float64(to.UnixMilli()) || request["time_zone"] != "UTC" {
			t.Fatalf("unexpected analytics range request: %#v", request)
		}
		filters, ok := request["filters"].(map[string]any)
		if !ok || filters["include_failed"] != true || len(filters) != 1 {
			t.Fatalf("unexpected analytics filters: %#v", request["filters"])
		}
		include, ok := request["include"].(map[string]any)
		if !ok || include["timeline"] != true || include["granularity"] != "day" || len(include) != 2 {
			t.Fatalf("analytics requested sensitive or unnecessary sections: %#v", request["include"])
		}
		requestJSON, _ := json.Marshal(request)
		for _, forbidden := range []string{"events", "recent_failures", "account", "credential", "drilldown"} {
			if strings.Contains(string(requestJSON), forbidden) {
				t.Fatalf("analytics request included %q: %s", forbidden, requestJSON)
			}
		}
		w.Header().Set("ETag", `"usage-v2"`)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"generated_at_ms": to.UnixMilli(),
			"granularity":     "day",
			"timeline": []map[string]any{{
				"bucket_ms":             from.UnixMilli(),
				"calls":                 10,
				"success":               8,
				"failure":               2,
				"input_tokens":          100,
				"output_tokens":         50,
				"cached_tokens":         20,
				"cache_read_tokens":     15,
				"cache_creation_tokens": 5,
				"reasoning_tokens":      7,
				"total_tokens":          150,
				"cost":                  1.234567,
			}},
		})
	}))
	defer server.Close()

	usage, err := (CPAMP{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"admin_key": "cpamp-admin"},
		from,
		to,
		`"usage-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ETag != `"usage-v2"` || len(usage.Buckets) != 1 {
		t.Fatalf("unexpected CPAMP usage collection: %+v", usage)
	}
	bucket := usage.Buckets[0]
	if bucket.MeasurementLayer != domain.MeasurementUpstream || bucket.SourceStream != domain.CollectionStreamUsage || bucket.SourceKey != "2026-07-13" {
		t.Fatalf("unexpected CPAMP bucket identity: %+v", bucket)
	}
	if bucket.Requests != 10 || bucket.Attempts != 10 || bucket.Successes != 8 || bucket.Errors != 2 {
		t.Fatalf("unexpected CPAMP request counters: %+v", bucket)
	}
	if bucket.InputTokens != 100 || bucket.OutputTokens != 50 || bucket.CachedTokens != 20 || bucket.TotalTokens != 150 {
		t.Fatalf("unexpected CPAMP token counters: %+v", bucket)
	}
	if bucket.CostMicrounits != 1_234_567 || bucket.Currency != "USD" || bucket.QualityFlags["estimatedCost"] != true {
		t.Fatalf("unexpected CPAMP estimated cost: %+v", bucket)
	}
	wantMetrics := []string{"requests", "attempts", "successes", "errors", "input_tokens", "output_tokens", "cached_tokens", "total_tokens", "cost_microunits"}
	if !reflect.DeepEqual(bucket.AvailableMetrics, wantMetrics) {
		t.Fatalf("available metrics = %v, want %v", bucket.AvailableMetrics, wantMetrics)
	}
	if bucket.SourceNativeUnits["cacheReadTokens"] != int64(15) || bucket.SourceNativeUnits["cacheCreationTokens"] != int64(5) || bucket.SourceNativeUnits["reasoningTokens"] != int64(7) {
		t.Fatalf("missing CPAMP native token detail: %#v", bucket.SourceNativeUnits)
	}
	if len(usage.SnapshotRanges) != 1 || usage.SnapshotRanges[0].SourceStream != domain.CollectionStreamUsage || !usage.SnapshotRanges[0].From.Equal(from) || !usage.SnapshotRanges[0].To.Equal(to) {
		t.Fatalf("unexpected CPAMP snapshot range: %+v", usage.SnapshotRanges)
	}
}

func TestCPAMPCollectUsageSupportsLegacyMinimalTimeline(t *testing.T) {
	from := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"timeline": []map[string]any{{
			"bucket_ms": from.UnixMilli(),
			"calls":     4,
			"tokens":    90,
			"success":   3,
			"failure":   1,
		}}})
	}))
	defer server.Close()

	usage, err := (CPAMP{}).CollectUsage(
		context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, from, to, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Buckets) != 1 {
		t.Fatalf("usage buckets = %d, want 1", len(usage.Buckets))
	}
	bucket := usage.Buckets[0]
	wantMetrics := []string{"requests", "attempts", "successes", "errors", "total_tokens"}
	if !reflect.DeepEqual(bucket.AvailableMetrics, wantMetrics) {
		t.Fatalf("legacy available metrics = %v, want %v", bucket.AvailableMetrics, wantMetrics)
	}
	if bucket.TotalTokens != 90 || bucket.CostMicrounits != 0 || bucket.Currency != "" {
		t.Fatalf("legacy timeline fabricated unavailable metrics: %+v", bucket)
	}
	if bucket.QualityFlags["legacyTokensField"] != true || bucket.QualityFlags["tokenBreakdownUnavailable"] != true || bucket.QualityFlags["costUnavailable"] != true {
		t.Fatalf("legacy quality flags = %#v", bucket.QualityFlags)
	}
}

func TestCPAMPCollectUsageReportsUnsupportedAnalytics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"route not found"}`))
	}))
	defer server.Close()
	from := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)

	_, err := (CPAMP{}).CollectUsage(
		context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, from, from.Add(24*time.Hour), "",
	)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unsupported") {
		t.Fatalf("expected explicit unsupported analytics error, got %v", err)
	}
}

func TestCPAMPCollectUsageRejectsInvalidTimeline(t *testing.T) {
	from := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	tests := []struct {
		name string
		body string
	}{
		{name: "negative counter", body: `{"timeline":[{"bucket_ms":1783814400000,"calls":-1}]}`},
		{name: "non finite cost", body: `{"timeline":[{"bucket_ms":1783814400000,"calls":1,"cost":1e999}]}`},
		{name: "outside range", body: `{"timeline":[{"bucket_ms":1783728000000,"calls":1}]}`},
		{name: "duplicate day", body: `{"timeline":[{"bucket_ms":1783814400000,"calls":1},{"bucket_ms":1783814400000,"calls":1}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			_, err := (CPAMP{}).CollectUsage(
				context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, from, to, "",
			)
			if err == nil {
				t.Fatalf("expected invalid CPAMP timeline to be rejected: %s", test.body)
			}
		})
	}
}

func TestCPAMPCollectUsageHonorsNotModified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != `"usage-v1"` {
			t.Fatalf("unexpected analytics ETag %q", r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	from := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)

	usage, err := (CPAMP{}).CollectUsage(
		context.Background(), testTarget(server), Credential{"admin_key": "cpamp-admin"}, from, from.Add(24*time.Hour), `"usage-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !usage.NotModified || usage.ETag != `"usage-v1"` || len(usage.Buckets) != 0 {
		t.Fatalf("unexpected CPAMP 304 usage result: %+v", usage)
	}
}
