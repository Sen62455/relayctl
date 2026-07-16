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

type httpFormConnector struct{}

func (httpFormConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (httpFormConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (httpFormConnector) ResourceForms(connectors.ResourceActionContext, domain.ExternalResource) []domain.ResourceFormDefinition {
	return []domain.ResourceFormDefinition{{ID: "routing", Label: "路由配置", Tone: "warning"}}
}

func (httpFormConnector) GetResourceForm(context.Context, connectors.Target, connectors.Credential, connectors.ResourceActionContext, domain.ExternalResource, string) (domain.ManagementForm, error) {
	return domain.ManagementForm{
		ID: "routing", Label: "路由配置", Revision: "revision-1",
		Fields: []domain.ManagementFormField{{ID: "weight", Label: "权重", Type: "number"}},
		Values: map[string]any{"weight": float64(10)}, Warnings: []string{},
	}, nil
}

func (httpFormConnector) PreviewResourceMutation(_ context.Context, _ connectors.Target, _ connectors.Credential, _ connectors.ResourceActionContext, _ domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (domain.ManagementMutationPreview, error) {
	return domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: "更新路由", Revision: request.ExpectedRevision, Changed: true,
		ChangedFields: []string{"weight"}, Before: map[string]any{"weight": float64(10)}, After: request.Values,
		Impact: map[string]any{"routes": 1}, Warnings: []string{},
	}, nil
}

func (httpFormConnector) ExecuteResourceMutation(context.Context, connectors.Target, connectors.Credential, connectors.ResourceActionContext, domain.ExternalResource, string, domain.ResourceMutationRequest) (connectors.ResourceMutationResponse, error) {
	return connectors.ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: true, OneTimeSecret: "one-time-value"}, nil
}

func TestResourceMutationHTTPContract(t *testing.T) {
	handler, resource := formTestHandler(t)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, localRequest(http.MethodGet, "/api/v1/resources/"+resource.ID+"/forms/routing", nil))
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get form status=%d: %s", getResponse.Code, getResponse.Body.String())
	}
	var formEnvelope struct {
		Data domain.ManagementForm `json:"data"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &formEnvelope); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"expectedRevision": formEnvelope.Data.Revision,
		"values":           map[string]any{"weight": 20},
	})
	previewResponse := httptest.NewRecorder()
	handler.ServeHTTP(previewResponse, localRequest(http.MethodPost, "/api/v1/resources/"+resource.ID+"/forms/routing/preview", bytes.NewReader(body)))
	if previewResponse.Code != http.StatusOK {
		t.Fatalf("preview status=%d: %s", previewResponse.Code, previewResponse.Body.String())
	}
	executeResponse := httptest.NewRecorder()
	handler.ServeHTTP(executeResponse, localRequest(http.MethodPatch, "/api/v1/resources/"+resource.ID+"/forms/routing", bytes.NewReader(body)))
	if executeResponse.Code != http.StatusOK {
		t.Fatalf("execute status=%d: %s", executeResponse.Code, executeResponse.Body.String())
	}
	var executionEnvelope struct {
		Data application.ResourceMutationExecution `json:"data"`
	}
	if err := json.Unmarshal(executeResponse.Body.Bytes(), &executionEnvelope); err != nil {
		t.Fatal(err)
	}
	if executionEnvelope.Data.OneTimeSecret != "one-time-value" || executionEnvelope.Data.Operation.Status != domain.ManagementOperationSucceeded {
		t.Fatalf("unexpected execution: %#v", executionEnvelope.Data)
	}
}

func formTestHandler(t *testing.T) (http.Handler, domain.ExternalResource) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x75}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := application.NewService(dataStore, box, connectors.NewRegistry(httpFormConnector{}), false)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "HTTP form", BaseURL: "https://form.example.test",
		Credential: connectors.Credential{"access_token": "secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "http-form", 3, time.Minute)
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
				Kind: "channel", ExternalID: "9", DisplayName: "HTTP form channel", Status: "enabled", Attributes: map[string]any{},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("form test setup failed: %#v err=%v", page, err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return authenticatedHTTPTestHandler(t, service, NewHandler(service, nil, "", logger)), page.Items[0]
}
