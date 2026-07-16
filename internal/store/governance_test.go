package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryConfigSnapshotsDeduplicateAndRecordFieldDiffs(t *testing.T) {
	ctx := context.Background()
	memory, _, resourceID, resourceKey := governanceTestMemory()
	base := time.Date(2026, 7, 15, 2, 0, 0, 0, time.UTC)

	created, err := memory.CaptureConfigSnapshots(ctx, "", "collection", base)
	if err != nil || len(created) != 1 {
		t.Fatalf("initial capture: snapshots=%+v err=%v", created, err)
	}
	if created[0].Values["weight"] != float64(10) || len(created[0].FieldCoverage) != 4 || len(created[0].MissingFields) != 0 {
		t.Fatalf("unexpected initial snapshot: %+v", created[0])
	}
	unchanged, err := memory.CaptureConfigSnapshots(ctx, "", "collection", base.Add(time.Hour))
	if err != nil || len(unchanged) != 0 {
		t.Fatalf("unchanged capture was not deduplicated: snapshots=%+v err=%v", unchanged, err)
	}

	resource := memory.resources[resourceKey]
	resource.Attributes["weight"] = int64(20)
	delete(resource.Attributes, "priority")
	memory.resources[resourceKey] = resource
	changed, err := memory.CaptureConfigSnapshots(ctx, "", "collection", base.Add(2*time.Hour))
	if err != nil || len(changed) != 1 {
		t.Fatalf("changed capture: snapshots=%+v err=%v", changed, err)
	}
	if len(changed[0].MissingFields) != 1 || changed[0].MissingFields[0] != "priority" {
		t.Fatalf("missing field coverage was not recorded: %+v", changed[0])
	}
	diffs, err := memory.ListConfigSnapshotDiffs(ctx, changed[0].ID)
	if err != nil || len(diffs) != 2 {
		t.Fatalf("snapshot diffs: %+v err=%v", diffs, err)
	}
	got := map[string]string{}
	for _, diff := range diffs {
		got[diff.FieldPath] = diff.ChangeType
	}
	if got["priority"] != "removed" || got["weight"] != "changed" {
		t.Fatalf("unexpected field diffs: %+v", diffs)
	}

	periodic, err := memory.CaptureConfigSnapshots(ctx, "", "collection", base.Add(8*time.Hour))
	if err != nil || len(periodic) != 1 {
		t.Fatalf("six-hour periodic capture: snapshots=%+v err=%v", periodic, err)
	}
	periodicDiffs, err := memory.ListConfigSnapshotDiffs(ctx, periodic[0].ID)
	if err != nil || len(periodicDiffs) != 0 {
		t.Fatalf("unchanged periodic snapshot recorded diffs: %+v err=%v", periodicDiffs, err)
	}
	snapshots, err := memory.ListConfigSnapshots(ctx, domain.ConfigSnapshotFilter{ResourceID: resourceID, Limit: 10})
	if err != nil || len(snapshots) != 3 {
		t.Fatalf("snapshot history: len=%d err=%v", len(snapshots), err)
	}
}

