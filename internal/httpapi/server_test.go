package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/application"
	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type httpManagementConnector struct {
	calls int
	err   error
}

func (c *httpManagementConnector) Kind() domain.PlatformKind { return domain.PlatformNewAPI }

func (c *httpManagementConnector) Probe(context.Context, connectors.Target, connectors.Credential) (domain.ProbeResult, error) {
	return domain.ProbeResult{Status: domain.HealthHealthy}, nil
}

func (c *httpManagementConnector) ResourceActions(connectors.ResourceActionContext, domain.ExternalResource) []domain.ResourceAction {
	return []domain.ResourceAction{{ID: "enable", Label: "启用渠道", Confirmation: "确认启用", Tone: "default"}}
}

func (c *httpManagementConnector) ExecuteResourceAction(
	_ context.Context,
	_ connectors.Target,
	credential connectors.Credential,
	_ connectors.ResourceActionContext,
	_ domain.ExternalResource,
	_ string,
) (connectors.ResourceActionResponse, error) {
	c.calls++
	if credential["access_token"] != "http-action-secret" {
		return connectors.ResourceActionResponse{}, errors.New("credential mismatch")
	}
	changed := true
	return connectors.ResourceActionResponse{
		HTTPStatus: http.StatusOK,
		Result:     domain.ManagementActionResult{Changed: &changed},
	}, c.err
}

