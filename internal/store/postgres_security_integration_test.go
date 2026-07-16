package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/database"
	"github.com/Sen62455/relayctl/internal/domain"
)

func TestPostgresSecurityOwnerAndRetentionIntegration(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := database.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	postgres := NewPostgres(db.Pool())
	now := time.Now().UTC().Truncate(time.Microsecond)
	owners := []domain.User{
		{ID: "40000000-0000-4000-8000-000000000001", Username: "phase8-owner-1", DisplayName: "Phase 8 Owner 1", PasswordHash: strings.Repeat("a", 64), RoleID: domain.RoleOwner, Enabled: true, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "40000000-0000-4000-8000-000000000002", Username: "phase8-owner-2", DisplayName: "Phase 8 Owner 2", PasswordHash: strings.Repeat("b", 64), RoleID: domain.RoleOwner, Enabled: true, Revision: 1, CreatedBy: "40000000-0000-4000-8000-000000000001", CreatedAt: now, UpdatedAt: now},
	}
	if _, err := postgres.CreateInitialOwner(ctx, owners[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.CreateUser(ctx, owners[1]); err != nil {
		t.Fatal(err)
	}
	rollbackUser := domain.User{ID: "40000000-0000-4000-8000-000000000003", Username: "phase8-rollback", DisplayName: "Rollback", PasswordHash: strings.Repeat("c", 64), RoleID: domain.RoleViewer, Enabled: true, Revision: 1, CreatedBy: owners[0].ID, CreatedAt: now, UpdatedAt: now}
	invalidAudit := domain.SecurityAuditEvent{ActorType: "user", ActorID: owners[0].ID, ActorName: owners[0].Username, Action: "users.create", TargetType: "user", TargetID: rollbackUser.ID, Outcome: "succeeded", Details: map[string]any{"invalid": func() {}}}
	if _, err := postgres.CreateUserWithAudit(ctx, rollbackUser, invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back user creation")
	}
	if _, err := postgres.GetUser(ctx, rollbackUser.ID); err == nil {
		t.Fatal("user creation committed without its audit event")
	}
	session := domain.AuthSession{ID: "40000000-0000-4000-8000-000000000004", UserID: owners[1].ID, TokenHash: bytes.Repeat([]byte{0x42}, 32), CreatedAt: now, LastSeenAt: now, IdleExpiresAt: now.Add(time.Hour), ExpiresAt: now.Add(2 * time.Hour)}
	if err := postgres.CreateAuthSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	firstSessionTouch := now.Add(6 * time.Minute)
	if err := postgres.TouchAuthSession(ctx, session.ID, firstSessionTouch, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	touchedSession, _, err := postgres.GetAuthSessionByTokenHash(ctx, session.TokenHash, firstSessionTouch)
	if err != nil || !touchedSession.LastSeenAt.Equal(firstSessionTouch) || !touchedSession.IdleExpiresAt.Equal(session.ExpiresAt) {
		t.Fatalf("first auth session touch: session=%+v err=%v", touchedSession, err)
	}
	if err := postgres.TouchAuthSession(ctx, session.ID, now.Add(9*time.Minute), now.Add(90*time.Minute)); err != nil {
		t.Fatal(err)
	}
	touchedSession, _, err = postgres.GetAuthSessionByTokenHash(ctx, session.TokenHash, now.Add(9*time.Minute))
	if err != nil || !touchedSession.LastSeenAt.Equal(firstSessionTouch) || !touchedSession.IdleExpiresAt.Equal(session.ExpiresAt) {
		t.Fatalf("auth session touch inside throttle window changed timestamps: session=%+v err=%v", touchedSession, err)
	}
	lastSessionTouch := now.Add(12 * time.Minute)
	lastIdleExpiry := now.Add(100 * time.Minute)
	if err := postgres.TouchAuthSession(ctx, session.ID, lastSessionTouch, lastIdleExpiry); err != nil {
		t.Fatal(err)
	}
	touchedSession, _, err = postgres.GetAuthSessionByTokenHash(ctx, session.TokenHash, lastSessionTouch)
	if err != nil || !touchedSession.LastSeenAt.Equal(lastSessionTouch) || !touchedSession.IdleExpiresAt.Equal(lastIdleExpiry) {
		t.Fatalf("auth session touch after throttle window: session=%+v err=%v", touchedSession, err)
	}
	invalidAudit.Action = "users.reset_password"
	invalidAudit.TargetID = owners[1].ID
	if _, err := postgres.UpdateUserPasswordWithAudit(ctx, owners[1].ID, strings.Repeat("d", 64), false, owners[1].Revision, "", now.Add(time.Second), invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back password and session changes")
	}
	unchanged, err := postgres.GetUser(ctx, owners[1].ID)
	if err != nil || unchanged.PasswordHash != owners[1].PasswordHash || unchanged.Revision != owners[1].Revision {
		t.Fatalf("password mutation escaped rolled-back transaction: user=%+v err=%v", unchanged, err)
	}
	if _, _, err := postgres.GetAuthSessionByTokenHash(ctx, session.TokenHash, now.Add(time.Minute)); err != nil {
		t.Fatalf("session revocation escaped rolled-back transaction: %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, owner := range owners {
		workers.Add(1)
		go func(owner domain.User) {
			defer workers.Done()
			<-start
			owner.Enabled = false
			owner.UpdatedAt = now.Add(time.Second)
			_, err := postgres.UpdateUser(ctx, owner)
			results <- err
		}(owner)
	}
	close(start)
	workers.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		}
	}
	users, err := postgres.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	enabledOwners := 0
	for _, user := range users {
		if user.Enabled && user.RoleID == domain.RoleOwner {
			enabledOwners++
		}
	}
	if succeeded != 1 || enabledOwners != 1 {
		t.Fatalf("succeeded=%d enabledOwners=%d", succeeded, enabledOwners)
	}
	client := domain.APIClient{
		ID: "40000000-0000-4000-8000-000000000005", Name: "Phase 8 connector",
		TokenPrefix: "rctl_phase8ab", TokenHash: bytes.Repeat([]byte{0x24}, 32),
		Permissions: []string{domain.PermissionIntegrationsPush}, Enabled: true, Revision: 1,
		CreatedBy: owners[0].ID, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := postgres.CreateAPIClient(ctx, client); err != nil {
		t.Fatal(err)
	}
	firstTouch := now.Add(time.Minute)
	if err := postgres.TouchAPIClient(ctx, client.ID, firstTouch); err != nil {
		t.Fatal(err)
	}
	touched, err := postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now)
	if err != nil || touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(firstTouch) {
		t.Fatalf("first API client touch: client=%+v err=%v", touched, err)
	}
	if err := postgres.TouchAPIClient(ctx, client.ID, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	touched, err = postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now)
	if err != nil || touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(firstTouch) {
		t.Fatalf("API client touch inside throttle window changed timestamp: client=%+v err=%v", touched, err)
	}
	lastTouch := now.Add(7 * time.Minute)
	if err := postgres.TouchAPIClient(ctx, client.ID, lastTouch); err != nil {
		t.Fatal(err)
	}
	touched, err = postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now)
	if err != nil || touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(lastTouch) {
		t.Fatalf("API client touch after throttle window: client=%+v err=%v", touched, err)
	}
	ordinary := client
	ordinary.Name = "Phase 8 renamed connector"
	ordinary.TokenPrefix = "rctl_injected"
	ordinary.TokenHash = bytes.Repeat([]byte{0x23}, 32)
	ordinary.UpdatedAt = now.Add(8 * time.Minute)
	ordinary, err = postgres.UpdateAPIClient(ctx, ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if ordinary.TokenPrefix != client.TokenPrefix || !bytes.Equal(ordinary.TokenHash, client.TokenHash) || ordinary.LastUsedAt == nil {
		t.Fatalf("ordinary PostgreSQL update changed token state: %+v", ordinary)
	}
	if _, err := postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now); err != nil {
		t.Fatalf("ordinary PostgreSQL update invalidated token: %v", err)
	}

	rotation := ordinary
	rotation.TokenPrefix = "rctl_rotated1"
	rotation.TokenHash = bytes.Repeat([]byte{0x25}, 32)
	rotation.UpdatedAt = now.Add(9 * time.Minute)
	invalidAudit.ActorType = "user"
	invalidAudit.ActorID = owners[0].ID
	invalidAudit.ActorName = owners[0].Username
	invalidAudit.Action = "api_clients.rotate"
	invalidAudit.TargetType = "api_client"
	invalidAudit.TargetID = client.ID
	invalidAudit.Outcome = "succeeded"
	invalidAudit.OccurredAt = rotation.UpdatedAt
	if _, err := postgres.RotateAPIClientWithAudit(ctx, rotation, invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back PostgreSQL API client rotation")
	}
	unchangedClient, err := postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now)
	if err != nil || unchangedClient.Revision != ordinary.Revision || unchangedClient.LastUsedAt == nil {
		t.Fatalf("PostgreSQL rotation escaped invalid-audit rollback: client=%+v err=%v", unchangedClient, err)
	}
	if _, err := postgres.GetAPIClientByTokenHash(ctx, rotation.TokenHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid audit installed PostgreSQL token: %v", err)
	}
	validRotationAudit := invalidAudit
	validRotationAudit.Details = map[string]any{"tokenPrefix": rotation.TokenPrefix}
	rotatedClient, err := postgres.RotateAPIClientWithAudit(ctx, rotation, validRotationAudit)
	if err != nil {
		t.Fatal(err)
	}
	if rotatedClient.Revision != ordinary.Revision+1 || rotatedClient.LastUsedAt != nil || rotatedClient.TokenPrefix != rotation.TokenPrefix || !bytes.Equal(rotatedClient.TokenHash, rotation.TokenHash) {
		t.Fatalf("unexpected PostgreSQL rotation result: %+v", rotatedClient)
	}
	if _, err := postgres.GetAPIClientByTokenHash(ctx, client.TokenHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old PostgreSQL token survived rotation: %v", err)
	}
	if current, err := postgres.GetAPIClientByTokenHash(ctx, rotation.TokenHash, now); err != nil || current.ID != client.ID {
		t.Fatalf("new PostgreSQL token is unavailable: current=%+v err=%v", current, err)
	}
	staleRotation := rotation
	staleRotation.TokenHash = bytes.Repeat([]byte{0x26}, 32)
	if _, err := postgres.RotateAPIClientWithAudit(ctx, staleRotation, validRotationAudit); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale PostgreSQL rotation error=%v, want ErrConflict", err)
	}
	rotationAudits, err := postgres.ListSecurityAudits(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	rotationAuditCount := 0
	for _, audit := range rotationAudits {
		if audit.Action == "api_clients.rotate" && audit.TargetID == client.ID {
			rotationAuditCount++
		}
	}
	if rotationAuditCount != 1 {
		t.Fatalf("PostgreSQL rotation audit count=%d, want 1", rotationAuditCount)
	}
	integrationEvent := domain.IntegrationEvent{
		ID: "40000000-0000-4000-8000-000000000006", IdempotencyKey: "phase8-delivery-1",
		Type: "connector.health", OccurredAt: now, Severity: "info", Title: "Healthy", Attributes: map[string]any{},
	}
	invalidAudit.ActorType = "api_client"
	invalidAudit.ActorID = client.ID
	invalidAudit.ActorName = client.Name
	invalidAudit.Action = "integrations.publish"
	invalidAudit.TargetType = "integration_events"
	invalidAudit.TargetID = "batch"
	invalidAudit.OccurredAt = now
	if _, err := postgres.PublishIntegrationEventsWithAudit(ctx, client.ID, []domain.IntegrationEvent{integrationEvent}, now, invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back integration events")
	}
	validIntegrationAudit := invalidAudit
	validIntegrationAudit.Details = map[string]any{}
	publishResult, err := postgres.PublishIntegrationEventsWithAudit(ctx, client.ID, []domain.IntegrationEvent{integrationEvent}, now, validIntegrationAudit)
	if err != nil || publishResult.Accepted != 1 || publishResult.Duplicates != 0 {
		t.Fatalf("integration event escaped rolled-back transaction: result=%+v err=%v", publishResult, err)
	}
	policyBefore, err := postgres.GetDataRetentionPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	changedPolicy := policyBefore
	changedPolicy.Enabled = !changedPolicy.Enabled
	invalidAudit.ActorType = "user"
	invalidAudit.ActorID = owners[0].ID
	invalidAudit.ActorName = owners[0].Username
	invalidAudit.Action = "retention.update"
	invalidAudit.TargetType = "retention_policy"
	invalidAudit.TargetID = "global"
	if _, err := postgres.UpdateDataRetentionPolicyWithAudit(ctx, changedPolicy, invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back retention policy update")
	}
	policyAfter, err := postgres.GetDataRetentionPolicy(ctx)
	if err != nil || policyAfter.Revision != policyBefore.Revision || policyAfter.Enabled != policyBefore.Enabled {
		t.Fatalf("retention policy changed without its audit: before=%+v after=%+v err=%v", policyBefore, policyAfter, err)
	}

	instance := domain.Instance{
		ID: "40000000-0000-4000-8000-000000000010", Kind: domain.PlatformNewAPI,
		MeasurementLayer: domain.MeasurementEdge, Name: "Phase 8 retention", BaseURL: "https://phase8.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthUnknown, Capabilities: []string{}, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if _, err := postgres.CreateInstance(ctx, instance, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(ctx, `INSERT INTO request_observations (instance_id,source,source_key,occurred_at,outcome,error_class,classification_confidence,latency_ms,input_tokens,output_tokens,charge_microunits,cost_microunits,dimensions) VALUES ($1,'newapi','old-request',$2,'success','none','exact',125,10,20,300,200,'{}')`, instance.ID, now.AddDate(0, 0, -40)); err != nil {
		t.Fatal(err)
	}
	partialHour := now.AddDate(0, 0, -30).UTC().Truncate(time.Hour).Add(30 * time.Minute)
	if _, err := db.Pool().Exec(ctx, `INSERT INTO request_observations (instance_id,source,source_key,occurred_at,outcome,error_class,classification_confidence,latency_ms,input_tokens,output_tokens,charge_microunits,cost_microunits,dimensions) VALUES ($1,'newapi','partial-hour',$2,'success','none','exact',250,1,2,30,20,'{}')`, instance.ID, partialHour); err != nil {
		t.Fatal(err)
	}
	invalidAudit.Action = "retention.run"
	if _, err := postgres.RunDataRetentionWithAudit(ctx, now, invalidAudit); err == nil {
		t.Fatal("invalid audit did not roll back retention run")
	}
	var rawRows, rollupRows int
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM request_observations WHERE instance_id=$1 AND source_key='old-request'`, instance.ID).Scan(&rawRows); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM request_rollups_hourly WHERE instance_id=$1`, instance.ID).Scan(&rollupRows); err != nil {
		t.Fatal(err)
	}
	if rawRows != 1 || rollupRows != 0 {
		t.Fatalf("retention mutation escaped rollback: raw=%d rollups=%d", rawRows, rollupRows)
	}
	validRetentionAudit := invalidAudit
	validRetentionAudit.Details = map[string]any{}
	result, err := postgres.RunDataRetentionWithAudit(ctx, now, validRetentionAudit)
	if err != nil {
		t.Fatal(err)
	}
	if result.RequestObservationsPurged != 1 || result.RollupsWritten != 1 {
		t.Fatalf("unexpected retention result: %+v", result)
	}
	var requests, inputTokens, charge int64
	if err := db.Pool().QueryRow(ctx, `SELECT requests,input_tokens::bigint,charge_microunits::bigint FROM request_rollups_hourly WHERE instance_id=$1`, instance.ID).Scan(&requests, &inputTokens, &charge); err != nil {
		t.Fatal(err)
	}
	if requests != 1 || inputTokens != 10 || charge != 300 {
		t.Fatalf("unexpected rollup: requests=%d input=%d charge=%d", requests, inputTokens, charge)
	}
	var partialRows int
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM request_observations WHERE instance_id=$1 AND source_key='partial-hour'`, instance.ID).Scan(&partialRows); err != nil || partialRows != 1 {
		t.Fatalf("partial cutoff hour should remain raw: rows=%d err=%v", partialRows, err)
	}

	if _, err := db.Pool().Exec(ctx, `INSERT INTO request_observations (instance_id,source,source_key,occurred_at,outcome,error_class,classification_confidence,latency_ms,input_tokens,output_tokens,charge_microunits,cost_microunits,dimensions) VALUES ($1,'newapi','late-request',$2,'error','upstream','exact',5000,5,7,50,40,'{}')`, instance.ID, now.AddDate(0, 0, -40).Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	visibleLateRows, err := postgres.ListRequestObservations(ctx, domain.RequestObservationFilter{InstanceID: instance.ID, From: now.AddDate(0, 0, -41), To: now.AddDate(0, 0, -39)})
	if err != nil || len(visibleLateRows) != 1 || visibleLateRows[0].SourceKey != "late-request" {
		t.Fatalf("late raw evidence must remain visible until it merges: rows=%+v err=%v", visibleLateRows, err)
	}
	second, err := postgres.RunDataRetention(ctx, now.Add(time.Minute))
	if err != nil || second.RollupsWritten != 1 || second.RequestObservationsPurged != 1 {
		t.Fatalf("second retention did not merge one late row: result=%+v err=%v", second, err)
	}
	visibleLateRows, err = postgres.ListRequestObservations(ctx, domain.RequestObservationFilter{InstanceID: instance.ID, From: now.AddDate(0, 0, -41), To: now.AddDate(0, 0, -39)})
	if err != nil || len(visibleLateRows) != 0 {
		t.Fatalf("merged late evidence remained in the raw tier: rows=%+v err=%v", visibleLateRows, err)
	}
	var p95 int64
	var histogram, errorCounts []int64
	if err := db.Pool().QueryRow(ctx, `SELECT requests,p95_latency_ms,latency_histogram,error_class_counts FROM request_rollups_hourly WHERE instance_id=$1`, instance.ID).Scan(&requests, &p95, &histogram, &errorCounts); err != nil {
		t.Fatal(err)
	}
	if requests != 2 || p95 != 7499 || len(histogram) != 24 || histogram[4] != 1 || histogram[13] != 1 || len(errorCounts) != 8 || errorCounts[6] != 1 {
		t.Fatalf("mergeable statistics mismatch: requests=%d p95=%d histogram=%v errors=%v", requests, p95, histogram, errorCounts)
	}
	rollups, err := postgres.ListRequestRollups(ctx, domain.RequestObservationFilter{InstanceID: instance.ID, From: now.AddDate(0, 0, -45).Truncate(time.Hour), To: now.Add(time.Hour).Truncate(time.Hour)})
	if err != nil || len(rollups) != 1 || rollups[0].Requests != 2 || rollups[0].MeasurementLayer != domain.MeasurementEdge {
		t.Fatalf("historical rollup read path mismatch: rollups=%+v err=%v", rollups, err)
	}
	partialRange, err := postgres.ListRequestRollups(ctx, domain.RequestObservationFilter{
		InstanceID: instance.ID,
		From:       now.AddDate(0, 0, -40).UTC().Truncate(time.Hour).Add(30 * time.Minute),
		To:         now.AddDate(0, 0, -40).UTC().Truncate(time.Hour).Add(90 * time.Minute),
	})
	if err != nil || len(partialRange) != 0 {
		t.Fatalf("partial boundary hours must not be overcounted: rollups=%+v err=%v", partialRange, err)
	}
}
