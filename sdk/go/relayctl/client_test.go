package relayctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublishEvents(t *testing.T) {
	const token = "integration-token"
	occurredAt := time.Date(2026, 7, 16, 8, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/integrations/events" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("Authorization = %q", got)
		}
		if got := request.Header.Get("User-Agent"); got != "connector-test/1.0" {
			t.Errorf("User-Agent = %q", got)
		}
		var body struct {
			Events []Event `json:"events"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if len(body.Events) != 2 || body.Events[0].OccurredAt.Location() != time.UTC || body.Events[0].Attributes == nil {
			t.Fatalf("unexpected normalized request: %+v", body.Events)
		}
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(response, `{"data":{"accepted":1,"duplicates":1,"results":[{"idempotencyKey":"evt-1","status":"accepted"},{"idempotencyKey":"evt-2","status":"duplicate"}]}}`)
	}))
	defer server.Close()

	client, err := NewClient(server.URL, token, WithUserAgent("connector-test/1.0"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.PublishEvents(context.Background(), []Event{
		{IdempotencyKey: "evt-1", Type: "connector.account.down", OccurredAt: occurredAt, Severity: SeverityCritical, Title: "Account unavailable"},
		{IdempotencyKey: "evt-2", Type: "connector.account.down", OccurredAt: occurredAt, Severity: SeverityWarning, Title: "Account degraded", Attributes: map[string]any{"accountId": "42"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Accepted != 1 || result.Duplicates != 1 || len(result.Results) != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestPublishEventsValidatesWholeBatch(t *testing.T) {
	client, err := NewClient("https://relayctl.example.test", "token")
	if err != nil {
		t.Fatal(err)
	}
	event := Event{IdempotencyKey: "same", Type: "connector.test", OccurredAt: time.Now(), Severity: SeverityInfo, Title: "Test"}
	_, err = client.PublishEvents(context.Background(), []Event{event, event})
	if err == nil || !strings.Contains(err.Error(), "duplicated in the batch") {
		t.Fatalf("expected duplicate validation error, got %v", err)
	}
}

func TestPublishEventsRejectsOversizedAttributes(t *testing.T) {
	client, err := NewClient("https://relayctl.example.test", "token")
	if err != nil {
		t.Fatal(err)
	}
	event := validEvent()
	event.Attributes = map[string]any{"value": strings.Repeat("x", MaxAttributesBytes)}
	_, err = client.PublishEvents(context.Background(), []Event{event})
	if err == nil || !strings.Contains(err.Error(), "attributes") {
		t.Fatalf("expected attributes validation error, got %v", err)
	}
}

func TestPublishEventsReturnsTypedRateLimitAndRedactsToken(t *testing.T) {
	const token = "do-not-print-this-token"
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Retry-After", "7")
		response.Header().Set("X-Request-ID", "request-123")
		response.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(response, `{"error":{"code":"rate_limited","message":"retry token do-not-print-this-token"}}`)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.RetryAfter != 7*time.Second || apiError.RequestID != "request-123" {
		t.Fatalf("unexpected API error: %+v", apiError)
	}
	if strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("token was not redacted: %v", err)
	}
}

func TestPublishEventsReturnsTypedTimeout(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	client, err := NewClient("https://relayctl.example.test", "token", WithHTTPClient(httpClient), WithTimeout(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestPublishEventsReturnsTypedTimeoutWhileReadingResponse(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusAccepted,
			Header:     make(http.Header),
			Body:       &contextBlockingBody{ctx: request.Context()},
			Request:    request,
		}, nil
	})}
	client, err := NewClient("https://relayctl.example.test", "token", WithHTTPClient(httpClient), WithTimeout(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected response body timeout error, got %v", err)
	}
}

func TestPublishEventsReturnsTypedTimeoutWhileReadingErrorResponse(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     make(http.Header),
			Body:       &contextBlockingBody{ctx: request.Context()},
			Request:    request,
		}, nil
	})}
	client, err := NewClient("https://relayctl.example.test", "token", WithHTTPClient(httpClient), WithTimeout(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected error response body timeout, got %v", err)
	}
}

func TestPublishEventsRejectsRequestOverWireLimitBeforeSending(t *testing.T) {
	called := false
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected request")
	})}
	client, err := NewClient("https://relayctl.example.test", "token", WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}
	events := make([]Event, MaxEventsPerBatch)
	for index := range events {
		events[index] = validEvent()
		events[index].IdempotencyKey = fmt.Sprintf("event-%03d", index)
		events[index].Attributes = map[string]any{"value": strings.Repeat("x", 12_000)}
	}
	_, err = client.PublishEvents(context.Background(), events)
	if err == nil || !strings.Contains(err.Error(), "1048576") || called {
		t.Fatalf("wire limit error = %v, request sent = %t", err, called)
	}
}

func TestNewClientRejectsNonLoopbackHTTP(t *testing.T) {
	if _, err := NewClient("http://relayctl.example.test", "token"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("remote HTTP base URL error = %v", err)
	}
	if _, err := NewClient("http://localhost:8080", "token"); err != nil {
		t.Fatalf("loopback HTTP base URL was rejected: %v", err)
	}
}

func TestPublishEventsRejectsInconsistentResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(response, `{"data":{"accepted":1,"duplicates":0,"results":[]}}`)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse, got %v", err)
	}
}

func TestPublishEventsAcceptsMaximumEscapedResultKeys(t *testing.T) {
	events := make([]Event, MaxEventsPerBatch)
	results := make([]EventResult, MaxEventsPerBatch)
	for index := range events {
		events[index] = validEvent()
		events[index].IdempotencyKey = fmt.Sprintf("%03d%s", index, strings.Repeat("<", 125))
		results[index] = EventResult{IdempotencyKey: events[index].IdempotencyKey, Status: "accepted"}
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(response).Encode(map[string]any{"data": PublishEventsResult{
			Accepted: len(results), Results: results,
		}})
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.PublishEvents(context.Background(), events)
	if err != nil || result.Accepted != MaxEventsPerBatch || len(result.Results) != MaxEventsPerBatch {
		t.Fatalf("maximum escaped result failed: result=%+v err=%v", result, err)
	}
}

func TestPublishEventsDoesNotFollowRedirects(t *testing.T) {
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirected = true
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Location", target.URL)
		response.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := NewClient(server.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.PublishEvents(context.Background(), []Event{validEvent()})
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusTemporaryRedirect || redirected {
		t.Fatalf("redirect error = %+v, redirected = %t", apiError, redirected)
	}
}

func validEvent() Event {
	return Event{
		IdempotencyKey: "event-1",
		Type:           "connector.test",
		OccurredAt:     time.Date(2026, 7, 16, 0, 0, 0, 0, time.UTC),
		Severity:       SeverityInfo,
		Title:          "Test event",
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

type contextBlockingBody struct {
	ctx context.Context
}

func (body *contextBlockingBody) Read([]byte) (int, error) {
	<-body.ctx.Done()
	return 0, body.ctx.Err()
}

func (*contextBlockingBody) Close() error {
	return nil
}
