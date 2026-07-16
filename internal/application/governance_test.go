package application

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type governanceFormConnector struct {
	requests []domain.ResourceMutationRequest
}

func (c *governanceFormConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (c *governanceFormConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c *governanceFormConnector) ResourceForms(connectors.ResourceActionContext, domain.ExternalResource) []domain.ResourceFormDefinition {
	return []domain.ResourceFormDefinition{{ID: "channel-routing", Label: "Channel routing", Tone: "warning"}}
}

func (c *governanceFormConnector) GetResourceForm(context.Context, connectors.Target, connectors.Credential, connectors.ResourceActionContext, domain.ExternalResource, string) (domain.ManagementForm, error) {
	return domain.ManagementForm{
		ID: "channel-routing", Label: "Channel routing", Revision: "revision-1",
		Fields: []domain.ManagementFormField{{ID: "weight", Label: "Weight", Type: "number"}},
		Values: map[string]any{"weight": float64(10)}, Warnings: []string{},
	}, nil
}

func (c *governanceFormConnector) PreviewResourceMutation(_ context.Context, _ connectors.Target, _ connectors.Credential, _ connectors.ResourceActionContext, _ domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (domain.ManagementMutationPreview, error) {
	if request.ExpectedRevision != "revision-1" {
		return domain.ManagementMutationPreview{}, connectors.ErrRevisionConflict
	}
	return domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: "Update channel routing", Revision: request.ExpectedRevision, Changed: true,
		ChangedFields: []string{"weight"}, Before: map[string]any{"weight": float64(10)}, After: request.Values,
		Impact: map[string]any{"channels": 1}, Warnings: []string{},
	}, nil
}

func (c *governanceFormConnector) ExecuteResourceMutation(_ context.Context, _ connectors.Target, _ connectors.Credential, _ connectors.ResourceActionContext, _ domain.ExternalResource, _ string, request domain.ResourceMutationRequest) (connectors.ResourceMutationResponse, error) {
	c.requests = append(c.requests, request)
	if len(c.requests) == 1 {
		return connectors.ResourceMutationResponse{}, errors.New("simulated upstream failure")
	}
	return connectors.ResourceMutationResponse{HTTPStatus: 200, Changed: true}, nil
}

func TestGovernanceSuggestionRequiresSeparateApprovalAndRollsBackFixedForm(t *testing.T) {
	connector := &governanceFormConnector{}
	service, dataStore, resource := createGovernanceFormResource(t, connector)
	ctx := context.Background()
	now := time.Date(2026, 7, 15, 8, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }
	suggestion, err := dataStore.UpsertAutomationSuggestion(ctx, domain.AutomationSuggestion{
		ID: "00000000-0000-4000-9000-000000007301", SourceType: "config_drift", SourceID: "drift-1",
		InstanceID: resource.InstanceID, ResourceID: resource.ID, ActionType: "resource_form", FormID: "channel-routing",
		Title: "Repair channel weight", Reason: "weight differs from desired state", ProposedValues: map[string]any{"weight": float64(20)},
		Confidence: "exact", Status: domain.GovernanceSuggestionSuggested, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	change, err := service.SubmitAutomationSuggestion(ctx, suggestion.ID, SubmitAutomationSuggestionInput{AutoRollback: true})
	if err != nil || change.Status != domain.GovernanceChangePendingApproval || len(connector.requests) != 0 {
		t.Fatalf("submission executed a change: change=%+v requests=%d err=%v", change, len(connector.requests), err)
	}
	change, err = service.ApproveGovernanceChange(ctx, change.ID)
	if err != nil || change.Status != domain.GovernanceChangeApproved || len(connector.requests) != 0 {
		t.Fatalf("approval bypassed worker: change=%+v requests=%d err=%v", change, len(connector.requests), err)
	}

	claimed, err := dataStore.ClaimGovernanceChange(ctx, "worker-1", time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service.runGovernanceChange(ctx, logger, "worker-1", claimed)
	change, err = dataStore.GetGovernanceChange(ctx, change.ID)
	if err != nil || change.Status != domain.GovernanceChangeRollbackPending || len(connector.requests) != 1 {
		t.Fatalf("failed execution did not queue rollback: change=%+v requests=%d err=%v", change, len(connector.requests), err)
	}

	now = now.Add(time.Second)
	rollback, err := dataStore.ClaimGovernanceChange(ctx, "worker-2", time.Minute, now)
	if err != nil || rollback.ClaimMode != domain.GovernanceChangeRollbackPending {
		t.Fatalf("claim rollback: %+v err=%v", rollback, err)
	}
	service.runGovernanceChange(ctx, logger, "worker-2", rollback)
	change, err = dataStore.GetGovernanceChange(ctx, change.ID)
	if err != nil || change.Status != domain.GovernanceChangeRolledBack || len(connector.requests) != 2 {
		t.Fatalf("rollback did not finish: change=%+v requests=%d err=%v", change, len(connector.requests), err)
	}
	if got := connector.requests[1].Values["weight"]; got != float64(10) {
		t.Fatalf("rollback did not use approval-time before values: %+v", connector.requests[1])
	}
}

func TestRecoveredResourceActionFailsBeforeMaintenanceDeferral(t *testing.T) {
	connector := &managementConnector{}
	service, dataStore, resource := createManagementTestResource(t, connector)
	ctx := context.Background()
	started := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	window, err := dataStore.CreateMaintenanceWindow(ctx, domain.MaintenanceWindow{
		ID: "00000000-0000-4000-9000-000000007401", Name: "One minute window", InstanceID: resource.InstanceID,
		Timezone: "UTC", Weekdays: []int{int(started.Weekday())}, StartMinute: started.Hour() * 60,
		DurationMinutes: 1, Enabled: true, CreatedBy: "test", UpdatedBy: "test", CreatedAt: started, UpdatedAt: started,
	})
	if err != nil {
		t.Fatal(err)
	}
	change, err := dataStore.CreateGovernanceChange(ctx, domain.GovernanceChange{
		ID: "00000000-0000-4000-9000-000000007402", InstanceID: resource.InstanceID, ResourceID: resource.ID,
		ActionType: "resource_action", ActionID: "enable", ActionLabel: "Enable channel",
		Values: map[string]any{}, BeforeValues: map[string]any{}, AfterValues: map[string]any{"action": "enable"}, RollbackValues: map[string]any{},
		MaintenanceWindowID: window.ID, RequestedBy: "test", RequestedAt: started.Add(-time.Minute), UpdatedAt: started.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.DecideGovernanceChange(ctx, change.ID, domain.GovernanceChangeApproved, "approver", nil, started.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.ClaimGovernanceChange(ctx, "worker-before-crash", time.Minute, started); err != nil {
		t.Fatal(err)
	}
	recoveredAt := started.Add(61 * time.Second)
	recovered, err := dataStore.ClaimGovernanceChange(ctx, "worker-after-crash", time.Minute, recoveredAt)
	if err != nil || recovered.ClaimMode != domain.GovernanceChangeExecuting {
		t.Fatalf("recover action lease: %+v err=%v", recovered, err)
	}
	service.now = func() time.Time { return recoveredAt }
	service.runGovernanceChange(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), "worker-after-crash", recovered)
	completed, err := dataStore.GetGovernanceChange(ctx, change.ID)
	if err != nil || completed.Status != domain.GovernanceChangeFailed || completed.ErrorCode != "execution_state_unknown" || connector.actionCalls != 0 {
		t.Fatalf("uncertain action was deferred or replayed: change=%+v calls=%d err=%v", completed, connector.actionCalls, err)
	}
}

func createGovernanceFormResource(t *testing.T, connector *governanceFormConnector) (*Service, *store.Memory, domain.ExternalResource) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x77}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Governance form", BaseURL: "https://governance-form.example.test",
		Credential: connectors.Credential{"access_token": "test-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "governance-form", 3, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Stream != domain.CollectionStreamResources {
			if err := dataStore.ReleaseCollectionJobs(context.Background(), []domain.CollectionJob{job}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		finishedAt := time.Now().UTC()
		if err := dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: finishedAt.Add(-time.Second), FinishedAt: finishedAt,
			Resources: &domain.ResourceCollection{Kind: "channel", CollectedAt: finishedAt, Resources: []domain.ExternalResource{{
				Kind: "channel", ExternalID: "71", DisplayName: "Governed channel", Status: "enabled",
				Attributes: map[string]any{"weight": 10},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("governance resource setup failed: %+v err=%v", page, err)
	}
	return service, dataStore, page.Items[0]
}
