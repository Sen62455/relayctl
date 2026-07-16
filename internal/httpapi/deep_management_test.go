package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestManagementPreviewAndTaskHTTPContract(t *testing.T) {
	handler, resource := managementTestHandler(t, &httpManagementConnector{})
	previewBody, _ := json.Marshal(map[string]any{
		"action": "enable", "resourceIds": []string{resource.ID},
	})
	previewRequest := localRequest(http.MethodPost, "/api/v1/management/previews", bytes.NewReader(previewBody))
	previewResponse := httptest.NewRecorder()
	handler.ServeHTTP(previewResponse, previewRequest)
	if previewResponse.Code != http.StatusOK {
		t.Fatalf("preview status = %d: %s", previewResponse.Code, previewResponse.Body.String())
	}
	var previewEnvelope struct {
		Data domain.ManagementPreview `json:"data"`
	}
	if err := json.Unmarshal(previewResponse.Body.Bytes(), &previewEnvelope); err != nil {
		t.Fatal(err)
	}
	if previewEnvelope.Data.Eligible != 1 || previewEnvelope.Data.Blocked != 0 {
		t.Fatalf("unexpected preview: %#v", previewEnvelope.Data)
	}

	createBody, _ := json.Marshal(map[string]any{
		"action": "enable", "resourceIds": []string{resource.ID}, "concurrencyLimit": 1, "confirmed": true,
	})
	createRequest := localRequest(http.MethodPost, "/api/v1/management/tasks", bytes.NewReader(createBody))
	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusAccepted {
		t.Fatalf("create status = %d: %s", createResponse.Code, createResponse.Body.String())
	}
	var taskEnvelope struct {
		Data domain.ManagementTask `json:"data"`
	}
	if err := json.Unmarshal(createResponse.Body.Bytes(), &taskEnvelope); err != nil {
		t.Fatal(err)
	}
	if taskEnvelope.Data.Status != domain.ManagementTaskQueued || taskEnvelope.Data.Summary.Total != 1 {
		t.Fatalf("unexpected task: %#v", taskEnvelope.Data)
	}

	getRequest := localRequest(http.MethodGet, "/api/v1/management/tasks/"+taskEnvelope.Data.ID, nil)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, getRequest)
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get status = %d: %s", getResponse.Code, getResponse.Body.String())
	}
}
