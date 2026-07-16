package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type tenantHTTPConnector struct {
	executeCalls int
}

func (c *tenantHTTPConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (c *tenantHTTPConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c *tenantHTTPConnector) ResourceForms(_ connectors.ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if resource.Kind != domain.TenantResourceUser {
		return []domain.ResourceFormDefinition{}
	}
	return []domain.ResourceFormDefinition{{
		ID: "user-quota", Label: "用户额度", Description: "调整用户额度", Tone: "warning", RequiresApproval: true,
	}}
}

func (c *tenantHTTPConnector) GetResourceForm(
	_ context.Context,
	_ connectors.Target,
	credential connectors.Credential,
	_ connectors.ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
) (domain.ManagementForm, error) {
	if credential["access_token"] != "tenant-http-secret" {
		return domain.ManagementForm{}, errors.New("credential mismatch")
	}
	if resource.Kind != domain.TenantResourceUser || formID != "user-quota" {
		return domain.ManagementForm{}, errors.New("form unavailable")
	}
	minimum, maximum := float64(0), float64(1_000_000)
	return domain.ManagementForm{
		ID: formID, Label: "用户额度", Revision: "tenant-revision-1", RequiresApproval: true,
		Fields: []domain.ManagementFormField{{ID: "quotaUsd", Label: "额度 (USD)", Type: "number", Required: true, Min: &minimum, Max: &maximum}},
		Values: map[string]any{"quotaUsd": 10.0}, Warnings: []string{"批准后才会写入上游"},
	}, nil
}

func (c *tenantHTTPConnector) PreviewResourceMutation(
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
	value, ok := request.Values["quotaUsd"].(float64)
	if len(request.Values) != 1 || !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return domain.ManagementMutationPreview{}, errors.New("quotaUsd is invalid")
	}
	return domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: "更新用户额度", Revision: form.Revision, Changed: value != 10,
		ChangedFields: []string{"quotaUsd"}, Before: form.Values, After: map[string]any{"quotaUsd": value},
		Impact: map[string]any{"approvalRequired": true, "tenants": 1}, Warnings: append([]string(nil), form.Warnings...),
	}, nil
}

func (c *tenantHTTPConnector) ExecuteResourceMutation(
	ctx context.Context,
	target connectors.Target,
	credential connectors.Credential,
	actionContext connectors.ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (connectors.ResourceMutationResponse, error) {
	preview, err := c.PreviewResourceMutation(ctx, target, credential, actionContext, resource, formID, request)
	if err != nil {
		return connectors.ResourceMutationResponse{}, err
	}
	if !preview.Changed {
		return connectors.ResourceMutationResponse{HTTPStatus: http.StatusOK}, nil
	}
	c.executeCalls++
	return connectors.ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: true}, nil
}

