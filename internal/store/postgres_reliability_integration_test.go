package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresRequestObservationLifecycleAndSLOPolicy(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	instance := domain.Instance{
		ID: "19f970b4-443e-4a17-8807-9d9021ca0510", Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Request reliability integration", BaseURL: "https://request-reliability.example.invalid", Enabled: true,
		VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60, Status: domain.HealthHealthy,
		ConfigRevision: 1, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
	_ = dataStore.DeleteInstance(ctx, instance.ID)
	if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
		t.Fatalf("create instance: %v", err)
	}

	originalPolicy, err := dataStore.GetSLOPolicy(ctx)
	if err != nil {
		t.Fatalf("read original SLO policy: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		originalPolicy.UpdatedAt = time.Now().UTC()
		_, _ = dataStore.UpdateSLOPolicy(cleanupCtx, originalPolicy)
		_ = dataStore.DeleteInstance(cleanupCtx, instance.ID)
	})

	oldKey := strings.Repeat("1", 64)
	recentKey := strings.Repeat("2", 64)
	requestFingerprint := strings.Repeat("a", 64)
	firstCursor := json.RawMessage(`{"lastOccurredAt":"2026-07-15T10:00:00Z","upstreamCursor":"cursor-v1"}`)
	job := claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamRequests)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
		Requests: &domain.RequestCollection{CollectedAt: now, Cursor: firstCursor, Observations: []domain.RequestObservation{
			postgresRequestObservation(oldKey, requestFingerprint, now.AddDate(0, 0, -31), 900),
			postgresRequestObservation(recentKey, requestFingerprint, now.Add(-time.Minute), 700),
		}},
	}); err != nil {
		t.Fatalf("complete request collection: %v", err)
	}

	observations, err := dataStore.ListRequestObservations(ctx, domain.RequestObservationFilter{
		InstanceID: instance.ID, From: now.AddDate(0, 0, -32), To: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("list request observations: %v", err)
	}
	if len(observations) != 1 || observations[0].SourceKey != recentKey || observations[0].LatencyMS == nil || *observations[0].LatencyMS != 700 {
		t.Fatalf("retention or first persistence mismatch: %+v", observations)
	}
	var storedCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM request_observations WHERE instance_id = $1`, instance.ID).Scan(&storedCount); err != nil {
		t.Fatalf("count stored request observations: %v", err)
	}
	if storedCount != 1 {
		t.Fatalf("stored observations = %d, want one recent row after pruning", storedCount)
	}

	job = claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamRequests)
	if !jsonEqual(job.Cursor, firstCursor) {
		t.Fatalf("claimed cursor = %s, want %s", job.Cursor, firstCursor)
	}
	secondCursor := json.RawMessage(`{"lastOccurredAt":"2026-07-15T10:01:00Z","upstreamCursor":"cursor-v2"}`)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: job, Worker: job.LeaseOwner, StartedAt: now, FinishedAt: now.Add(time.Second),
		Requests: &domain.RequestCollection{CollectedAt: now.Add(time.Second), Cursor: secondCursor, CursorReset: true, Observations: []domain.RequestObservation{
			postgresRequestObservation(recentKey, requestFingerprint, now.Add(-30*time.Second), 222),
		}},
	}); err != nil {
		t.Fatalf("complete overlapping request collection: %v", err)
	}
	observations, err = dataStore.ListRequestObservations(ctx, domain.RequestObservationFilter{
		InstanceID: instance.ID, From: now.Add(-time.Hour), To: now.Add(time.Minute),
	})
	if err != nil || len(observations) != 1 || observations[0].LatencyMS == nil || *observations[0].LatencyMS != 222 {
		t.Fatalf("overlap was not idempotently updated: %+v err=%v", observations, err)
	}

	updatedPolicy := originalPolicy
	updatedPolicy.Name = "Integration SLO"
	updatedPolicy.TargetPercent = 99.5
	updatedPolicy.LatencyObjectiveMS = 2500
	updatedPolicy.WindowDays = 7
	updatedPolicy.UpdatedAt = now
	updatedPolicy, err = dataStore.UpdateSLOPolicy(ctx, updatedPolicy)
	if err != nil {
		t.Fatalf("update SLO policy: %v", err)
	}
	readBack, err := dataStore.GetSLOPolicy(ctx)
	if err != nil || readBack.Name != updatedPolicy.Name || readBack.TargetPercent != 99.5 || readBack.WindowDays != 7 || readBack.Provisional {
		t.Fatalf("SLO policy was not persisted: %+v err=%v", readBack, err)
	}
}

func postgresRequestObservation(sourceKey, fingerprint string, occurredAt time.Time, latency int64) domain.RequestObservation {
	return domain.RequestObservation{
		MeasurementLayer: domain.MeasurementEdge, Source: domain.RequestSourceNewAPILogs, SourceKey: sourceKey,
		OccurredAt: occurredAt, Outcome: domain.RequestOutcomeSuccess, StatusCode: 200,
		ErrorClass: domain.ErrorClassNone, ClassificationConfidence: domain.ConfidenceExact,
		LatencyMS: &latency, Model: "gpt-5", Channel: "7", RequestFingerprint: fingerprint,
		Dimensions: map[string]any{
			"stream": true, "requestIdAvailable": true, "upstreamRequestIdAvailable": false,
			"sourceContract": "newapi_log_v1",
		},
	}
}

func jsonEqual(left, right json.RawMessage) bool {
	var leftValue, rightValue any
	return json.Unmarshal(left, &leftValue) == nil && json.Unmarshal(right, &rightValue) == nil &&
		strings.TrimSpace(string(left)) != "" && strings.TrimSpace(string(right)) != "" &&
		mustJSONValueString(leftValue) == mustJSONValueString(rightValue)
}

func mustJSONValueString(value any) string {
	payload, _ := json.Marshal(value)
	return string(payload)
}
