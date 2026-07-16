package connectors

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const maxResponseBytes = 2 << 20

var (
	ErrRemoteUnreachable = errors.New("management API is unreachable")
	ErrResourceMissing   = errors.New("management resource no longer exists")
	ErrRevisionConflict  = errors.New("management resource changed since preview")
)

type Target struct {
	BaseURL   string
	VerifyTLS bool
	Timeout   time.Duration
}

type Credential map[string]string

type Connector interface {
	Kind() domain.PlatformKind
	Probe(context.Context, Target, Credential) (domain.ProbeResult, error)
}

// CapabilityDiscoverer probes only connector-owned, read-only endpoints. Write
// support is derived from verified read contracts and version evidence.
type CapabilityDiscoverer interface {
	DiscoverCapabilities(context.Context, Target, Credential, string) []domain.InstanceCapability
}

type ResourceCollector interface {
	CollectResources(context.Context, Target, Credential, string) (domain.ResourceCollection, error)
}

type UsageCollector interface {
	CollectUsage(context.Context, Target, Credential, time.Time, time.Time, string) (domain.UsageCollection, error)
}

type RequestCollector interface {
	CollectRequests(context.Context, Target, Credential, time.Time, time.Time, json.RawMessage) (domain.RequestCollection, error)
}

type ResourceActionContext struct {
	InstanceVersion string
	Capabilities    []string
}

// ResourceActionExecutor exposes a closed set of platform-specific management
// operations. Implementations must never accept an arbitrary method or path.
type ResourceActionExecutor interface {
	ResourceActions(ResourceActionContext, domain.ExternalResource) []domain.ResourceAction
	ExecuteResourceAction(context.Context, Target, Credential, ResourceActionContext, domain.ExternalResource, string) (ResourceActionResponse, error)
}

type ResourceActionResponse struct {
	HTTPStatus int
	Result     domain.ManagementActionResult
}

// ResourceMutationManager exposes parameterized forms with strict connector-
// owned validation. Implementations must keep both field names and paths closed.
type ResourceMutationManager interface {
	ResourceForms(ResourceActionContext, domain.ExternalResource) []domain.ResourceFormDefinition
	GetResourceForm(context.Context, Target, Credential, ResourceActionContext, domain.ExternalResource, string) (domain.ManagementForm, error)
	PreviewResourceMutation(context.Context, Target, Credential, ResourceActionContext, domain.ExternalResource, string, domain.ResourceMutationRequest) (domain.ManagementMutationPreview, error)
	ExecuteResourceMutation(context.Context, Target, Credential, ResourceActionContext, domain.ExternalResource, string, domain.ResourceMutationRequest) (ResourceMutationResponse, error)
}

type ResourceMutationResponse struct {
	HTTPStatus    int
	Changed       bool
	OneTimeSecret string
}

type Registry struct {
	connectors map[domain.PlatformKind]Connector
}

func NewRegistry(values ...Connector) *Registry {
	registry := &Registry{connectors: make(map[domain.PlatformKind]Connector, len(values))}
	for _, connector := range values {
		registry.connectors[connector.Kind()] = connector
	}
	return registry
}

func DefaultRegistry() *Registry {
	return NewRegistry(
		CLIProxyAPI{},
		CPAMP{},
		Sub2API{},
		NewAPI{},
	)
}

func (r *Registry) Get(kind domain.PlatformKind) (Connector, bool) {
	connector, ok := r.connectors[kind]
	return connector, ok
}

type remoteClient struct {
	client  *http.Client
	baseURL *url.URL
}

type remoteResponse struct {
	Payload    any
	Header     http.Header
	StatusCode int
	Body       []byte
}

type RemoteError struct {
	StatusCode int
	Message    string
}

func (e *RemoteError) Error() string { return e.Message }

func IsStatus(err error, status int) bool {
	var remoteErr *RemoteError
	return errors.As(err, &remoteErr) && remoteErr.StatusCode == status
}