func TestTenantOperationsAndBudgetHTTPContract(t *testing.T) {
	handler, resource, _ := tenantHTTPTestFixture(t)

	budgetBody := bytes.NewBufferString(`{"amountMicrounits":10000000,"currency":"usd","period":"monthly","warningPercent":80,"expectedRevision":0}`)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPut, "/api/v1/tenant-budgets/"+resource.ID, budgetBody))
	if response.Code != http.StatusOK {
		t.Fatalf("create budget status=%d body=%s", response.Code, response.Body.String())
	}
	var budgetPayload struct {
		Data domain.TenantBudget `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &budgetPayload); err != nil {
		t.Fatal(err)
	}
	if budgetPayload.Data.Revision != 1 || budgetPayload.Data.Currency != "USD" || budgetPayload.Data.TenantExternalID != "42" {
		t.Fatalf("unexpected budget: %+v", budgetPayload.Data)
	}

	from := url.QueryEscape(time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339))
	to := url.QueryEscape(time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/tenant-operations?from="+from+"&to="+to+"&query=Tenant", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("tenant operations status=%d body=%s", response.Code, response.Body.String())
	}
	var reportPayload struct {
		Data domain.TenantOperationsReport `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &reportPayload); err != nil {
		t.Fatal(err)
	}
	if reportPayload.Data.Summary.Tenants != 1 || reportPayload.Data.Summary.Revenue.Microunits != 8_000_000 ||
		reportPayload.Data.Summary.Cost.Microunits != 5_000_000 || reportPayload.Data.Summary.GrossMargin.Microunits != 3_000_000 ||
		len(reportPayload.Data.Catalog) != 1 || reportPayload.Data.Tenants[0].Budget == nil {
		t.Fatalf("unexpected tenant operations report: %+v", reportPayload.Data)
	}

	staleBody := bytes.NewBufferString(`{"amountMicrounits":12000000,"currency":"USD","period":"monthly","warningPercent":75,"expectedRevision":0}`)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPut, "/api/v1/tenant-budgets/"+resource.ID, staleBody))
	if response.Code != http.StatusConflict {
		t.Fatalf("stale budget status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestManagementApprovalHTTPContract(t *testing.T) {
	handler, resource, connector := tenantHTTPTestFixture(t)
	mutationBody := `{"expectedRevision":"tenant-revision-1","values":{"quotaUsd":25}}`

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPatch, "/api/v1/resources/"+resource.ID+"/forms/user-quota", bytes.NewBufferString(mutationBody)))
	if response.Code != http.StatusConflict || connector.executeCalls != 0 {
		t.Fatalf("approval-required form bypass status=%d calls=%d body=%s", response.Code, connector.executeCalls, response.Body.String())
	}

	create := func() domain.ManagementApproval {
		response := httptest.NewRecorder()
		body := `{"resourceId":"` + resource.ID + `","formId":"user-quota","expectedRevision":"tenant-revision-1","values":{"quotaUsd":25}}`
		handler.ServeHTTP(response, localRequest(http.MethodPost, "/api/v1/management/approvals", bytes.NewBufferString(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("create approval status=%d body=%s", response.Code, response.Body.String())
		}
		var payload struct {
			Data domain.ManagementApproval `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.Data
	}

	first := create()
	if first.Status != domain.ManagementApprovalPending || len(first.Timeline) != 1 {
		t.Fatalf("unexpected created approval: %+v", first)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/management/approvals?status=pending&limit=10", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list approvals status=%d body=%s", response.Code, response.Body.String())
	}
	var listPayload struct {
		Data []domain.ManagementApproval `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &listPayload); err != nil || len(listPayload.Data) != 1 || listPayload.Data[0].ID != first.ID {
		t.Fatalf("unexpected approval list: %+v err=%v", listPayload.Data, err)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/management/approvals/"+first.ID, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("get approval status=%d body=%s", response.Code, response.Body.String())
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPost, "/api/v1/management/approvals/"+first.ID+"/reject", nil))
	if response.Code != http.StatusOK || connector.executeCalls != 0 {
		t.Fatalf("reject approval status=%d calls=%d body=%s", response.Code, connector.executeCalls, response.Body.String())
	}

	second := create()
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPost, "/api/v1/management/approvals/"+second.ID+"/approve", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", response.Code, response.Body.String())
	}
	var approvedPayload struct {
		Data domain.ManagementApproval `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &approvedPayload); err != nil {
		t.Fatal(err)
	}
	if approvedPayload.Data.Status != domain.ManagementApprovalSucceeded || len(approvedPayload.Data.Timeline) != 4 || connector.executeCalls != 1 {
		t.Fatalf("unexpected approved result: %+v calls=%d", approvedPayload.Data, connector.executeCalls)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, localRequest(http.MethodPost, "/api/v1/management/approvals/"+second.ID+"/approve", nil))
	if response.Code != http.StatusConflict || connector.executeCalls != 1 {
		t.Fatalf("terminal approval executed twice: status=%d calls=%d body=%s", response.Code, connector.executeCalls, response.Body.String())
	}
}

func tenantHTTPTestFixture(t *testing.T) (http.Handler, domain.ExternalResource, *tenantHTTPConnector) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x74}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	connector := &tenantHTTPConnector{}
	dataStore := store.NewMemory()
	service := application.NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Tenant HTTP instance", BaseURL: "https://tenant-http.example.test",
		Credential: connectors.Credential{"access_token": "tenant-http-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "tenant-http", 8, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	resourcesCompleted, usageCompleted := false, false
	for _, job := range jobs {
		switch job.Stream {
		case domain.CollectionStreamResources:
			err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
				Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
				Resources: &domain.ResourceCollection{
					Kinds: []string{domain.TenantResourceUser}, CollectedAt: now,
					Resources: []domain.ExternalResource{{
						Kind: domain.TenantResourceUser, ExternalID: "42", DisplayName: "Tenant Alpha", Status: "active",
						Attributes: map[string]any{"balanceMicrounits": int64(12_000_000), "currency": "USD", "requestCount": int64(100)},
					}},
				},
			})
			resourcesCompleted = err == nil
		case domain.CollectionStreamUsage:
			err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
				Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
				Usage: &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{{
					MeasurementLayer: domain.MeasurementEdge, SourceStream: "tenant_margin_window", SourceKey: "tenant-http-window",
					BucketStart: now.Add(-24 * time.Hour), BucketEnd: now, TenantKey: "42", CredentialKey: "7",
					Requests: 100, Errors: 5, ChargeMicrounits: 8_000_000, CostMicrounits: 5_000_000, Currency: "USD",
					AvailableMetrics:  []string{"requests", "errors", "charge_microunits", "cost_microunits"},
					SourceNativeUnits: map[string]any{}, QualityFlags: map[string]any{}, Dimensions: map[string]any{},
				}}},
			})
			usageCompleted = err == nil
		default:
			err = dataStore.ReleaseCollectionJobs(context.Background(), []domain.CollectionJob{job})
		}
		if err != nil {
			t.Fatalf("complete %s fixture: %v", job.Stream, err)
		}
	}
	if !resourcesCompleted || !usageCompleted {
		t.Fatalf("tenant fixture streams missing: resources=%v usage=%v jobs=%+v", resourcesCompleted, usageCompleted, jobs)
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Kind: domain.TenantResourceUser, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("tenant fixture resource: %+v err=%v", page, err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := authenticatedHTTPTestHandler(t, service, NewHandler(service, nil, "", logger))
	return handler, page.Items[0], connector
}