func TestHealthReportsActualStore(t *testing.T) {
	handler := testHandler(t, nil)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/healthz", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.Code)
	}
	var payload struct {
		Status string `json:"status"`
		Store  string `json:"store"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "ok" || payload.Store != "memory" {
		t.Fatalf("unexpected health payload: %#v", payload)
	}
}

func TestWriteRequestRequiresLoopbackHostAndOrigin(t *testing.T) {
	handler := securityTestHandler(t, []string{
		"http://127.0.0.1:5173",
		"https://localhost:5173",
		"http://[::1]:5173",
	}, "")
	tests := []struct {
		name       string
		method     string
		target     string
		host       string
		origin     string
		fetchSite  string
		wantStatus int
	}{
		{name: "IPv4 without Origin", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", wantStatus: http.StatusNotFound},
		{name: "IPv4 without port", method: http.MethodPut, target: "/api/v1/not-found", host: "127.0.0.1", wantStatus: http.StatusNotFound},
		{name: "IPv4 loopback range", method: http.MethodPost, target: "/api/v1/not-found", host: "127.23.4.5:8080", origin: "http://127.0.0.1:5173", wantStatus: http.StatusNotFound},
		{name: "localhost Origin", method: http.MethodPatch, target: "/api/v1/not-found", host: "localhost:8080", origin: "https://localhost:5173", wantStatus: http.StatusNotFound},
		{name: "IPv6 Origin", method: http.MethodDelete, target: "/api/v1/not-found", host: "[::1]:8080", origin: "http://[::1]:5173", wantStatus: http.StatusNotFound},
		{name: "rebound Host", method: http.MethodPost, target: "/api/v1/not-found", host: "relayctl.attacker.test", wantStatus: http.StatusForbidden},
		{name: "lookalike localhost Host", method: http.MethodPost, target: "/api/v1/not-found", host: "localhost.attacker.test:8080", origin: "http://localhost:5173", wantStatus: http.StatusForbidden},
		{name: "remote Origin", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", origin: "https://attacker.test", wantStatus: http.StatusForbidden},
		{name: "unlisted loopback Origin", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", origin: "http://localhost:9999", wantStatus: http.StatusForbidden},
		{name: "opaque Origin", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", origin: "null", wantStatus: http.StatusForbidden},
		{name: "Origin with path", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", origin: "http://localhost:5173/attack", wantStatus: http.StatusForbidden},
		{name: "cross-site browser request", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", fetchSite: "cross-site", wantStatus: http.StatusForbidden},
		{name: "same-origin browser request", method: http.MethodPost, target: "/api/v1/not-found", host: "127.0.0.1:8080", origin: "http://127.0.0.1:5173", fetchSite: "same-origin", wantStatus: http.StatusNotFound},
		{name: "empty Host", method: http.MethodPost, target: "/api/v1/not-found", host: "", wantStatus: http.StatusForbidden},
		{name: "custom unsafe method", method: "PURGE", target: "/api/v1/not-found", host: "localhost:8080", wantStatus: http.StatusNotFound},
		{name: "GET is exempt", method: http.MethodGet, target: "/api/v1/system/healthz", host: "relayctl.attacker.test", origin: "https://attacker.test", wantStatus: http.StatusOK},
		{name: "HEAD is exempt", method: http.MethodHead, target: "/api/v1/system/healthz", host: "relayctl.attacker.test", origin: "https://attacker.test", wantStatus: http.StatusOK},
		{name: "OPTIONS is exempt", method: http.MethodOptions, target: "/api/v1/instances", host: "relayctl.attacker.test", origin: "https://attacker.test", wantStatus: http.StatusNoContent},
		{name: "other API prefix is unaffected", method: http.MethodPost, target: "/api/v10/not-found", host: "relayctl.attacker.test", origin: "https://attacker.test", wantStatus: http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, nil)
			request.Host = test.host
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			if test.fetchSite != "" {
				request.Header.Set("Sec-Fetch-Site", test.fetchSite)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("expected %d, got %d: %s", test.wantStatus, response.Code, response.Body.String())
			}
			if (test.host != "" && strings.Contains(response.Body.String(), test.host)) || (test.origin != "" && strings.Contains(response.Body.String(), test.origin)) {
				t.Fatalf("security response reflected request authority: %s", response.Body.String())
			}
		})
	}

	duplicateOrigin := httptest.NewRequest(http.MethodPost, "/api/v1/not-found", nil)
	duplicateOrigin.Host = "127.0.0.1:8080"
	duplicateOrigin.Header.Add("Origin", "http://127.0.0.1:5173")
	duplicateOrigin.Header.Add("Origin", "http://127.0.0.1:5173")
	duplicateOriginResponse := httptest.NewRecorder()
	handler.ServeHTTP(duplicateOriginResponse, duplicateOrigin)
	if duplicateOriginResponse.Code != http.StatusForbidden {
		t.Fatalf("duplicate Origin was accepted: %d %s", duplicateOriginResponse.Code, duplicateOriginResponse.Body.String())
	}
}

func TestWriteRequestOptionalOperatorToken(t *testing.T) {
	const token = "test-operator-token-32-bytes-long"
	allowedOrigin := "http://127.0.0.1:5173"
	handler := securityTestHandler(t, []string{allowedOrigin}, token)

	tests := []struct {
		name          string
		method        string
		target        string
		tokenValues   []string
		authorization string
		wantStatus    int
	}{
		{name: "missing token", method: http.MethodPost, target: "/api/v1/not-found", wantStatus: http.StatusUnauthorized},
		{name: "wrong token", method: http.MethodPost, target: "/api/v1/not-found", tokenValues: []string{"wrong-operator-token-32-bytes-long"}, wantStatus: http.StatusUnauthorized},
		{name: "duplicate token", method: http.MethodPost, target: "/api/v1/not-found", tokenValues: []string{token, token}, wantStatus: http.StatusUnauthorized},
		{name: "Bearer is not accepted", method: http.MethodPost, target: "/api/v1/not-found", authorization: "Bearer " + token, wantStatus: http.StatusUnauthorized},
		{name: "custom token header", method: http.MethodPost, target: "/api/v1/not-found", tokenValues: []string{token}, wantStatus: http.StatusNotFound},
		{name: "GET does not need token", method: http.MethodGet, target: "/api/v1/system/healthz", wantStatus: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.target, nil)
			request.Host = "127.0.0.1:8080"
			request.Header.Set("Origin", allowedOrigin)
			for _, value := range test.tokenValues {
				request.Header.Add(operatorTokenHeader, value)
			}
			if test.authorization != "" {
				request.Header.Set("Authorization", test.authorization)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("expected %d, got %d: %s", test.wantStatus, response.Code, response.Body.String())
			}
			if strings.Contains(response.Body.String(), token) || strings.Contains(response.Body.String(), "wrong-operator-token") {
				t.Fatalf("security response leaked an operator token: %s", response.Body.String())
			}
		})
	}

	preflight := httptest.NewRequest(http.MethodOptions, "/api/v1/instances", nil)
	preflight.Host = "127.0.0.1:8080"
	preflight.Header.Set("Origin", allowedOrigin)
	preflightResponse := httptest.NewRecorder()
	handler.ServeHTTP(preflightResponse, preflight)
	if preflightResponse.Code != http.StatusNoContent || !strings.Contains(preflightResponse.Header().Get("Access-Control-Allow-Headers"), operatorTokenHeader) {
		t.Fatalf("operator header is not available to loopback CORS clients: %d %#v", preflightResponse.Code, preflightResponse.Header())
	}
}

func TestResourceActionEndpointUsesClosedContractAndSafeErrors(t *testing.T) {
	connector := &httpManagementConnector{}
	handler, resource := managementTestHandler(t, connector)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/resources/"+resource.ID, nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"id":"enable"`)) {
		t.Fatalf("detail did not expose management action: %d %s", response.Code, response.Body.String())
	}

	request = localRequest(http.MethodPost, "/api/v1/resources/"+resource.ID+"/actions/enable", strings.NewReader(`{}`))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || connector.calls != 0 {
		t.Fatalf("non-empty action body was accepted: %d calls=%d body=%s", response.Code, connector.calls, response.Body.String())
	}

	request = localRequest(http.MethodPost, "/api/v1/resources/"+resource.ID+"/actions/enable", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || connector.calls != 1 || !bytes.Contains(response.Body.Bytes(), []byte(`"status":"succeeded"`)) {
		t.Fatalf("management action failed: %d calls=%d body=%s", response.Code, connector.calls, response.Body.String())
	}
	if bytes.Contains(response.Body.Bytes(), []byte("http-action-secret")) {
		t.Fatalf("management action response leaked credential: %s", response.Body.String())
	}

	connector.err = &connectors.RemoteError{StatusCode: http.StatusNotFound, Message: "remote-secret-must-not-leak"}
	request = localRequest(http.MethodPost, "/api/v1/resources/"+resource.ID+"/actions/enable", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !bytes.Contains(response.Body.Bytes(), []byte(`"code":"upstream_action_not_supported"`)) || bytes.Contains(response.Body.Bytes(), []byte("remote-secret")) {
		t.Fatalf("unexpected safe upstream error: %d %s", response.Code, response.Body.String())
	}
}

func TestReadyReturnsUnavailableWithoutLeakingError(t *testing.T) {
	handler := testHandler(t, func(context.Context) error {
		return errors.New("postgres://user:secret@host/database")
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/readyz", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", response.Code)
	}
	if bytes.Contains(response.Body.Bytes(), []byte("secret")) {
		t.Fatalf("readiness response leaked internal error: %s", response.Body.String())
	}
}

func TestReadyIgnoresCanceledClientRequest(t *testing.T) {
	var logs bytes.Buffer
	handler := readyTestHandler(t, slog.New(slog.NewTextHandler(&logs, nil)), func(ctx context.Context) error {
		<-ctx.Done()
		return errors.Join(errors.New("wrapped readiness cancellation"), ctx.Err())
	})
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/readyz", nil).WithContext(ctx)
	cancel()
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Body.Len() != 0 {
		t.Fatalf("expected canceled request to have no response body, got %s", response.Body.String())
	}
	if strings.Contains(logs.String(), "readiness check failed") {
		t.Fatalf("expected canceled client request not to be logged as a readiness failure: %s", logs.String())
	}
}

func TestReadyReportsInternalCancellationAndDeadline(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{name: "internal cancellation", err: errors.Join(errors.New("internal readiness failure"), context.Canceled)},
		{name: "internal deadline", err: errors.Join(errors.New("internal readiness failure"), context.DeadlineExceeded)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := readyTestHandler(t, slog.New(slog.NewTextHandler(&logs, nil)), func(context.Context) error {
				return test.err
			})
			request := httptest.NewRequest(http.MethodGet, "/api/v1/system/readyz", nil)
			response := httptest.NewRecorder()

			handler.ServeHTTP(response, request)

			if response.Code != http.StatusServiceUnavailable {
				t.Fatalf("expected 503, got %d", response.Code)
			}
			if !strings.Contains(logs.String(), "readiness check failed") {
				t.Fatalf("expected internal readiness failure to be logged, got %s", logs.String())
			}
		})
	}
}

