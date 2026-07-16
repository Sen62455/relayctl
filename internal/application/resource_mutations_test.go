package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type formManagementConnector struct {
	executeCalls     int
	requiresApproval bool
}

func (c *formManagementConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (c *formManagementConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c *formManagementConnector) ResourceForms(_ connectors.ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if resource.Kind != "channel" {
		return []domain.ResourceFormDefinition{}
	}
	return []domain.ResourceFormDefinition{{ID: "routing", Label: "路由配置", Tone: "warning", RequiresApproval: c.requiresApproval}}
}

func TestApprovalRequiredMutationCannotBypassQueueAndExecutesAfterDecision(t *testing.T) {
	connector := &formManagementConnector{requiresApproval: true}
	service, resource := createFormManagementResource(t, connector)
	form, err := service.GetResourceForm(context.Background(), resource.ID, "routing")
	if err != nil {
		t.Fatal(err)
	}
	if !form.RequiresApproval {
		t.Fatal("approval contract was not propagated to the form")
	}
	request := domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"weight": float64(20)}}
	if _, err := service.ExecuteResourceMutation(context.Background(), resource.ID, "routing", request); err == nil || connector.executeCalls != 0 {
		t.Fatalf("approval-required mutation bypassed the queue: calls=%d err=%v", connector.executeCalls, err)
	}
	approval, err := service.CreateManagementApproval(context.Background(), CreateManagementApprovalInput{
		ResourceID: resource.ID, FormID: "routing", ExpectedRevision: request.ExpectedRevision, Values: request.Values,
	})
	if err != nil {
		t.Fatal(err)
	}
	if approval.Status != domain.ManagementApprovalPending || len(approval.Timeline) != 1 || approval.Timeline[0].Type != domain.ManagementApprovalRequested {
		t.Fatalf("unexpected requested approval: %+v", approval)
	}
	completed, err := service.ApproveManagementApproval(context.Background(), approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.ManagementApprovalSucceeded || connector.executeCalls != 1 || len(completed.Timeline) != 4 {
		t.Fatalf("approved mutation did not complete: approval=%+v calls=%d", completed, connector.executeCalls)
	}
	encoded, err := json.Marshal(completed)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("shown-once")) {
		t.Fatalf("one-time mutation secret entered approval history: %s", encoded)
	}
	if _, err := service.ApproveManagementApproval(context.Background(), approval.ID); err == nil || connector.executeCalls != 1 {
		t.Fatalf("completed approval executed twice: calls=%d err=%v", connector.executeCalls, err)
	}
}

func (c *formManagementConnector) GetResourceForm(
	_ context.Context,
	_ connectors.Target,
	credential connectors.Credential,
	_ connectors.ResourceActionContext,
	_ domain.ExternalResource,
	_ string,
) (domain.ManagementForm, error) {
	if credential["access_token"] != "form-secret" {
		return domain.ManagementForm{}, errors.New("credential mismatch")
	}
	return domain.ManagementForm{
		ID: "routing", Label: "路由配置", Revision: "revision-1",
		Fields: []domain.ManagementFormField{{ID: "weight", Label: "权重", Type: "number"}},
		Values: map[string]any{"weight": float64(10)}, Warnings: []string{},
	}, nil
}

func (c *formManagementConnector) PreviewResourceMutation(
	ctx context.Context,
	target connectors.Target,
	credential connectors.Credential,
	actionContext connectors.ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	form, err := c.GetResourceForm(ctx, target, credential, actionContext, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	if request.ExpectedRevision != form.Revision {
		return domain.ManagementMutationPreview{}, connectors.ErrRevisionConflict
	}
	return domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: "更新路由", Revision: form.Revision, Changed: true,
		ChangedFields: []string{"weight"}, Before: form.Values, After: request.Values,
		Impact: map[string]any{"routes": 1}, Warnings: []string{},
	}, nil
}

func (c *formManagementConnector) ExecuteResourceMutation(
	ctx context.Context,
	target connectors.Target,
	credential connectors.Credential,
	actionContext connectors.ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (connectors.ResourceMutationResponse, error) {
	if _, err := c.PreviewResourceMutation(ctx, target, credential, actionContext, resource, formID, request); err != nil {
		return connectors.ResourceMutationResponse{}, err
	}
	c.executeCalls++
	return connectors.ResourceMutationResponse{HTTPStatus: 200, Changed: true, OneTimeSecret: "shown-once"}, nil
}

func TestResourceMutationFormPreviewExecutionAndAudit(t *testing.T) {
	connector := &formManagementConnector{}
	service, resource := createFormManagementResource(t, connector)
	detail, err := service.GetResourceDetail(context.Background(), resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Forms) != 1 || detail.Forms[0].ID != "routing" {
		t.Fatalf("resource forms not advertised: %#v", detail.Forms)
	}
	form, err := service.GetResourceForm(context.Background(), resource.ID, "routing")
	if err != nil {
		t.Fatal(err)
	}
	request := domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"weight": float64(20)}}
	preview, err := service.PreviewResourceMutation(context.Background(), resource.ID, "routing", request)
	if err != nil || !preview.Changed || len(preview.ChangedFields) != 1 {
		t.Fatalf("preview=%#v err=%v", preview, err)
	}
	execution, err := service.ExecuteResourceMutation(context.Background(), resource.ID, "routing", request)
	if err != nil {
		t.Fatal(err)
	}
	if execution.OneTimeSecret != "shown-once" || connector.executeCalls != 1 || execution.Operation.Status != domain.ManagementOperationSucceeded {
		t.Fatalf("unexpected execution: %#v calls=%d", execution, connector.executeCalls)
	}
	detail, err = service.GetResourceDetail(context.Background(), resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Operations) != 1 || detail.Operations[0].Action != "form:routing" || detail.Operations[0].Result.Changed == nil || !*detail.Operations[0].Result.Changed {
		t.Fatalf("mutation audit missing: %#v", detail.Operations)
	}
	if _, err := service.PreviewResourceMutation(context.Background(), resource.ID, "routing", domain.ResourceMutationRequest{
		ExpectedRevision: "stale", Values: map[string]any{"weight": float64(30)},
	}); !errors.Is(err, connectors.ErrRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
}

func createFormManagementResource(t *testing.T, connector *formManagementConnector) (*Service, domain.ExternalResource) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x73}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Form instance", BaseURL: "https://form.example.test",
		Credential: connectors.Credential{"access_token": "form-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "form-test", 3, time.Minute)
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
		now := time.Now().UTC()
		if err := dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
			Resources: &domain.ResourceCollection{Kind: "channel", CollectedAt: now, Resources: []domain.ExternalResource{{
				Kind: "channel", ExternalID: "7", DisplayName: "Form channel", Status: "enabled", Attributes: map[string]any{},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("form resource setup failed: %#v err=%v", page, err)
	}
	return service, page.Items[0]
}
