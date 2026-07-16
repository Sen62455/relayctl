package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
)

func TestTopologyAPIRelationLifecycleAndRangeValidation(t *testing.T) {
	handler, service, _ := testHandlerWithService(t)
	edge, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Topology edge", BaseURL: "https://topology-edge.example.test",
		Credential: connectors.Credential{"access_token": "edge-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformCLIProxyAPI, Name: "Topology upstream", BaseURL: "https://topology-upstream.example.test",
		Credential: connectors.Credential{"management_key": "upstream-secret"},
	})
	if err != nil {
		t.Fatal(err)
	}

	createBody, _ := json.Marshal(map[string]any{
		"type": "routes_to", "sourceInstanceId": edge.ID, "targetInstanceId": upstream.ID,
		"trafficSharePercent": 75, "notes": "primary route",
	})
	request := localJSONRequest(http.MethodPost, "/api/v1/topology/relations", createBody)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("unexpected create response %d: %s", response.Code, response.Body.String())
	}
	var created struct {
		Data domain.TopologyRelation `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Data.ID == "" || created.Data.TrafficSharePercent != 75 {
		t.Fatalf("unexpected created relation: %+v err=%v", created.Data, err)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/topology?from=2026-07-01&to=2026-07-31", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var report struct {
		Data domain.TopologyReport `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &report) != nil {
		t.Fatalf("unexpected report response %d: %s", response.Code, response.Body.String())
	}
	if len(report.Data.Relations) != 1 || len(report.Data.Chains) != 1 || report.Data.Summary.ConfiguredRoutes != 1 {
		t.Fatalf("unexpected topology report: %+v", report.Data)
	}

	updateBody := []byte(`{"enabled":false,"trafficSharePercent":60,"notes":"standby route"}`)
	request = localJSONRequest(http.MethodPatch, "/api/v1/topology/relations/"+created.Data.ID, updateBody)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"enabled":false`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"trafficSharePercent":60`)) {
		t.Fatalf("unexpected update response %d: %s", response.Code, response.Body.String())
	}

	request = localRequest(http.MethodDelete, "/api/v1/topology/relations/"+created.Data.ID, nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("unexpected delete response %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/topology?from=2026-07-31&to=2026-07-01", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid range 400, got %d: %s", response.Code, response.Body.String())
	}
}

func localJSONRequest(method, target string, body []byte) *http.Request {
	request := localRequest(method, target, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return request
}