func newRemoteClient(target Target) (*remoteClient, error) {
	baseURL, err := url.Parse(target.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	if baseURL.Scheme != "http" && baseURL.Scheme != "https" {
		return nil, errors.New("base URL must use http or https")
	}
	if baseURL.Host == "" {
		return nil, errors.New("base URL must include a host")
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if !target.VerifyTLS {
		transport.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // Explicit per-instance operator choice.
	}
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errors.New("redirects are disabled for management API requests")
		},
	}
	return &remoteClient{client: client, baseURL: baseURL}, nil
}

func (c *remoteClient) get(ctx context.Context, path string, headers map[string]string) (any, error) {
	response, err := c.getResponse(ctx, path, headers)
	if err != nil {
		return nil, err
	}
	return response.Payload, nil
}

func (c *remoteClient) getResponse(ctx context.Context, path string, headers map[string]string) (remoteResponse, error) {
	return c.getResponseWithPayload(ctx, path, headers, true)
}

// getSensitiveResponse skips generic JSON materialization so secret-bearing
// object keys only exist while the platform-specific decoder fingerprints them.
func (c *remoteClient) getSensitiveResponse(ctx context.Context, path string, headers map[string]string) (remoteResponse, error) {
	return c.getResponseWithPayload(ctx, path, headers, false)
}

func (c *remoteClient) getResponseWithPayload(
	ctx context.Context,
	path string,
	headers map[string]string,
	decodePayload bool,
) (remoteResponse, error) {
	return c.requestResponseWithPayload(ctx, http.MethodGet, path, headers, nil, decodePayload)
}

func (c *remoteClient) jsonResponse(
	ctx context.Context,
	method string,
	path string,
	headers map[string]string,
	payload any,
) (remoteResponse, error) {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return remoteResponse{}, fmt.Errorf("encode management API request: %w", err)
		}
		defer clear(body)
	}
	return c.requestResponseWithPayload(ctx, method, path, headers, body, true)
}

// jsonDecodedResponse decodes a bounded response into the caller-owned value
// without materializing a generic payload or retaining the response body.
func (c *remoteClient) jsonDecodedResponse(
	ctx context.Context,
	method string,
	path string,
	headers map[string]string,
	requestPayload any,
	responsePayload any,
) (remoteResponse, error) {
	var requestBody []byte
	var err error
	if requestPayload != nil {
		requestBody, err = json.Marshal(requestPayload)
		if err != nil {
			return remoteResponse{}, fmt.Errorf("encode management API request: %w", err)
		}
		defer clear(requestBody)
	}
	response, err := c.requestResponseWithPayload(ctx, method, path, headers, requestBody, false)
	if err != nil {
		return remoteResponse{}, err
	}
	defer clear(response.Body)
	if responsePayload != nil {
		if len(bytes.TrimSpace(response.Body)) == 0 {
			return remoteResponse{}, errors.New("management API returned an empty response")
		}
		if err := json.Unmarshal(response.Body, responsePayload); err != nil {
			return remoteResponse{}, errors.New("decode management API response")
		}
	}
	response.Body = nil
	response.Payload = nil
	return response, nil
}

func (c *remoteClient) requestResponseWithPayload(
	ctx context.Context,
	method string,
	path string,
	headers map[string]string,
	requestBody []byte,
	decodePayload bool,
) (remoteResponse, error) {
	relative, err := url.Parse(path)
	if err != nil {
		return remoteResponse{}, fmt.Errorf("build request path: %w", err)
	}
	if relative.IsAbs() || relative.Host != "" {
		return remoteResponse{}, errors.New("management API request path must be relative")
	}
	endpoint := c.baseURL.ResolveReference(relative)
	var requestReader io.Reader
	if len(requestBody) > 0 {
		requestReader = bytes.NewReader(requestBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), requestReader)
	if err != nil {
		return remoteResponse{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "RelayCtl/0.1")
	if len(requestBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return remoteResponse{}, classifyRequestError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		if !decodePayload {
			clear(body)
		}
		return remoteResponse{}, fmt.Errorf("read response: %w", err)
	}
	if len(body) > maxResponseBytes {
		if !decodePayload {
			clear(body)
		}
		return remoteResponse{}, errors.New("management API response exceeded 2 MiB limit")
	}

	var payload any
	if decodePayload && len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				payload = strings.TrimSpace(string(body))
			}
		}
	}
	responseBody := body
	if decodePayload {
		responseBody = append([]byte(nil), body...)
	}
	response := remoteResponse{
		Payload:    payload,
		Header:     resp.Header.Clone(),
		StatusCode: resp.StatusCode,
		Body:       responseBody,
	}
	if resp.StatusCode == http.StatusNotModified {
		return response, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := ""
		if decodePayload {
			message = responseMessage(payload)
		}
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		if !decodePayload {
			clear(response.Body)
		}
		return remoteResponse{}, &RemoteError{
			StatusCode: resp.StatusCode,
			Message:    statusMessage(resp.StatusCode, message),
		}
	}
	if decodePayload {
		object, ok := payload.(map[string]any)
		if !ok {
			return response, nil
		}
		if success, exists := object["success"].(bool); exists && !success {
			message := responseMessage(object)
			if message == "" {
				message = "remote API reported failure"
			}
			return remoteResponse{}, &RemoteError{StatusCode: resp.StatusCode, Message: truncate(message, 240)}
		}
	}
	return response, nil
}

