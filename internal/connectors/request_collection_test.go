package connectors

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestSub2APICollectRequestsNarrowsHighVolumeInitialLookback(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("x-api-key") != "admin-key" {
			t.Fatalf("missing Sub2API admin key")
		}
		start, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("start_time"))
		if err != nil {
			t.Fatalf("start_time: %v", err)
		}
		end, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("end_time"))
		if err != nil {
			t.Fatalf("end_time: %v", err)
		}
		pages := 20
		switch duration := end.Sub(start); {
		case duration >= 23*time.Hour:
			pages = 200
		case duration >= 11*time.Hour:
			pages = 100
		case duration >= 5*time.Hour:
			pages = 50
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		status := http.StatusOK
		durationMS := int64(250 + page)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"items": []map[string]any{{
					"kind": "success", "created_at": end.Add(-time.Duration(page) * time.Second),
					"request_id": "request-" + strconv.Itoa(page), "platform": "openai", "model": "gpt-5",
					"duration_ms": durationMS, "status_code": status, "account_id": 3, "group_id": 4, "stream": true,
				}},
				"total": pages * requestCollectionPageSize, "page": page, "page_size": requestCollectionPageSize, "pages": pages,
			},
		})
	}))
	defer server.Close()

	collection, err := (Sub2API{}).CollectRequests(
		context.Background(), testTarget(server), Credential{"api_key": "admin-key"}, to.Add(-24*time.Hour), to, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(collection.Observations) != 20 || requests != 23 {
		t.Fatalf("observations=%d requests=%d, want 20 observations after three narrowing probes", len(collection.Observations), requests)
	}
	for _, observation := range collection.Observations {
		if truncated, _ := observation.Dimensions["initialLookbackTruncated"].(bool); !truncated {
			t.Fatalf("high-volume lookback was not marked on observation: %+v", observation.Dimensions)
		}
	}
}

func TestNewAPIObservationAcceptsObjectAndStringSafeTimingFields(t *testing.T) {
	timestamp := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC).Unix()
	for _, test := range []struct {
		name  string
		other json.RawMessage
	}{
		{name: "object", other: json.RawMessage(`{"status_code":429,"error_code":"rate_limit","frt":125.4}`)},
		{name: "JSON string", other: mustJSONRaw(t, `{"status_code":429,"error_code":"rate_limit","frt":125.4,"api_key":"sk-must-not-survive"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation, err := newAPIObservation(newAPIRequestLog{
				ID: 42, CreatedAt: timestamp, Type: 5, ModelName: "gpt-5", UseTime: 2,
				ChannelID: 7, RequestID: "req-safe", UpstreamRequestID: "upstream-safe", Other: test.other,
			}, 5, 0)
			if err != nil {
				t.Fatal(err)
			}
			if observation.Outcome != domain.RequestOutcomeError || observation.StatusCode != 429 ||
				observation.ErrorClass != domain.ErrorClassRateLimit || observation.LatencyMS == nil || *observation.LatencyMS != 2000 ||
				observation.TTFTMS == nil || *observation.TTFTMS != 125 {
				t.Fatalf("unexpected normalized NewAPI observation: %+v", observation)
			}
			payload, err := json.Marshal(observation)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(payload), "sk-must-not-survive") || strings.Contains(string(payload), "req-safe") {
				t.Fatalf("NewAPI observation leaked an ignored field or request ID: %s", payload)
			}
		})
	}
}

func TestNewAPIObservationRejectsDurationOverflow(t *testing.T) {
	_, err := newAPIObservation(newAPIRequestLog{
		ID: 1, CreatedAt: time.Now().Unix(), Type: 2, UseTime: math.MaxInt64/1000 + 1,
	}, 2, 0)
	if err == nil || !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("duration overflow error = %v", err)
	}
}

func TestSub2APIOpsObservationClassifiesOperationalFailures(t *testing.T) {
	status := 503
	duration := int64(850)
	accountID, groupID := int64(17), int64(8)
	observation, err := sub2APIOpsObservation(sub2APIOpsRequest{
		Kind: "error", CreatedAt: time.Now().UTC(), RequestID: "sub-request", Platform: "openai", Model: "gpt-5",
		DurationMS: &duration, StatusCode: &status, Phase: "upstream", AccountID: &accountID, GroupID: &groupID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if observation.ErrorClass != domain.ErrorClassUpstream || observation.ClassificationConfidence != domain.ConfidenceHigh ||
		observation.Account != "17" || observation.Group != "8" || len(observation.RequestFingerprint) != 64 {
		t.Fatalf("unexpected Sub2API observation: %+v", observation)
	}
}

func TestRequestCollectionRangeUsesCursorOverlap(t *testing.T) {
	to := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	cursorAt := to.Add(-5 * time.Minute)
	cursor := mustJSONRaw(t, requestCollectionCursor{LastOccurredAt: cursorAt})
	from, gotTo, _, err := requestCollectionRange(to.Add(-24*time.Hour), to, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if !from.Equal(cursorAt.Add(-requestCollectionOverlap)) || !gotTo.Equal(to) {
		t.Fatalf("range = %s to %s, want one-minute overlap from cursor", from, gotTo)
	}
}

func TestParseCPASafeRequestLineAcceptsOfficialAISummary(t *testing.T) {
	line := `[2026-07-15 18:42:03] [a1b2c3d4] [warn ] [gin_logger.go:100] 429 |       1.245s |       127.0.0.1 | POST    "/v1/chat/completions"`
	observation, ok := parseCPASafeRequestLine(line)
	if !ok {
		t.Fatal("official CLIProxyAPI AI request summary was rejected")
	}
	if observation.StatusCode != 429 || observation.Outcome != domain.RequestOutcomeError || observation.ErrorClass != domain.ErrorClassRateLimit {
		t.Fatalf("unexpected normalized observation: %+v", observation)
	}
	if observation.LatencyMS == nil || *observation.LatencyMS != 1245 {
		t.Fatalf("latency = %v, want 1245ms", observation.LatencyMS)
	}
	if len(observation.RequestFingerprint) != 64 || strings.Contains(observation.SourceKey, "a1b2c3d4") {
		t.Fatal("request identifier was not irreversibly fingerprinted")
	}
}

func TestParseCPASafeRequestLineSupportsOfficialAIPrefixes(t *testing.T) {
	for _, path := range []string{
		"/v1/responses",
		"/v1beta/models/gemini-2.5-pro:generateContent",
		"/openai/v1/videos",
		"/backend-api/codex/responses",
	} {
		line := `[2026-07-15 18:42:03] [deadbeef] [info ] 200 | 950ms | ::1 | POST    "` + path + `"`
		if _, ok := parseCPASafeRequestLine(line); !ok {
			t.Fatalf("official AI path %q was rejected", path)
		}
	}
}

func TestParseCPASafeRequestLineRejectsNonAISensitiveAndMalformedLines(t *testing.T) {
	lines := []string{
		`[2026-07-15 18:42:03] [--------] [info ] 200 | 1ms | 127.0.0.1 | GET     "/v0/management/config"`,
		`[2026-07-15 18:42:03] [a1b2c3d4] [debug] secret=sk-sensitive`,
		`[2026-07-15 18:42:03] [a1b2c3d4] [info ] 200 | 1ms | 127.0.0.1 | POST    "/v1/responses` + "\n" + `Authorization: Bearer secret"`,
		strings.Repeat("x", 2049),
	}
	for _, line := range lines {
		if _, ok := parseCPASafeRequestLine(line); ok {
			t.Fatalf("unsafe or malformed log line was accepted: %q", line)
		}
	}
}

func mustJSONRaw(t *testing.T, value any) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}