func TestMemoryConfigDriftResolvesAndReactivatesSuggestionOnRecurrence(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, _, resourceKey := governanceTestMemory()
	base := time.Date(2026, 7, 15, 4, 0, 0, 0, time.UTC)
	if _, err := memory.CaptureConfigSnapshots(ctx, instanceID, "collection", base); err != nil {
		t.Fatal(err)
	}
	template, err := memory.CreateDesiredStateTemplate(ctx, domain.DesiredStateTemplate{
		ID: "00000000-0000-4000-9000-000000007001", Name: "Standard channel weight",
		Platform: domain.PlatformNewAPI, InstanceID: instanceID, ResourceKind: "channel",
		FormID: "channel-routing", DesiredValues: map[string]any{"weight": int64(20)},
		Severity: domain.AlertSeverityWarning, Enabled: true, CreatedBy: "test", UpdatedBy: "test",
		CreatedAt: base, UpdatedAt: base,
	})
	if err != nil {
		t.Fatal(err)
	}
	drifts, err := memory.ReconcileConfigDrifts(ctx, template.ID, base.Add(time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "open" {
		t.Fatalf("open drift: %+v err=%v", drifts, err)
	}
	suggestions, err := memory.ListAutomationSuggestions(ctx, domain.AutomationSuggestionFilter{Status: domain.GovernanceSuggestionSuggested})
	if err != nil || len(suggestions) != 1 {
		t.Fatalf("initial suggestion: %+v err=%v", suggestions, err)
	}
	suggestionID := suggestions[0].ID
	if _, err := memory.UpdateAutomationSuggestionStatus(ctx, suggestionID, domain.GovernanceSuggestionDismissed, "", base.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	template.Enabled = false
	template.UpdatedAt = base.Add(3 * time.Minute)
	if _, err := memory.UpdateDesiredStateTemplate(ctx, template); err != nil {
		t.Fatal(err)
	}
	drifts, err = memory.ReconcileConfigDrifts(ctx, template.ID, base.Add(3*time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "resolved" {
		t.Fatalf("disabled template did not resolve drift: %+v err=%v", drifts, err)
	}
	archived, err := memory.GetAutomationSuggestion(ctx, suggestionID)
	if err != nil || archived.Status != domain.GovernanceSuggestionExpired {
		t.Fatalf("resolved suggestion was not archived: %+v err=%v", archived, err)
	}

	template.Revision++
	template.Enabled = true
	template.UpdatedAt = base.Add(4 * time.Minute)
	if _, err := memory.UpdateDesiredStateTemplate(ctx, template); err != nil {
		t.Fatal(err)
	}
	drifts, err = memory.ReconcileConfigDrifts(ctx, template.ID, base.Add(4*time.Minute))
	if err != nil || len(drifts) != 1 || drifts[0].Status != "open" {
		t.Fatalf("re-enabled template did not reopen drift: %+v err=%v", drifts, err)
	}
	reactivated, err := memory.GetAutomationSuggestion(ctx, suggestionID)
	if err != nil || reactivated.Status != domain.GovernanceSuggestionSuggested || reactivated.ChangeID != "" {
		t.Fatalf("recurring drift did not reactivate suggestion: %+v err=%v", reactivated, err)
	}

	resource := memory.resources[resourceKey]
	resource.Attributes["weight"] = int64(20)
	memory.resources[resourceKey] = resource
	if _, err := memory.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	drifts, err = memory.ReconcileConfigDrifts(ctx, template.ID, base.Add(5*time.Minute))
	if err != nil || drifts[0].Status != "resolved" {
		t.Fatalf("matching state did not resolve drift: %+v err=%v", drifts, err)
	}

	resource = memory.resources[resourceKey]
	resource.Attributes["weight"] = int64(10)
	memory.resources[resourceKey] = resource
	if _, err := memory.CaptureConfigSnapshots(ctx, instanceID, "collection", base.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	drifts, err = memory.ReconcileConfigDrifts(ctx, template.ID, base.Add(6*time.Minute))
	if err != nil || drifts[0].Status != "open" {
		t.Fatalf("recurring mismatch did not reopen drift: %+v err=%v", drifts, err)
	}
	reactivated, err = memory.GetAutomationSuggestion(ctx, suggestionID)
	if err != nil || reactivated.Status != domain.GovernanceSuggestionSuggested {
		t.Fatalf("recurring mismatch did not recreate actionable suggestion: %+v err=%v", reactivated, err)
	}
}

func TestMemoryGovernanceChangeScheduleLeaseRecoveryAndRollbackLifecycle(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, resourceID, _ := governanceTestMemory()
	base := time.Date(2026, 7, 15, 6, 0, 0, 0, time.UTC)
	due := base.Add(time.Hour)
	action, err := memory.CreateGovernanceChange(ctx, domain.GovernanceChange{
		ID: "00000000-0000-4000-9000-000000007101", InstanceID: instanceID, ResourceID: resourceID,
		ActionType: "resource_action", ActionID: "test_connection", ActionLabel: "Test connection",
		Values: map[string]any{}, BeforeValues: map[string]any{}, AfterValues: map[string]any{"action": "test_connection"},
		RollbackValues: map[string]any{}, RequestedBy: "test", RequestedAt: base, UpdatedAt: base,
	})
	if err != nil || action.Status != domain.GovernanceChangePendingApproval {
		t.Fatalf("create change: %+v err=%v", action, err)
	}
	if _, err := memory.ClaimGovernanceChange(ctx, "worker", time.Minute, base); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unapproved change was claimable: %v", err)
	}
	action, err = memory.DecideGovernanceChange(ctx, action.ID, domain.GovernanceChangeApproved, "approver", &due, base.Add(time.Minute))
	if err != nil || action.Status != domain.GovernanceChangeScheduled {
		t.Fatalf("schedule change: %+v err=%v", action, err)
	}
	if _, err := memory.ClaimGovernanceChange(ctx, "worker", time.Minute, due.Add(-time.Second)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("future change was claimable: %v", err)
	}
	claimed, err := memory.ClaimGovernanceChange(ctx, "worker-1", time.Minute, due)
	if err != nil || claimed.Status != domain.GovernanceChangeExecuting || claimed.ClaimMode != domain.GovernanceChangeScheduled {
		t.Fatalf("claim scheduled change: %+v err=%v", claimed, err)
	}
	if _, err := memory.ClaimGovernanceChange(ctx, "worker-2", time.Minute, due.Add(30*time.Second)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("leased change was claimed twice: %v", err)
	}
	recovered, err := memory.ClaimGovernanceChange(ctx, "worker-2", time.Minute, due.Add(61*time.Second))
	if err != nil || recovered.ClaimMode != domain.GovernanceChangeExecuting {
		t.Fatalf("expired execution lease was not recovered: %+v err=%v", recovered, err)
	}
	if _, err := memory.CompleteGovernanceChange(ctx, domain.GovernanceChangeCompletion{
		ID: recovered.ID, Worker: "worker-2", Status: domain.GovernanceChangeFailed,
		Actor: "test-worker", ErrorCode: "execution_state_unknown", FinishedAt: due.Add(62 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	form, err := memory.CreateGovernanceChange(ctx, domain.GovernanceChange{
		ID: "00000000-0000-4000-9000-000000007102", InstanceID: instanceID, ResourceID: resourceID,
		ActionType: "resource_form", FormID: "channel-routing", ActionLabel: "Update routing", ExpectedRevision: "revision-1",
		Values: map[string]any{"weight": 20}, BeforeValues: map[string]any{"weight": 10},
		AfterValues: map[string]any{"weight": 20}, RollbackValues: map[string]any{"weight": 10},
		AutoRollback: true, RequestedBy: "test", RequestedAt: base.Add(2 * time.Hour), UpdatedAt: base.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := memory.DecideGovernanceChange(ctx, form.ID, domain.GovernanceChangeApproved, "approver", nil, form.RequestedAt); err != nil {
		t.Fatal(err)
	}
	claimed, err = memory.ClaimGovernanceChange(ctx, "worker-3", time.Minute, form.RequestedAt)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := memory.CompleteGovernanceChange(ctx, domain.GovernanceChangeCompletion{
		ID: claimed.ID, Worker: "worker-3", Status: domain.GovernanceChangeRollbackPending,
		Actor: "test-worker", ErrorCode: "upstream_error", FinishedAt: form.RequestedAt.Add(time.Second),
	})
	if err != nil || pending.Status != domain.GovernanceChangeRollbackPending || pending.FinishedAt != nil {
		t.Fatalf("queue rollback: %+v err=%v", pending, err)
	}
	rollback, err := memory.ClaimGovernanceChange(ctx, "worker-4", time.Minute, form.RequestedAt.Add(2*time.Second))
	if err != nil || rollback.ClaimMode != domain.GovernanceChangeRollbackPending {
		t.Fatalf("claim rollback: %+v err=%v", rollback, err)
	}
	completed, err := memory.CompleteGovernanceChange(ctx, domain.GovernanceChangeCompletion{
		ID: rollback.ID, Worker: "worker-4", Status: domain.GovernanceChangeRolledBack,
		Actor: "test-worker", Result: map[string]any{"rollback": "verified"}, FinishedAt: form.RequestedAt.Add(3 * time.Second),
	})
	if err != nil || completed.Status != domain.GovernanceChangeRolledBack || completed.FinishedAt == nil {
		t.Fatalf("complete rollback: %+v err=%v", completed, err)
	}
}

func governanceTestMemory() (*Memory, string, string, string) {
	memory := NewMemory()
	instanceID := "00000000-0000-4000-9000-000000007201"
	resourceID := "00000000-0000-4000-9000-000000007202"
	resourceKey := memoryResourceKey(instanceID, "channel", "7")
	memory.instances[instanceID] = domain.Instance{ID: instanceID, Name: "Governance NewAPI", Kind: domain.PlatformNewAPI}
	memory.resources[resourceKey] = domain.ExternalResource{
		ID: resourceID, InstanceID: instanceID, Kind: "channel", ExternalID: "7", DisplayName: "Primary channel", Status: "enabled",
		Attributes: map[string]any{"weight": int64(10), "priority": int64(0), "models": []string{"gpt-4.1"}, "groups": []string{"default"}},
	}
	return memory, instanceID, resourceID, resourceKey
}
