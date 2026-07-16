package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
)

func TestAlertAndNotificationAPILifecycle(t *testing.T) {
	handler, service, dataStore := testHandlerWithService(t)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "HTTP alert", BaseURL: "https://http-alert.example.test",
		Credential: connectors.Credential{"access_token": "alert-api-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := dataStore.SaveProbeResult(context.Background(), domain.ProbeRecord{
		InstanceID: instance.ID, ExpectedConfigRevision: instance.ConfigRevision,
		Probe: domain.ProbeResult{Status: domain.HealthDown, Message: "down", CheckedAt: now},
	}); err != nil {
		t.Fatal(err)
	}

	request := localRequest(http.MethodPost, "/api/v1/alerts/evaluate", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("evaluate alerts: %d %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/alerts/incidents?status=active", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var incidentPayload struct {
		Data domain.AlertIncidentPage `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &incidentPayload) != nil || len(incidentPayload.Data.Items) != 1 {
		t.Fatalf("list alert incidents: %d %s", response.Code, response.Body.String())
	}
	incident := incidentPayload.Data.Items[0]
	request = localRequest(http.MethodPost, "/api/v1/alerts/incidents/"+incident.ID+"/acknowledge", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"status":"acknowledged"`)) {
		t.Fatalf("acknowledge incident: %d %s", response.Code, response.Body.String())
	}

	channelBody := bytes.NewBufferString(`{"name":"Private webhook","type":"webhook","config":{"url":"https://hooks.example.test/private-path","secret":"must-not-leak"}}`)
	request = localRequest(http.MethodPost, "/api/v1/notifications/channels", channelBody)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated || bytes.Contains(response.Body.Bytes(), []byte("must-not-leak")) || bytes.Contains(response.Body.Bytes(), []byte("private-path")) {
		t.Fatalf("notification response leaked config: %d %s", response.Code, response.Body.String())
	}
	if !bytes.Contains(response.Body.Bytes(), []byte(`"configured":true`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"target":"hooks.example.test"`)) {
		t.Fatalf("unexpected notification response: %s", response.Body.String())
	}
}