func TestResourcesFiltersUsageValidationAndSync(t *testing.T) {
	handler, service, dataStore := testHandlerWithService(t)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind:       domain.PlatformSub2API,
		Name:       "Sub2API test",
		BaseURL:    "https://sub2api.example.test",
		Credential: connectors.Credential{"api_key": "http-secret-must-not-leak"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "http-test", 4, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		switch job.Stream {
		case domain.CollectionStreamResources:
			err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
				Job: job, Worker: job.LeaseOwner, FinishedAt: time.Now().UTC(),
				Resources: &domain.ResourceCollection{
					Kind: "account", CollectedAt: time.Now().UTC(),
					Resources: []domain.ExternalResource{
						{Kind: "account", ExternalID: "1", DisplayName: "Active account", Status: "active", Attributes: map[string]any{}},
						{Kind: "account", ExternalID: "2", DisplayName: "Disabled account", Status: "disabled", Attributes: map[string]any{}},
					},
				},
			})
		case domain.CollectionStreamUsage:
			err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
				Job: job, Worker: job.LeaseOwner, FinishedAt: time.Now().UTC(),
				Usage: &domain.UsageCollection{CollectedAt: time.Now().UTC(), Buckets: []domain.UsageBucket{}},
			})
		case domain.CollectionStreamRequests:
			err = dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
				Job: job, Worker: job.LeaseOwner, FinishedAt: time.Now().UTC(),
				Requests: &domain.RequestCollection{CollectedAt: time.Now().UTC(), Cursor: json.RawMessage(`{}`)},
			})
		default:
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/resources?instanceId="+instance.ID+"&kind=account&status=active&limit=1", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte("Active account")) || bytes.Contains(response.Body.Bytes(), []byte("Disabled account")) {
		t.Fatalf("unexpected resource response %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/resources?instanceId="+instance.ID+"&q=account&sort=attention&direction=desc&limit=1", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var resourcePayload struct {
		Data domain.ResourcePage `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &resourcePayload) != nil {
		t.Fatalf("unexpected enriched resource response %d: %s", response.Code, response.Body.String())
	}
	if resourcePayload.Data.Summary.Total != 2 || resourcePayload.Data.Summary.Available != 1 || resourcePayload.Data.Summary.Unavailable != 1 || resourcePayload.Data.Summary.Attention != 1 {
		t.Fatalf("unexpected resource summary: %+v", resourcePayload.Data.Summary)
	}
	if len(resourcePayload.Data.Items) != 1 || !resourcePayload.Data.Items[0].Assessment.NeedsAttention || !resourcePayload.Data.Pagination.HasMore {
		t.Fatalf("unexpected resource assessment/pagination: %+v", resourcePayload.Data)
	}
	detailID := resourcePayload.Data.Items[0].ID
	request = httptest.NewRequest(http.MethodGet, "/api/v1/resources/"+detailID, nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"collectionStream"`)) || bytes.Contains(response.Body.Bytes(), []byte("http-secret-must-not-leak")) {
		t.Fatalf("unexpected resource detail %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/resources?instanceId="+instance.ID+"&health=attention", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte("Disabled account")) || bytes.Contains(response.Body.Bytes(), []byte("Active account")) {
		t.Fatalf("unexpected attention resource response %d: %s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/resources?instanceId="+instance.ID+"&health=unknown", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unknown resource filter was rejected: %d %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/streams?instanceId="+instance.ID+"&stream=resources", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"state":"fresh"`)) || bytes.Contains(response.Body.Bytes(), []byte("etag")) {
		t.Fatalf("unexpected collection stream response %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage?layer=combined", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid layer 400, got %d", response.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage?instanceId="+instance.ID+"&from=2026-07-13&to=2026-07-14", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"dataState":"supported_no_data"`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"previousSummaries"`)) || !bytes.Contains(response.Body.Bytes(), []byte(`"metricCoverage"`)) {
		t.Fatalf("unexpected usage availability response %d: %s", response.Code, response.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage?from=2026-07-14&to=2026-07-13", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid range 400, got %d", response.Code)
	}

	request = localRequest(http.MethodPost, "/api/v1/instances/"+instance.ID+"/sync", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || !bytes.Contains(response.Body.Bytes(), []byte(`"resources"`)) {
		t.Fatalf("unexpected sync response %d: %s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected instances response %d", response.Code)
	}
	if bytes.Contains(response.Body.Bytes(), []byte("http-secret-must-not-leak")) || bytes.Contains(response.Body.Bytes(), []byte("api_key")) {
		t.Fatalf("instance response leaked credential: %s", response.Body.String())
	}
}

func TestUsageBreakdownsAreAggregatedAndSafe(t *testing.T) {
	handler, service, dataStore := testHandlerWithService(t)
	newAPI, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "NewAPI breakdown",
		BaseURL:    "https://newapi-breakdown.example.test",
		Credential: connectors.Credential{"access_token": "newapi-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	newAPISecondary, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "NewAPI breakdown secondary",
		BaseURL:    "https://newapi-breakdown-secondary.example.test",
		Credential: connectors.Credential{"access_token": "newapi-secondary-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	newAPIModelOnly, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind:       domain.PlatformNewAPI,
		Name:       "NewAPI model-only breakdown",
		BaseURL:    "https://newapi-model-only-breakdown.example.test",
		Credential: connectors.Credential{"access_token": "newapi-model-only-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cpa, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind:       domain.PlatformCLIProxyAPI,
		Name:       "CPA breakdown",
		BaseURL:    "https://cpa-breakdown.example.test",
		Credential: connectors.Credential{"management_key": "cpa-secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	currentStart := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	previousStart := currentStart.Add(-24 * time.Hour)
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "breakdown-http-test", 20, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Stream == domain.CollectionStreamHealth {
			continue
		}
		completion := domain.DataCollectionCompletion{Job: job, Worker: job.LeaseOwner, StartedAt: time.Now().Add(-time.Second), FinishedAt: time.Now().UTC()}
		switch job.InstanceID {
		case newAPI.ID:
			switch job.Stream {
			case domain.CollectionStreamResources:
				completion.Resources = &domain.ResourceCollection{Kind: "channel", CollectedAt: time.Now().UTC(), Resources: []domain.ExternalResource{
					{Kind: "channel", ExternalID: "7", DisplayName: "Primary channel", Status: "enabled", Attributes: map[string]any{"enabled": true}},
					{Kind: "channel", ExternalID: "8", DisplayName: "Secondary channel", Status: "enabled", Attributes: map[string]any{"enabled": true}},
				}}
			case domain.CollectionStreamUsage:
				completion.Usage = &domain.UsageCollection{CollectedAt: time.Now().UTC(), Buckets: []domain.UsageBucket{
					breakdownNewAPIBucket(newAPI.ID, previousStart, "7", "gpt-5", "paid", 4),
					breakdownNewAPIBucket(newAPI.ID, currentStart, "7", "gpt-5", "paid", 10),
					breakdownNewAPIBucket(newAPI.ID, currentStart, "8", "claude", "default", 20),
				}}
			case domain.CollectionStreamRequests:
				completion.Requests = &domain.RequestCollection{CollectedAt: time.Now().UTC(), Cursor: json.RawMessage(`{}`)}
			}
		case cpa.ID:
			switch job.Stream {
			case domain.CollectionStreamResources:
				completion.Resources = &domain.ResourceCollection{Kind: "auth_file", CollectedAt: time.Now().UTC(), Resources: []domain.ExternalResource{}}
			case domain.CollectionStreamUsage:
				completion.Usage = &domain.UsageCollection{CollectedAt: time.Now().UTC(), Buckets: []domain.UsageBucket{
					breakdownCPABucket(cpa.ID, previousStart, 3, 3, 0),
					breakdownCPABucket(cpa.ID, currentStart, 9, 8, 1),
				}}
			case domain.CollectionStreamRequests:
				completion.Requests = &domain.RequestCollection{CollectedAt: time.Now().UTC(), Cursor: json.RawMessage(`{}`)}
			}
		case newAPISecondary.ID:
			switch job.Stream {
			case domain.CollectionStreamResources:
				completion.Resources = &domain.ResourceCollection{Kind: "channel", CollectedAt: time.Now().UTC(), Resources: []domain.ExternalResource{
					{Kind: "channel", ExternalID: "9", DisplayName: "Secondary instance channel", Status: "enabled", Attributes: map[string]any{"enabled": true}},
				}}
			case domain.CollectionStreamUsage:
				completion.Usage = &domain.UsageCollection{CollectedAt: time.Now().UTC(), Buckets: []domain.UsageBucket{
					breakdownNewAPIBucket(newAPISecondary.ID, currentStart, "9", "gpt-5", "paid", 7),
				}}
			case domain.CollectionStreamRequests:
				completion.Requests = &domain.RequestCollection{CollectedAt: time.Now().UTC(), Cursor: json.RawMessage(`{}`)}
			}
		case newAPIModelOnly.ID:
			switch job.Stream {
			case domain.CollectionStreamResources:
				completion.Resources = &domain.ResourceCollection{Kind: "channel", CollectedAt: time.Now().UTC(), Resources: []domain.ExternalResource{}}
			case domain.CollectionStreamUsage:
				completion.Usage = &domain.UsageCollection{CollectedAt: time.Now().UTC(), Buckets: []domain.UsageBucket{
					breakdownNewAPIModelOnlyBucket(newAPIModelOnly.ID, currentStart, 11),
				}}
			case domain.CollectionStreamRequests:
				completion.Requests = &domain.RequestCollection{CollectedAt: time.Now().UTC(), Cursor: json.RawMessage(`{}`)}
			}
		}
		if err := dataStore.CompleteDataCollection(context.Background(), completion); err != nil {
			t.Fatal(err)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=channel&instanceId="+newAPI.ID+"&from=2026-07-14&to=2026-07-14&limit=1", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var payload struct {
		Data domain.UsageBreakdownReport `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil {
		t.Fatalf("unexpected NewAPI breakdown %d: %s", response.Code, response.Body.String())
	}
	if payload.Data.State != "available" || payload.Data.Metric != "requests" || payload.Data.TotalItems != 2 || payload.Data.CurrentTotal.Requests != 30 || payload.Data.PreviousTotal.Requests != 4 || len(payload.Data.Items) != 1 {
		t.Fatalf("unexpected NewAPI breakdown report: %+v", payload.Data)
	}
	item := payload.Data.Items[0]
	if item.Label != "Secondary channel" || item.Current.Requests != 20 || item.Previous.Requests != 0 || item.Key == "INTERNAL_SOURCE_KEY_MUST_NOT_LEAK" {
		t.Fatalf("unexpected NewAPI breakdown item: %+v", item)
	}
	for _, forbidden := range []string{"INTERNAL_SOURCE_KEY_MUST_NOT_LEAK", "private@example.test", "sourceKey", "source_key", "user_id", "token_id", "node_name"} {
		if bytes.Contains(response.Body.Bytes(), []byte(forbidden)) {
			t.Fatalf("breakdown response leaked %q: %s", forbidden, response.Body.String())
		}
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=provider&instanceId="+cpa.ID+"&from=2026-07-14&to=2026-07-14", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil {
		t.Fatalf("unexpected CPA breakdown %d: %s", response.Code, response.Body.String())
	}
	if payload.Data.Metric != "attempts" || payload.Data.CurrentTotal.Attempts != 9 || payload.Data.Items[0].Current.Successes != 8 || payload.Data.Items[0].Current.Errors != 1 {
		t.Fatalf("unexpected CPA provider breakdown: %+v", payload.Data)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=model&from=2026-07-14&to=2026-07-14&limit=10", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload.Data.TotalItems != 4 {
		t.Fatalf("unexpected cross-instance model breakdown %d: %+v body=%s", response.Code, payload.Data, response.Body.String())
	}
	gpt5Instances := map[string]bool{}
	for _, modelItem := range payload.Data.Items {
		if modelItem.Label == "gpt-5" {
			gpt5Instances[modelItem.InstanceID] = true
		}
	}
	if !gpt5Instances[newAPI.ID] || !gpt5Instances[newAPISecondary.ID] {
		t.Fatalf("same model was merged across instances: %+v", payload.Data.Items)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=model&instanceId="+newAPIModelOnly.ID+"&from=2026-07-14&to=2026-07-14", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	payload.Data = domain.UsageBreakdownReport{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload.Data.State != "available" || payload.Data.TotalItems != 1 || payload.Data.Items[0].Label != "gpt-5.1" || payload.Data.CurrentTotal.Requests != 11 {
		t.Fatalf("unexpected model-only model breakdown %d: %+v body=%s", response.Code, payload.Data, response.Body.String())
	}
	for _, dimension := range []string{"channel", "group"} {
		request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension="+dimension+"&instanceId="+newAPIModelOnly.ID+"&from=2026-07-14&to=2026-07-14", nil)
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		payload.Data = domain.UsageBreakdownReport{}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload.Data.State != "supported_no_data" || payload.Data.TotalItems != 0 || len(payload.Data.Items) != 0 {
			t.Fatalf("unexpected model-only %s breakdown %d: %+v body=%s", dimension, response.Code, payload.Data, response.Body.String())
		}
		for _, forbidden := range []string{"Channel 0", "Unspecified group", "INTERNAL_MODEL_ONLY_SOURCE_MUST_NOT_LEAK", "private-model-only@example.test"} {
			if bytes.Contains(response.Body.Bytes(), []byte(forbidden)) {
				t.Fatalf("model-only %s breakdown leaked %q: %s", dimension, forbidden, response.Body.String())
			}
		}
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=channel&instanceId="+newAPI.ID+"&from=2026-07-15&to=2026-07-15", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload.Data.State != "supported_no_data" || payload.Data.CurrentTotal.Requests != 0 || payload.Data.PreviousTotal.Requests != 30 {
		t.Fatalf("unexpected empty-period breakdown state %d: %+v body=%s", response.Code, payload.Data, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/breakdowns?dimension=model&metric=errors", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected incompatible metric 400, got %d: %s", response.Code, response.Body.String())
	}
}

func breakdownNewAPIBucket(instanceID string, start time.Time, channelID, model, group string, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		InstanceID:       instanceID,
		MeasurementLayer: domain.MeasurementEdge,
		SourceStream:     "usage_dimensions",
		SourceKey:        "INTERNAL_SOURCE_KEY_MUST_NOT_LEAK:" + channelID + ":" + start.Format("2006-01-02"),
		BucketStart:      start,
		BucketEnd:        start.Add(24 * time.Hour),
		Model:            model,
		Requests:         requests,
		TotalTokens:      requests * 100,
		CostMicrounits:   requests * 10_000,
		AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
		SourceNativeUnits: map[string]any{
			"username": "private@example.test",
		},
		QualityFlags: map[string]any{},
		Dimensions: map[string]any{
			"channelExternalId": channelID,
			"group":             group,
			"breakdown":         true,
		},
	}
}

func breakdownNewAPIModelOnlyBucket(instanceID string, start time.Time, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		InstanceID:       instanceID,
		MeasurementLayer: domain.MeasurementEdge,
		SourceStream:     "usage_dimensions",
		SourceKey:        "INTERNAL_MODEL_ONLY_SOURCE_MUST_NOT_LEAK",
		BucketStart:      start,
		BucketEnd:        start.Add(24 * time.Hour),
		Model:            "gpt-5.1",
		Requests:         requests,
		TotalTokens:      requests * 100,
		CostMicrounits:   requests * 10_000,
		AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
		SourceNativeUnits: map[string]any{
			"username": "private-model-only@example.test",
		},
		QualityFlags: map[string]any{},
		Dimensions: map[string]any{
			"channelExternalId": "0",
			"group":             "",
			"breakdown":         true,
		},
	}
}

func breakdownCPABucket(instanceID string, start time.Time, attempts, successes, failures int64) domain.UsageBucket {
	return domain.UsageBucket{
		InstanceID:        instanceID,
		MeasurementLayer:  domain.MeasurementUpstream,
		SourceStream:      "cliproxyapi_api_key_usage",
		SourceKey:         "INTERNAL_SOURCE_KEY_MUST_NOT_LEAK:" + start.Format(time.RFC3339),
		BucketStart:       start,
		BucketEnd:         start.Add(10 * time.Minute),
		Attempts:          attempts,
		Successes:         successes,
		Errors:            failures,
		AvailableMetrics:  []string{"attempts", "successes", "errors"},
		SourceNativeUnits: map[string]any{},
		QualityFlags:      map[string]any{"tokensUnavailable": true},
		Dimensions: map[string]any{
			"provider":          "openai",
			"upstreamHost":      "api.openai.com",
			"apiKeyFingerprint": "deadbeefcafebabe",
		},
	}
}

func testHandler(t *testing.T, ready func(context.Context) error) http.Handler {
	t.Helper()
	handler, _, _ := testHandlerWithService(t)
	if ready == nil {
		return handler
	}
	box, err := secretbox.New(bytes.Repeat([]byte{0x51}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewService(store.NewMemory(), box, connectors.NewRegistry(), false)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return authenticatedHTTPTestHandler(t, service, NewHandler(service, nil, "", logger, ready))
}

func readyTestHandler(t *testing.T, logger *slog.Logger, ready func(context.Context) error) http.Handler {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x51}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewService(store.NewMemory(), box, connectors.NewRegistry(), false)
	return NewHandler(service, nil, "", logger, ready)
}

func testHandlerWithService(t *testing.T) (http.Handler, *application.Service, *store.Memory) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x51}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := application.NewService(dataStore, box, connectors.NewRegistry(), false)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewHandler(service, nil, "", logger)
	return authenticatedHTTPTestHandler(t, service, handler), service, dataStore
}

func managementTestHandler(t *testing.T, connector *httpManagementConnector) (http.Handler, domain.ExternalResource) {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x72}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	dataStore := store.NewMemory()
	service := application.NewService(dataStore, box, connectors.NewRegistry(connector), false)
	instance, err := service.CreateInstance(context.Background(), application.CreateInstanceInput{
		Kind: domain.PlatformNewAPI, Name: "Managed HTTP instance", BaseURL: "https://managed.example.test",
		Credential: connectors.Credential{"access_token": "http-action-secret", "user_id": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(context.Background(), "http-management", 3, time.Minute)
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
				Kind: "channel", ExternalID: "42", DisplayName: "Managed channel", Status: "disabled", Attributes: map[string]any{"enabled": false},
			}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dataStore.ListResources(context.Background(), domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("managed resource setup failed: %+v err=%v", page, err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return authenticatedHTTPTestHandler(t, service, NewHandler(service, nil, "", logger)), page.Items[0]
}

func authenticatedHTTPTestHandler(t *testing.T, service *application.Service, handler http.Handler) http.Handler {
	t.Helper()
	const password = "Test-owner-password-42!"
	_, err := service.SetupOwner(context.Background(), application.SetupInput{
		Username: "testowner", DisplayName: "HTTP Test Owner", Password: password,
	})
	if err != nil {
		t.Fatalf("create HTTP test owner: %v", err)
	}
	login, err := service.Login(context.Background(), application.LoginInput{Username: "testowner", Password: password})
	if err != nil {
		t.Fatalf("login HTTP test owner: %v", err)
	}
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if _, cookieErr := request.Cookie(sessionCookieName); cookieErr != nil && request.Header.Get("Authorization") == "" {
			request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: login.Token})
		}
		if isAPIWriteRequest(request) && !isLoopbackHost(request.Host) {
			request.Host = "127.0.0.1:8080"
		}
		handler.ServeHTTP(response, request)
	})
}

func localRequest(method, target string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, target, body)
	request.Host = "127.0.0.1:8080"
	return request
}

func securityTestHandler(t *testing.T, allowedOrigins []string, operatorToken string) http.Handler {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{0x61}, secretbox.KeySize), 1)
	if err != nil {
		t.Fatal(err)
	}
	service := application.NewService(store.NewMemory(), box, connectors.NewRegistry(), false)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewHandlerWithOptions(service, allowedOrigins, operatorToken, logger, ServerOptions{})
}