func managementHeaders(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

func requiredCredential(credential Credential, key, label string) (string, error) {
	value := strings.TrimSpace(credential[key])
	if value == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	return value, nil
}

func responseMessage(payload any) string {
	object, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"message", "error", "detail", "msg"} {
		if value, ok := object[key].(string); ok {
			return value
		}
	}
	return ""
}

func statusMessage(status int, remoteMessage string) string {
	switch status {
	case http.StatusUnauthorized:
		return "management credential was rejected"
	case http.StatusForbidden:
		return "management API permission was denied or remote access is disabled"
	case http.StatusLocked:
		return "administrator compliance acknowledgement is required"
	case http.StatusTooManyRequests:
		return "management API rate limit was reached"
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return "management API is temporarily unavailable"
	default:
		return fmt.Sprintf("remote returned %d: %s", status, truncate(remoteMessage, 240))
	}
}

func findString(payload any, keys ...string) string {
	wanted := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		wanted[strings.ToLower(key)] = struct{}{}
	}
	var walk func(any) string
	walk = func(value any) string {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if _, ok := wanted[strings.ToLower(key)]; ok {
					switch candidate := child.(type) {
					case string:
						return candidate
					case json.Number:
						return candidate.String()
					case float64:
						return strconv.FormatFloat(candidate, 'f', -1, 64)
					}
				}
			}
			for _, child := range typed {
				if result := walk(child); result != "" {
					return result
				}
			}
		case []any:
			for _, child := range typed {
				if result := walk(child); result != "" {
					return result
				}
			}
		}
		return ""
	}
	return walk(payload)
}

func findBool(payload any, keys ...string) (bool, bool) {
	wanted := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		wanted[strings.ToLower(key)] = struct{}{}
	}
	var walk func(any) (bool, bool)
	walk = func(value any) (bool, bool) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if _, ok := wanted[strings.ToLower(key)]; ok {
					if candidate, ok := child.(bool); ok {
						return candidate, true
					}
				}
			}
			for _, child := range typed {
				if result, ok := walk(child); ok {
					return result, true
				}
			}
		case []any:
			for _, child := range typed {
				if result, ok := walk(child); ok {
					return result, true
				}
			}
		}
		return false, false
	}
	return walk(payload)
}

func classifyRequestError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if errors.Is(urlErr.Err, context.Canceled) {
			return fmt.Errorf("management API request canceled: %w", context.Canceled)
		}
		if errors.Is(urlErr.Err, context.DeadlineExceeded) {
			return fmt.Errorf("management API request timed out: %w", context.DeadlineExceeded)
		}
		return fmt.Errorf("%w: %s", ErrRemoteUnreachable, truncate(urlErr.Err.Error(), 180))
	}
	return fmt.Errorf("management API request failed: %s", truncate(err.Error(), 180))
}

func truncate(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}

func result(started time.Time, version string, capabilities []string) domain.ProbeResult {
	return domain.ProbeResult{
		Status:       domain.HealthHealthy,
		LatencyMS:    time.Since(started).Milliseconds(),
		Version:      strings.TrimSpace(version),
		Message:      "连接成功",
		Capabilities: capabilities,
		CheckedAt:    time.Now().UTC(),
	}
}
