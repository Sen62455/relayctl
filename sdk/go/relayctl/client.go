package relayctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTimeout         = 10 * time.Second
	maxErrorBody           = 64 << 10
	maxPublishResponseBody = 1 << 20
)

type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
	timeout    time.Duration
	userAgent  string
}

type Option func(*clientOptions) error

type clientOptions struct {
	httpClient *http.Client
	timeout    time.Duration
	userAgent  string
}

// WithHTTPClient supplies the transport used by the SDK. The caller retains
// ownership of the client. RelayCtl still applies the SDK request timeout.
func WithHTTPClient(client *http.Client) Option {
	return func(options *clientOptions) error {
		if client == nil {
			return errors.New("relayctl: HTTP client must not be nil")
		}
		options.httpClient = client
		return nil
	}
}

func WithTimeout(timeout time.Duration) Option {
	return func(options *clientOptions) error {
		if timeout <= 0 {
			return errors.New("relayctl: timeout must be positive")
		}
		options.timeout = timeout
		return nil
	}
}

func WithUserAgent(userAgent string) Option {
	return func(options *clientOptions) error {
		userAgent = strings.TrimSpace(userAgent)
		if userAgent == "" || strings.ContainsAny(userAgent, "\r\n") {
			return errors.New("relayctl: user agent is invalid")
		}
		options.userAgent = userAgent
		return nil
	}
}

func NewClient(baseURL, token string, options ...Option) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("relayctl: base URL must be an absolute HTTPS URL or a loopback HTTP URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("relayctl: base URL must not contain credentials, a query, or a fragment")
	}
	if parsed.Scheme == "http" && !isLoopbackHostname(parsed.Hostname()) {
		return nil, errors.New("relayctl: HTTP base URLs are allowed only for loopback hosts")
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("relayctl: API client token is invalid")
	}

	settings := clientOptions{
		httpClient: &http.Client{},
		timeout:    defaultTimeout,
		userAgent:  "relayctl-go/1",
	}
	for _, option := range options {
		if option == nil {
			return nil, errors.New("relayctl: option must not be nil")
		}
		if err := option(&settings); err != nil {
			return nil, err
		}
	}
	httpClient := *settings.httpClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		baseURL:    strings.TrimRight(parsed.String(), "/"),
		token:      token,
		httpClient: &httpClient,
		timeout:    settings.timeout,
		userAgent:  settings.userAgent,
	}, nil
}

