package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type httpGovernanceConnector struct {
	httpFormConnector
	calls int
}

func (c *httpGovernanceConnector) ExecuteResourceMutation(context.Context, connectors.Target, connectors.Credential, connectors.ResourceActionContext, domain.ExternalResource, string, domain.ResourceMutationRequest) (connectors.ResourceMutationResponse, error) {
	c.calls++
	return connectors.ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: true}, nil
}

func TestGovernanceHTTPSubmissionAndApprovalAreSeparateSteps(t *testing.T) {
	handler, dataStore, resource, connector := governanceHTTPTestHandler(t)
	now := time.Now().UTC()
	suggestion, err := dataStore.UpsertAutomationSuggestion(context.Background(), domain.AutomationSuggestion{
		ID: "00000000-0000-4000-9000-000000007501", SourceType: "config_drift", SourceID: "drift-http-1",
		InstanceID: resource.InstanceID, ResourceID: resource.ID, ActionType: "resource_form", FormID: "routing",
		Title: "Repair route", Reason: "weight differs", ProposedValues: map[string]any{"weight": float64(20)},
		Confidence: "exact", Status: domain.GovernanceSuggestionSuggested, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	submitBody, _ := json.Marshal(map[string]any{"autoRollback": true})
	submitResponse := httptest.NewRecorder()
	handler.ServeHTTP(submitResponse, localRequest(http.MethodPost,
		"/api/v1/governance/suggestions/"+suggestion.ID+"/submit", bytes.NewReader(submitBody)))
	if submitResponse.Code != http.StatusCreated {
		t.Fatalf("submit status=%d: %s", submitResponse.Code, submitResponse.Body.String())
	}
	var submitted struct {
		Data domain.GovernanceChange `json:"data"`
	}
	if err := json.Unmarshal(submitResponse.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}
	if submitted.Data.Status != domain.GovernanceChangePendingApproval || connector.calls != 0 {
		t.Fatalf("submission executed upstream: change=%+v calls=%d", submitted.Data, connector.calls)
	}

	approveResponse := httptest.NewRecorder()
	handler.ServeHTTP(approveResponse, localRequest(http.MethodPost,
		"/api/v1/governance/changes/"+submitted.Data.ID+"/approve", nil))
	if approveResponse.Code != http.StatusOK {
		t.Fatalf("approve status=%d: %s", approveResponse.Code, approveResponse.Body.String())
	}
	var approved struct {
		Data domain.GovernanceChange `json:"data"`
	}
	if err := json.Unmarshal(approveResponse.Body.Bytes(), &approved); err != nil {
		t.Fatal(err)
	}
	if approved.Data.Status != domain.GovernanceChangeApproved || connector.calls != 0 {
		t.Fatalf("approval bypassed governance worker: change=%+v calls=%d", approved.Data, connector.calls)
	}

	duplicateResponse := httptest.NewRecorder()
	handler.ServeHTTP(duplicateResponse, localRequest(http.MethodPost,
		"/api/v1/governance/changes/"+submitted.Data.ID+"/approve", nil))
	if duplicateResponse.Code != http.StatusConflict || connector.calls != 0 {
		t.Fatalf("duplicate approval status=%d calls=%d: %s", duplicateResponse.Code, connector.calls, duplicateResponse.Body.String())
	}

	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, localRequest(http.MethodGet,
		"/api/v1/governance/changes/"+submitted.Data.ID, nil))
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get change status=%d: %s", getResponse.Code, getResponse.Body.String())
	}
	var current struct {
		Data domain.GovernanceChange `json:"data"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	if current.Data.Status != domain.GovernanceChangeApproved || len(current.Data.Timeline) != 2 {
		t.Fatalf("unexpected governance timeline: %+v", current.Data)
	}
}

func TestGovernanceHTTPTemplateCaptureAndDriftContract(t *testing.T) {
	handler, _, resource, _ := governanceHTTPTestHandler(t)
	captureResponse := httptest.NewRecorder()
	handler.ServeHTTP(captureResponse, localRequest(http.MethodPost,
		"/api/v1/governance/snapshots/capture", bytes.NewReader([]byte(`{"instanceId":"`+resource.InstanceID+`"}`))))
	if captureResponse.Code != http.StatusCreated {
		t.Fatalf("capture status=%d: %s", captureResponse.Code, captureResponse.Body.String())
	}
	templateBody, _ := json.Marshal(map[string]any{
		"name": "HTTP standard weight", "platform": domain.PlatformNewAPI, "instanceId": resource.InstanceID,
		"resourceKind": "channel", "formId": "channel-routing", "desiredValues": map[string]any{"weight": 20},
		"severity": domain.AlertSeverityCritical,
	})
	templateResponse := httptest.NewRecorder()
	handler.ServeHTTP(templateResponse, localRequest(http.MethodPost,
		"/api/v1/governance/templates", bytes.NewReader(templateBody)))
	if templateResponse.Code != http.StatusCreated {
		t.Fatalf("template status=%d: %s", templateResponse.Code, templateResponse.Body.String())
	}

	overviewResponse := httptest.NewRecorder()
	handler.ServeHTTP(overviewResponse, localRequest(http.MethodGet, "/api/v1/governance/overview", nil))
	if overviewResponse.Code != http.StatusOK {
		t.Fatalf("overview status=%d: %s", overviewResponse.Code, overviewResponse.Body.String())
	}
	var overview struct {
		Data domain.GovernanceOverview `json:"data"`
	}
	if err := json.Unmarshal(overviewResponse.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if overview.Data.Summary.OpenDrifts != 1 || overview.Data.Summary.CriticalDrifts != 1 ||
		len(overview.Data.Snapshots) != 1 || len(overview.Data.Suggestions) != 1 {
		t.Fatalf("unexpected governance overview: %+v", overview.Data)
	}
}

func governanceHTTPTestHandler(t *testing.T) (http.Handler, *store.Memory, domain.ExternalResource, *httpGovernanceConnector) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x79}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	connector := &httpGovernanceConnector{}
	service := application.NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Governance HTTP", BaseURL: "https://governance-http.example.test",
		Credential: connectors.Credential{"access_token": "test-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "governance-http", 3, time.Minute)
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
				Kind: "channel", ExternalID: "75", DisplayName: "Governance HTTP channel", Status: "enabled",
				Attributes: map[string]any{"weight": 10, "priority": 0, "models": []string{"gpt-4.1"}, "groups": []string{"default"}},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("governance HTTP setup failed: %+v err=%v", page, err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := authenticatedHTTPTestHandler(t, service, NewHandler(service, nil, "", logger))
	return handler, dataStore, page.Items[0], connector
}
