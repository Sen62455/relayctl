package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresGovernanceSnapshotDriftAndChangeLifecycle(t *testing.T) {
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

	instanceID := "00000000-0000-4000-9000-000000007601"
	resourceID := "00000000-0000-4000-9000-000000007602"
	templateID := "00000000-0000-4000-9000-000000007603"
	base := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Governance integration", BaseURL: "https://governance-integration.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: base, UpdatedAt: base,
	}, nil); err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO external_resources (
			id, instance_id, kind, external_id, display_name, status,
			attributes, first_seen_at, last_seen_at
		) VALUES ($1,$2,'channel','76','Governed channel','enabled',$3::jsonb,$4,$4)`,
		resourceID, instanceID, `{"weight":10,"priority":0,"models":["gpt-4.1"],"groups":["default"]}`, base); err != nil {
		t.Fatalf("insert resource: %v", err)
	}

	snapshots, err := dataStore.CaptureConfigSnapshots(ctx, instanceID, "collection", base)
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("initial snapshots=%+v err=%v", snapshots, err)
	}
	duplicate, err := dataStore.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(time.Hour))
	if err != nil || len(duplicate) != 0 {
		t.Fatalf("unchanged snapshot was not deduplicated: %+v err=%v", duplicate, err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE external_resources
		SET attributes=$2::jsonb,last_seen_at=$3
		WHERE id=$1`, resourceID,
		`{"weight":12,"models":["gpt-4.1"],"groups":["default"]}`, base.Add(2*time.Hour)); err != nil {
		t.Fatalf("update resource attributes: %v", err)
	}
	changed, err := dataStore.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(2*time.Hour))
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed snapshots=%+v err=%v", changed, err)
	}
	diffs, err := dataStore.ListConfigSnapshotDiffs(ctx, changed[0].ID)
	if err != nil || len(diffs) != 2 {
		t.Fatalf("snapshot diffs=%+v err=%v", diffs, err)
	}

	template, err := dataStore.CreateDesiredStateTemplate(ctx, domain.DesiredStateTemplate{
		ID: templateID, Name: "Standard channel weight", Platform: domain.PlatformNewAPI,
		InstanceID: instanceID, ResourceKind: "channel", FormID: "channel-routing",
		DesiredValues: map[string]any{"weight": int64(20)}, Severity: domain.AlertSeverityCritical, Enabled: true,
		CreatedBy: "integration", UpdatedBy: "integration", CreatedAt: base, UpdatedAt: base,
	})
	if err != nil {
		t.Fatalf("create desired state template: %v", err)
	}
	drifts, err := dataStore.ReconcileConfigDrifts(ctx, template.ID, base.Add(2*time.Hour+time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "open" {
		t.Fatalf("open drifts=%+v err=%v", drifts, err)
	}
	suggestions, err := dataStore.ListAutomationSuggestions(ctx, domain.AutomationSuggestionFilter{Status: domain.GovernanceSuggestionSuggested})
	if err != nil || len(suggestions) != 1 {
		t.Fatalf("initial suggestions=%+v err=%v", suggestions, err)
	}
	suggestionID := suggestions[0].ID

	if _, err := pool.Exec(ctx, `UPDATE external_resources SET attributes=$2::jsonb,last_seen_at=$3 WHERE id=$1`,
		resourceID, `{"weight":20,"priority":0,"models":["gpt-4.1"],"groups":["default"]}`, base.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	drifts, err = dataStore.ReconcileConfigDrifts(ctx, template.ID, base.Add(3*time.Hour+time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "resolved" {
		t.Fatalf("resolved drifts=%+v err=%v", drifts, err)
	}
	archived, err := dataStore.GetAutomationSuggestion(ctx, suggestionID)
	if err != nil || archived.Status != domain.GovernanceSuggestionExpired {
		t.Fatalf("resolved suggestion=%+v err=%v", archived, err)
	}

	if _, err := pool.Exec(ctx, `UPDATE external_resources SET attributes=$2::jsonb,last_seen_at=$3 WHERE id=$1`,
		resourceID, `{"weight":9,"priority":0,"models":["gpt-4.1"],"groups":["default"]}`, base.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	drifts, err = dataStore.ReconcileConfigDrifts(ctx, template.ID, base.Add(4*time.Hour+time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "open" {
		t.Fatalf("reopened drifts=%+v err=%v", drifts, err)
	}
	reactivated, err := dataStore.GetAutomationSuggestion(ctx, suggestionID)
	if err != nil || reactivated.Status != domain.GovernanceSuggestionSuggested || reactivated.ChangeID != "" {
		t.Fatalf("reactivated suggestion=%+v err=%v", reactivated, err)
	}

	due := base.Add(6 * time.Hour)
	change, err := dataStore.CreateGovernanceChange(ctx, domain.GovernanceChange{
		ID: "00000000-0000-4000-9000-000000007604", InstanceID: instanceID, ResourceID: resourceID,
		ActionType: "resource_form", FormID: "channel-routing", ActionLabel: "Update routing", ExpectedRevision: "revision-1",
		Values: map[string]any{"weight": 20}, BeforeValues: map[string]any{"weight": 9},
		AfterValues: map[string]any{"weight": 20}, RollbackValues: map[string]any{"weight": 9}, AutoRollback: true,
		RequestedBy: "integration", RequestedAt: base.Add(5 * time.Hour), UpdatedAt: base.Add(5 * time.Hour),
	})
	if err != nil {
		t.Fatalf("create governance change: %v", err)
	}
	change, err = dataStore.DecideGovernanceChange(ctx, change.ID, domain.GovernanceChangeApproved, "approver", &due, base.Add(5*time.Hour+time.Minute))
	if err != nil || change.Status != domain.GovernanceChangeScheduled {
		t.Fatalf("schedule governance change=%+v err=%v", change, err)
	}
	if _, err := dataStore.ClaimGovernanceChange(ctx, "worker-early", time.Minute, due.Add(-time.Second)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("future governance change was claimable: %v", err)
	}
	claimed, err := dataStore.ClaimGovernanceChange(ctx, "worker-1", time.Minute, due)
	if err != nil || claimed.ClaimMode != domain.GovernanceChangeScheduled {
		t.Fatalf("claim scheduled governance change=%+v err=%v", claimed, err)
	}
	pending, err := dataStore.CompleteGovernanceChange(ctx, domain.GovernanceChangeCompletion{
		ID: change.ID, Worker: "worker-1", Status: domain.GovernanceChangeRollbackPending,
		Actor: "integration-worker", ErrorCode: "upstream_error", FinishedAt: due.Add(time.Second),
	})
	if err != nil || pending.Status != domain.GovernanceChangeRollbackPending || pending.FinishedAt != nil {
		t.Fatalf("queue rollback=%+v err=%v", pending, err)
	}
	rollback, err := dataStore.ClaimGovernanceChange(ctx, "worker-2", time.Minute, due.Add(2*time.Second))
	if err != nil || rollback.ClaimMode != domain.GovernanceChangeRollbackPending {
		t.Fatalf("claim rollback=%+v err=%v", rollback, err)
	}
	completed, err := dataStore.CompleteGovernanceChange(ctx, domain.GovernanceChangeCompletion{
		ID: change.ID, Worker: "worker-2", Status: domain.GovernanceChangeRolledBack,
		Actor: "integration-worker", Result: map[string]any{"rollback": "verified"}, FinishedAt: due.Add(3 * time.Second),
	})
	if err != nil || completed.Status != domain.GovernanceChangeRolledBack || completed.FinishedAt == nil {
		t.Fatalf("complete rollback=%+v err=%v", completed, err)
	}

	action, err := dataStore.CreateGovernanceChange(ctx, domain.GovernanceChange{
		ID: "00000000-0000-4000-9000-000000007605", InstanceID: instanceID, ResourceID: resourceID,
		ActionType: "resource_action", ActionID: "test_connection", ActionLabel: "Test connection",
		Values: map[string]any{}, BeforeValues: map[string]any{}, AfterValues: map[string]any{"action": "test_connection"}, RollbackValues: map[string]any{},
		RequestedBy: "integration", RequestedAt: due.Add(time.Hour), UpdatedAt: due.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.DecideGovernanceChange(ctx, action.ID, domain.GovernanceChangeApproved, "approver", nil, action.RequestedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.ClaimGovernanceChange(ctx, "crashed-worker", time.Minute, action.RequestedAt); err != nil {
		t.Fatal(err)
	}
	recovered, err := dataStore.ClaimGovernanceChange(ctx, "recovery-worker", time.Minute, action.RequestedAt.Add(61*time.Second))
	if err != nil || recovered.ClaimMode != domain.GovernanceChangeExecuting {
		t.Fatalf("recover expired execution lease=%+v err=%v", recovered, err)
	}
}

func TestPostgresGovernanceReconcileEvaluatesMoreThanFiveHundredResources(t *testing.T) {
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
	instanceID := "00000000-0000-4000-9000-000000007611"
	templateID := "00000000-0000-4000-9000-000000007612"
	base := time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC)
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Governance scale integration", BaseURL: "https://governance-scale.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: base, UpdatedAt: base,
	}, nil); err != nil {
		t.Fatalf("create scale instance: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		WITH resources AS (
			INSERT INTO external_resources (
				id,instance_id,kind,external_id,display_name,status,attributes,first_seen_at,last_seen_at
			)
			SELECT gen_random_uuid(),$1,'channel',value::text,'Channel '||value,'enabled',
				'{"weight":1}'::jsonb,$2,$2
			FROM generate_series(1,501) value
			RETURNING id
		)
		INSERT INTO config_snapshots (
			id,instance_id,resource_id,platform,resource_kind,form_id,source,values,checksum,
			field_coverage,missing_fields,observed_at,created_at
		)
		SELECT gen_random_uuid(),$1,id,'newapi','channel','channel-routing','collection',
			'{"weight":1}'::jsonb,repeat('0',64),ARRAY['weight']::text[],ARRAY[]::text[],$2,$2
		FROM resources`, instanceID, base); err != nil {
		t.Fatalf("seed scale snapshots: %v", err)
	}
	if _, err := dataStore.CreateDesiredStateTemplate(ctx, domain.DesiredStateTemplate{
		ID: templateID, Name: "Scale standard weight", Platform: domain.PlatformNewAPI,
		InstanceID: instanceID, ResourceKind: "channel", FormID: "channel-routing",
		DesiredValues: map[string]any{"weight": int64(2)}, Severity: domain.AlertSeverityWarning, Enabled: true,
		CreatedBy: "integration", UpdatedBy: "integration", CreatedAt: base, UpdatedAt: base,
	}); err != nil {
		t.Fatalf("create scale template: %v", err)
	}
	if _, err := dataStore.ReconcileConfigDrifts(ctx, templateID, base.Add(time.Minute)); err != nil {
		t.Fatalf("reconcile scale drift: %v", err)
	}
	var driftCount, suggestionCount int
	if err := pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM config_drifts WHERE template_id=$1 AND status='open'),
			(SELECT count(*) FROM automation_suggestions WHERE source_type='config_drift' AND instance_id=$2 AND status='suggested')`,
		templateID, instanceID).Scan(&driftCount, &suggestionCount); err != nil {
		t.Fatalf("count scale governance rows: %v", err)
	}
	if driftCount != 501 || suggestionCount != 501 {
		t.Fatalf("governance reconciliation was truncated: drifts=%d suggestions=%d", driftCount, suggestionCount)
	}
}