func isLoopbackHostname(host string) bool {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *Client) PublishEvents(ctx context.Context, events []Event) (PublishEventsResult, error) {
	if c == nil {
		return PublishEventsResult{}, errors.New("relayctl: client is nil")
	}
	normalized, err := validateEvents(events)
	if err != nil {
		return PublishEventsResult{}, err
	}
	body, err := json.Marshal(struct {
		Events []Event `json:"events"`
	}{Events: normalized})
	if err != nil {
		return PublishEventsResult{}, fmt.Errorf("relayctl: encode events: %w", err)
	}
	if len(body) > MaxRequestBodyBytes {
		return PublishEventsResult{}, fmt.Errorf("relayctl: encoded event request must not exceed %d bytes; split the batch", MaxRequestBodyBytes)
	}

	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, c.baseURL+"/api/v1/integrations/events", bytes.NewReader(body))
	if err != nil {
		return PublishEventsResult{}, fmt.Errorf("relayctl: create request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", c.userAgent)

	response, err := c.httpClient.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
			return PublishEventsResult{}, &TimeoutError{Err: context.DeadlineExceeded}
		}
		if ctx.Err() != nil {
			return PublishEventsResult{}, ctx.Err()
		}
		return PublishEventsResult{}, fmt.Errorf("relayctl: request failed: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return PublishEventsResult{}, c.decodeAPIError(response, requestCtx)
	}
	var envelope struct {
		Data PublishEventsResult `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxPublishResponseBody))
	if err := decoder.Decode(&envelope); err != nil {
		if readErr := classifyResponseReadError(requestCtx, err); readErr != nil {
			return PublishEventsResult{}, readErr
		}
		return PublishEventsResult{}, fmt.Errorf("%w: decode publish response: %v", ErrInvalidResponse, err)
	}
	if err := validatePublishResult(normalized, envelope.Data); err != nil {
		return PublishEventsResult{}, err
	}
	return envelope.Data, nil
}

func validateEvents(events []Event) ([]Event, error) {
	if len(events) == 0 || len(events) > MaxEventsPerBatch {
		return nil, fmt.Errorf("relayctl: events must contain between 1 and %d items", MaxEventsPerBatch)
	}
	normalized := make([]Event, len(events))
	keys := make(map[string]struct{}, len(events))
	for index, event := range events {
		if event.IdempotencyKey == "" || len(event.IdempotencyKey) > 128 || strings.TrimSpace(event.IdempotencyKey) != event.IdempotencyKey {
			return nil, fmt.Errorf("relayctl: events[%d].idempotencyKey must contain 1 to 128 non-surrounding-whitespace bytes", index)
		}
		if _, exists := keys[event.IdempotencyKey]; exists {
			return nil, fmt.Errorf("relayctl: events[%d].idempotencyKey is duplicated in the batch", index)
		}
		keys[event.IdempotencyKey] = struct{}{}
		if event.Type == "" || len(event.Type) > 100 || strings.TrimSpace(event.Type) != event.Type {
			return nil, fmt.Errorf("relayctl: events[%d].type must contain 1 to 100 non-surrounding-whitespace bytes", index)
		}
		if event.OccurredAt.IsZero() {
			return nil, fmt.Errorf("relayctl: events[%d].occurredAt is required", index)
		}
		if event.Severity != SeverityInfo && event.Severity != SeverityWarning && event.Severity != SeverityCritical {
			return nil, fmt.Errorf("relayctl: events[%d].severity must be info, warning, or critical", index)
		}
		if event.Title == "" || len(event.Title) > 200 || strings.TrimSpace(event.Title) != event.Title {
			return nil, fmt.Errorf("relayctl: events[%d].title must contain 1 to 200 non-surrounding-whitespace bytes", index)
		}
		if len(event.Summary) > 2000 {
			return nil, fmt.Errorf("relayctl: events[%d].summary must not exceed 2000 bytes", index)
		}
		normalized[index] = event
		normalized[index].OccurredAt = event.OccurredAt.UTC()
		if normalized[index].Attributes == nil {
			normalized[index].Attributes = map[string]any{}
		}
		encodedAttributes, err := json.Marshal(normalized[index].Attributes)
		if err != nil || len(encodedAttributes) > MaxAttributesBytes {
			return nil, fmt.Errorf("relayctl: events[%d].attributes must be a JSON object of at most %d encoded bytes", index, MaxAttributesBytes)
		}
	}
	return normalized, nil
}

func validatePublishResult(events []Event, result PublishEventsResult) error {
	if result.Accepted < 0 || result.Duplicates < 0 || result.Accepted+result.Duplicates != len(events) || len(result.Results) != len(events) {
		return fmt.Errorf("%w: inconsistent event counts", ErrInvalidResponse)
	}
	accepted, duplicates := 0, 0
	for index, item := range result.Results {
		if item.IdempotencyKey != events[index].IdempotencyKey {
			return fmt.Errorf("%w: result order or idempotency key mismatch", ErrInvalidResponse)
		}
		switch item.Status {
		case "accepted":
			accepted++
		case "duplicate":
			duplicates++
		default:
			return fmt.Errorf("%w: unknown event status", ErrInvalidResponse)
		}
	}
	if accepted != result.Accepted || duplicates != result.Duplicates {
		return fmt.Errorf("%w: result statuses do not match counts", ErrInvalidResponse)
	}
	return nil
}

func (c *Client) decodeAPIError(response *http.Response, requestCtx context.Context) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(response.Body, maxErrorBody)).Decode(&envelope)
	if readErr := classifyResponseReadError(requestCtx, decodeErr); readErr != nil {
		return readErr
	}
	message := strings.TrimSpace(envelope.Error.Message)
	if message == "" {
		message = http.StatusText(response.StatusCode)
	}
	if c.token != "" {
		message = strings.ReplaceAll(message, c.token, "[REDACTED]")
	}
	return &APIError{
		StatusCode: response.StatusCode,
		Code:       strings.TrimSpace(envelope.Error.Code),
		Message:    message,
		RequestID:  strings.TrimSpace(response.Header.Get("X-Request-ID")),
		RetryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
	}
}

func classifyResponseReadError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &TimeoutError{Err: context.DeadlineExceeded}
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return contextErr
	}
	return nil
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	when, err := http.ParseTime(raw)
	if err != nil || !when.After(now) {
		return 0
	}
	return when.Sub(now)
}
