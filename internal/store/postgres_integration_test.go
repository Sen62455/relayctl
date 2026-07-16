package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresLifecycle(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	defer pool.Close()

	dataStore := NewPostgres(pool)
	if err := dataStore.Ping(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}

	now := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	instance := domain.Instance{
		ID:                  "7d3f8504-af5c-4cda-b70c-115fcb932979",
		Kind:                domain.PlatformNewAPI,
		MeasurementLayer:    domain.MeasurementEdge,
		Name:                "Postgres integration test",
		BaseURL:             "https://relayctl-test.example.invalid",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 30,
		Status:              domain.HealthDown,
		LatencyMS:           731,
		Version:             "old-version",
		LastError:           "old probe error",
		Capabilities:        []string{"health"},
		ConfigRevision:      1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	credential := testCredential(1)

	_ = dataStore.DeleteInstance(ctx, instance.ID)
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instance.ID)
	}()

	created, err := dataStore.CreateInstance(ctx, instance, &credential)
	if err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if !created.CredentialConfigured || created.ConfigRevision != 1 {
		t.Fatalf("unexpected created instance: %+v", created)
	}
	if len(created.Capabilities) != 1 || created.Capabilities[0] != "health" {
		t.Fatalf("unexpected capabilities: %v", created.Capabilities)
	}

	instance.Name = "Postgres integration updated"
	instance.BaseURL = "https://relayctl-test-updated.example.invalid"
	instance.UpdatedAt = now.Add(time.Second)
	updated, err := dataStore.UpdateInstanceConfig(ctx, instance)
	if err != nil {
		t.Fatalf("update instance: %v", err)
	}
	if updated.ConfigRevision != 2 || updated.Name != instance.Name {
		t.Fatalf("unexpected updated instance: %+v", updated)
	}
	if updated.Status != domain.HealthUnknown || updated.LastError != "" {
		t.Fatalf("endpoint change did not reset health state: %+v", updated)
	}
	if updated.LatencyMS != 731 || updated.Version != "old-version" {
		t.Fatalf("endpoint change overwrote retained health fields: %+v", updated)
	}
	if _, err := dataStore.UpdateInstanceConfig(ctx, instance); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected stale config conflict, got %v", err)
	}

	rotated, err := dataStore.SetCredential(ctx, instance.ID, testCredential(2), now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("set credential: %v", err)
	}
	if rotated.ConfigRevision != 3 || rotated.Status != domain.HealthUnknown {
		t.Fatalf("unexpected rotated instance: %+v", rotated)
	}
	storedCredential, err := dataStore.GetCredential(ctx, instance.ID)
	if err != nil {
		t.Fatalf("get credential: %v", err)
	}
	if storedCredential.KeyVersion != 2 {
		t.Fatalf("unexpected key version: %d", storedCredential.KeyVersion)
	}

	probe := domain.ProbeResult{
		Status:       domain.HealthHealthy,
		LatencyMS:    42,
		Version:      "test-version",
		Capabilities: []string{"health", "usage", "health"},
		CheckedAt:    now.Add(3 * time.Second),
	}
	applied, err := dataStore.SaveProbeResult(ctx, domain.ProbeRecord{
		InstanceID:             instance.ID,
		ExpectedConfigRevision: 2,
		Stream:                 "health",
		StartedAt:              now.Add(2500 * time.Millisecond),
		Probe:                  probe,
	})
	if err != nil || applied {
		t.Fatalf("stale probe applied=%v err=%v", applied, err)
	}
	applied, err = dataStore.SaveProbeResult(ctx, domain.ProbeRecord{
		InstanceID:             instance.ID,
		ExpectedConfigRevision: 3,
		Stream:                 "health",
		StartedAt:              now.Add(2500 * time.Millisecond),
		Probe:                  probe,
	})
	if err != nil || !applied {
		t.Fatalf("current probe applied=%v err=%v", applied, err)
	}
	downProbe := domain.ProbeResult{
		Status:    domain.HealthDown,
		Message:   "endpoint did not respond",
		CheckedAt: now.Add(3500 * time.Millisecond),
	}
	applied, err = dataStore.SaveProbeResult(ctx, domain.ProbeRecord{
		InstanceID:             instance.ID,
		ExpectedConfigRevision: 3,
		Stream:                 "health",
		StartedAt:              now.Add(3 * time.Second),
		Probe:                  downProbe,
	})
	if err != nil || !applied {
		t.Fatalf("down probe applied=%v err=%v", applied, err)
	}
	var reachable pgtype.Bool
	if err := pool.QueryRow(ctx, `
		SELECT reachable
		FROM health_observations
		WHERE instance_id = $1
		ORDER BY observed_at DESC
		LIMIT 1`, instance.ID).Scan(&reachable); err != nil {
		t.Fatalf("read down observation: %v", err)
	}
	if reachable.Valid {
		t.Fatalf("down observation should have unknown reachability, got %v", reachable.Bool)
	}

	claimed, err := dataStore.ClaimHealthChecks(ctx, "postgres-integration-worker", 1, 90*time.Second)
	if err != nil {
		t.Fatalf("claim health check: %v", err)
	}
	if len(claimed) != 1 || claimed[0].InstanceID != instance.ID {
		t.Fatalf("unexpected jobs: %+v", claimed)
	}
	if claimed[0].LeaseOwner == "" || claimed[0].LeaseOwner == "postgres-integration-worker" {
		t.Fatalf("claim did not return a unique lease owner: %+v", claimed[0])
	}
	completionProbe := probe
	completionProbe.CheckedAt = now.Add(4 * time.Second)
	if err := dataStore.CompleteHealthCheck(ctx, domain.HealthCheckCompletion{
		Job:        claimed[0],
		Worker:     claimed[0].LeaseOwner,
		StartedAt:  now.Add(3500 * time.Millisecond),
		FinishedAt: now.Add(4 * time.Second),
		Probe:      completionProbe,
	}); err != nil {
		t.Fatalf("complete health check: %v", err)
	}

	final, err := dataStore.GetInstance(ctx, instance.ID)
	if err != nil {
		t.Fatalf("get final instance: %v", err)
	}
	if final.Status != domain.HealthHealthy || final.LatencyMS != 42 || len(final.Capabilities) != 2 {
		t.Fatalf("unexpected final instance: %+v", final)
	}
	if err := dataStore.CompleteHealthCheck(ctx, domain.HealthCheckCompletion{
		Job:    claimed[0],
		Worker: "wrong-worker",
	}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected lease lost, got %v", err)
	}

	if _, err := dataStore.SetCredential(ctx, instance.ID, testCredential(3), time.Now().UTC()); err != nil {
		t.Fatalf("reschedule for cancellation test: %v", err)
	}
	cancelJobs, err := dataStore.ClaimHealthChecks(ctx, "cancel-worker", 1, 90*time.Second)
	if err != nil || len(cancelJobs) != 1 {
		t.Fatalf("claim cancellation job: jobs=%+v err=%v", cancelJobs, err)
	}
	if err := dataStore.CompleteHealthCheck(ctx, domain.HealthCheckCompletion{
		Job:        cancelJobs[0],
		Worker:     cancelJobs[0].LeaseOwner,
		FinishedAt: time.Now().UTC(),
		Canceled:   true,
	}); err != nil {
		t.Fatalf("cancel health check: %v", err)
	}

	releasedJobs, err := dataStore.ClaimHealthChecks(ctx, "release-worker", 1, 90*time.Second)
	if err != nil || len(releasedJobs) != 1 {
		t.Fatalf("claim release job: jobs=%+v err=%v", releasedJobs, err)
	}
	if err := dataStore.ReleaseHealthChecks(ctx, releasedJobs); err != nil {
		t.Fatalf("release health check: %v", err)
	}
	var leaseCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM collector_states
		WHERE instance_id = $1
		  AND lease_owner IS NOT NULL`, instance.ID).Scan(&leaseCount); err != nil {
		t.Fatalf("check released lease: %v", err)
	}
	if leaseCount != 0 {
		t.Fatalf("expected released collector lease, got %d", leaseCount)
	}
}

func testCredential(keyVersion int) domain.EncryptedCredential {
	return domain.EncryptedCredential{
		Ciphertext: make([]byte, 16),
		DataNonce:  make([]byte, 12),
		WrappedKey: make([]byte, 48),
		WrapNonce:  make([]byte, 12),
		KeyVersion: keyVersion,
	}
}
