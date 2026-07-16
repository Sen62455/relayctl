package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
)

func TestReliabilityAPIReportsSanitizedMetricsAndUpdatesSLO(t *testing.T) {
	handler, service, dataStore := testHandlerWithService(t)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "NewAPI reliability", BaseURL: "https://newapi-reliability.example.test",
		Credential: connectors.Credential{"access_token": "must-not-leak", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "reliability-http", 4, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	latency := int64(420)
	for _, job := range jobs {
		if job.InstanceID != instance.ID || job.Stream != domain.CollectionStreamRequests {
			continue
		}
		err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
			Requests: &domain.RequestCollection{CollectedAt: now, Cursor: json.RawMessage(`{"lastOccurredAt":"2026-07-15T00:00:00Z"}`), Observations: []domain.RequestObservation{{
				Source: domain.RequestSourceNewAPILogs, SourceKey: strings.Repeat("1", 64), OccurredAt: now.Add(-time.Minute),
				Outcome: domain.RequestOutcomeError, StatusCode: 429, ErrorClass: domain.ErrorClassRateLimit,
				ClassificationConfidence: domain.ConfidenceExact, LatencyMS: &latency,
				MeasurementLayer: domain.MeasurementEdge, RequestFingerprint: strings.Repeat("a", 64), Dimensions: map[string]any{
					"stream": false, "requestIdAvailable": true, "upstreamRequestIdAvailable": false,
					"sourceContract": "newapi_log_v1",
				},
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/reliability?from="+now.Add(-time.Hour).Format(time.RFC3339)+"&to="+now.Format(time.RFC3339), nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"primaryLayer":"edge"`)) ||
		!bytes.Contains(response.Body.Bytes(), []byte(`"p95LatencyMs":420`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"rate_limit"`)) {
		t.Fatalf("unexpected reliability response %d: %s", response.Code, response.Body.String())
	}
	for _, forbidden := range []string{"must-not-leak", strings.Repeat("a", 64), "sourceKey", "requestFingerprint"} {
		if bytes.Contains(response.Body.Bytes(), []byte(forbidden)) {
			t.Fatalf("reliability API leaked %q: %s", forbidden, response.Body.String())
		}
	}

	request = localJSONRequest(http.MethodPatch, "/api/v1/reliability/slo", []byte(`{"targetPercent":99.9,"latencyObjectiveMs":2500,"windowDays":14}`))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"targetPercent":99.9`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"provisional":false`)) {
		t.Fatalf("unexpected SLO update response %d: %s", response.Code, response.Body.String())
	}

	request = localJSONRequest(http.MethodPatch, "/api/v1/reliability/slo", []byte(`{"windowDays":31}`))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected unsupported retention window to fail, got %d: %s", response.Code, response.Body.String())
	}
}

func TestReliabilityAPIValidatesRangeAndRequestStreamFilter(t *testing.T) {
	handler, _, _ := testHandlerWithService(t)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/reliability?from=2026-07-15&to=2026-06-01", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid range status = %d, want 400", response.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/streams?stream=requests", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("requests stream filter status = %d: %s", response.Code, response.Body.String())
	}
}
