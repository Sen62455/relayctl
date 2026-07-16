package connectors

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type cpaConfigFixture struct {
	mu     sync.Mutex
	values map[string]any
	writes []string
}

func TestCLIProxyAPIResourceFormsAreClosedByResourceKind(t *testing.T) {
	connector := CLIProxyAPI{}
	availableFields := make([]string, 0, len(cpaSafeConfigFields))
	for _, field := range cpaSafeConfigFields {
		availableFields = append(availableFields, field.Attribute)
	}
	configForms := connector.ResourceForms(ResourceActionContext{}, domain.ExternalResource{
		Kind: "cli_config", ExternalID: "configuration",
		Attributes: map[string]any{"availableFields": availableFields, "clientKeyManagementAvailable": true},
	})
	if len(configForms) != 2 || configForms[0].ID != cpaConfigurationForm || configForms[1].ID != cpaClientKeyCreateForm {
		t.Fatalf("unexpected configuration forms: %+v", configForms)
	}
	partialForms := connector.ResourceForms(ResourceActionContext{}, domain.ExternalResource{
		Kind: "cli_config", ExternalID: "configuration",
		Attributes: map[string]any{"availableFields": []any{"requestRetry"}, "clientKeyManagementAvailable": true},
	})
	if len(partialForms) != 1 || partialForms[0].ID != cpaClientKeyCreateForm {
		t.Fatalf("partial configuration advertised an unusable form: %+v", partialForms)
	}
	keyForms := connector.ResourceForms(ResourceActionContext{}, domain.ExternalResource{Kind: "client_key", ExternalID: strings.Repeat("a", 64)})
	if len(keyForms) != 1 || keyForms[0].ID != cpaClientKeyLifecycleForm {
		t.Fatalf("unexpected client-key forms: %+v", keyForms)
	}
	retiredAt := time.Now()
	if forms := connector.ResourceForms(ResourceActionContext{}, domain.ExternalResource{Kind: "client_key", ExternalID: "key", DeletedAt: &retiredAt}); len(forms) != 0 {
		t.Fatalf("retired key exposed forms: %+v", forms)
	}
	if forms := connector.ResourceForms(ResourceActionContext{}, domain.ExternalResource{Kind: "auth_file", ExternalID: "auth"}); len(forms) != 0 {
		t.Fatalf("unrelated resource exposed parameterized forms: %+v", forms)
	}
}

func TestCLIProxyAPIConfigurationFormPreviewAndStrictValidation(t *testing.T) {
	fixture := &cpaConfigFixture{values: cpaTestConfigurationValues()}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()
	connector := CLIProxyAPI{}
	resource := domain.ExternalResource{Kind: "cli_config", ExternalID: "configuration", DisplayName: "CLIProxyAPI configuration"}
	credential := Credential{"management_key": "management-secret"}

	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm)
	if err != nil {
		t.Fatal(err)
	}
	if form.ID != cpaConfigurationForm || len(form.Fields) != len(cpaSafeConfigFields) || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(form.Revision) {
		t.Fatalf("unexpected configuration form: %+v", form)
	}
	wantTypes := map[string]string{
		"usageStatisticsEnabled": "boolean", "requestRetry": "integer", "maxRetryIntervalSeconds": "integer",
		"forceModelPrefix": "boolean", "websocketAuth": "boolean", "routingStrategy": "select",
		"quotaSwitchProject": "boolean", "quotaSwitchPreviewModel": "boolean",
	}
	for _, field := range form.Fields {
		if wantTypes[field.ID] != field.Type || !field.Required {
			t.Fatalf("unexpected form field schema: %+v", field)
		}
		if field.ID == "requestRetry" && (field.Min == nil || *field.Min != 0 || field.Max == nil || *field.Max != 10) {
			t.Fatalf("request retry bounds are missing: %+v", field)
		}
		if field.ID == "maxRetryIntervalSeconds" && (field.Min == nil || *field.Min != 0 || field.Max == nil || *field.Max != 3600) {
			t.Fatalf("retry interval bounds are missing: %+v", field)
		}
	}
	serialized, err := json.Marshal(form)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), "management-secret") {
		t.Fatal("configuration form leaked the management key")
	}

	desired := cpaCloneValues(form.Values)
	desired["requestRetry"] = float64(5)
	desired["routingStrategy"] = "fill-first"
	preview, err := connector.PreviewResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: desired},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Changed || !slices.Equal(preview.ChangedFields, []string{"requestRetry", "routingStrategy"}) {
		t.Fatalf("unexpected configuration preview: %+v", preview)
	}
	fixture.mu.Lock()
	if len(fixture.writes) != 0 {
		t.Fatalf("preview performed writes: %v", fixture.writes)
	}
	fixture.mu.Unlock()

	invalid := cpaCloneValues(form.Values)
	invalid["requestRetry"] = 11
	if _, err := connector.PreviewResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: invalid},
	); err == nil || !strings.Contains(err.Error(), "0 to 10") {
		t.Fatalf("expected bounded retry validation, got %v", err)
	}
	invalid = cpaCloneValues(form.Values)
	invalid["routingStrategy"] = "random"
	if _, err := connector.PreviewResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: invalid},
	); err == nil || !strings.Contains(err.Error(), "round-robin") {
		t.Fatalf("expected routing strategy enum validation, got %v", err)
	}
	invalid = cpaCloneValues(form.Values)
	invalid["path"] = "/v0/management/config"
	if _, err := connector.PreviewResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: invalid},
	); err == nil || !strings.Contains(err.Error(), "exactly") {
		t.Fatalf("expected unknown field rejection, got %v", err)
	}
}

func TestCLIProxyAPIConfigurationExecuteUsesFixedPUTsAndVerifiesEachField(t *testing.T) {
	fixture := &cpaConfigFixture{values: cpaTestConfigurationValues()}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()
	connector := CLIProxyAPI{}
	resource := domain.ExternalResource{Kind: "cli_config", ExternalID: "configuration"}
	credential := Credential{"management_key": "management-secret"}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm)
	if err != nil {
		t.Fatal(err)
	}
	desired := cpaCloneValues(form.Values)
	desired["usageStatisticsEnabled"] = false
	desired["requestRetry"] = float64(4)
	desired["maxRetryIntervalSeconds"] = json.Number("60")
	desired["routingStrategy"] = "fill-first"

	result, err := connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: desired},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.HTTPStatus != http.StatusOK || result.OneTimeSecret != "" {
		t.Fatalf("unexpected configuration execution: %+v", result)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	wantWrites := []string{
		"/v0/management/usage-statistics-enabled",
		"/v0/management/request-retry",
		"/v0/management/max-retry-interval",
		"/v0/management/routing/strategy",
	}
	if !slices.Equal(fixture.writes, wantWrites) {
		t.Fatalf("configuration writes = %v, want %v", fixture.writes, wantWrites)
	}
	if fixture.values["usageStatisticsEnabled"] != false || fixture.values["requestRetry"] != int64(4) || fixture.values["maxRetryIntervalSeconds"] != int64(60) || fixture.values["routingStrategy"] != "fill-first" {
		t.Fatalf("configuration state was not updated safely: %#v", fixture.values)
	}
}

func TestCLIProxyAPIConfigurationRejectsStaleRevisionBeforeWrite(t *testing.T) {
	fixture := &cpaConfigFixture{values: cpaTestConfigurationValues()}
	server := httptest.NewServer(fixture.handler(t))
	defer server.Close()
	connector := CLIProxyAPI{}
	resource := domain.ExternalResource{Kind: "cli_config", ExternalID: "configuration"}
	credential := Credential{"management_key": "management-secret"}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm)
	if err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	fixture.values["requestRetry"] = int64(6)
	fixture.mu.Unlock()
	desired := cpaCloneValues(form.Values)
	desired["requestRetry"] = int64(5)
	_, err = connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaConfigurationForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: desired},
	)
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if len(fixture.writes) != 0 {
		t.Fatalf("stale mutation performed writes: %v", fixture.writes)
	}
}

func TestCLIProxyAPIClientKeyCreateGeneratesAndReturnsOneTimeSecret(t *testing.T) {
	var mu sync.Mutex
	keys := []string{"existing-client-key"}
	var patchedKey string
	patches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer management-secret" {
			t.Error("missing management bearer token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/v0/management/api-keys" {
			t.Errorf("unexpected API key path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": append([]string(nil), keys...)})
		case http.MethodPatch:
			patches++
			if r.URL.RawQuery != "" {
				t.Errorf("create used a query: %q", r.URL.RawQuery)
			}
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body) != 2 || string(body["old"]) != `""` || len(body["new"]) == 0 {
				t.Errorf("unexpected create body: %#v", body)
			}
			if err := json.Unmarshal(body["new"], &patchedKey); err != nil {
				t.Error(err)
			}
			keys = append(keys, patchedKey)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		default:
			t.Errorf("unsafe API key method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	connector := CLIProxyAPI{}
	resource := domain.ExternalResource{Kind: "cli_config", ExternalID: "configuration"}
	credential := Credential{"management_key": "management-secret"}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyCreateForm)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := connector.PreviewResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyCreateForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "create"}},
	)
	if err != nil || !preview.Changed || preview.After["clientKeyCount"] != 2 {
		t.Fatalf("unexpected create preview: preview=%+v err=%v", preview, err)
	}
	mu.Lock()
	if patches != 0 {
		t.Fatalf("preview created a key")
	}
	mu.Unlock()
	result, err := connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyCreateForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "create"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(result.OneTimeSecret)
	if err != nil || len(decoded) != cpaGeneratedKeyBytes {
		t.Fatalf("generated key is not 32 random bytes: length=%d err=%v", len(decoded), err)
	}
	clear(decoded)
	mu.Lock()
	if patches != 1 || patchedKey != result.OneTimeSecret || keys[len(keys)-1] != result.OneTimeSecret {
		t.Fatalf("unexpected created key state: patches=%d", patches)
	}
	mu.Unlock()
	updatedForm, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyCreateForm)
	if err != nil {
		t.Fatal(err)
	}
	safeForm, _ := json.Marshal(updatedForm)
	if strings.Contains(string(safeForm), result.OneTimeSecret) || updatedForm.Revision == form.Revision {
		t.Fatal("created key leaked from a later form or did not change revision")
	}
}

func TestCLIProxyAPIClientKeyLifecycleUsesFreshIndexWithoutRawQuery(t *testing.T) {
	for _, operation := range []string{"rotate", "delete"} {
		t.Run(operation, func(t *testing.T) {
			var mu sync.Mutex
			keys := []string{"first-client-key", "target-client-key", "last-client-key"}
			var patchBody []byte
			deleteQueries := make([]string, 0, 1)
			var generated string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v0/management/api-keys" {
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch r.Method {
				case http.MethodGet:
					_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": append([]string(nil), keys...)})
				case http.MethodPatch:
					if r.URL.RawQuery != "" {
						t.Errorf("rotate create used query %q", r.URL.RawQuery)
					}
					patchBody, _ = io.ReadAll(r.Body)
					var body struct {
						Old *string `json:"old"`
						New *string `json:"new"`
					}
					if err := json.Unmarshal(patchBody, &body); err != nil || body.Old == nil || *body.Old != "" || body.New == nil || *body.New == "" {
						t.Errorf("unexpected staged rotate body %s: %v", patchBody, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					generated = *body.New
					keys = append(keys, generated)
					_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
				case http.MethodDelete:
					deleteQueries = append(deleteQueries, r.URL.RawQuery)
					mutationBody, _ := io.ReadAll(r.Body)
					if r.URL.Query().Get("index") != "1" || len(r.URL.Query()) != 1 {
						t.Errorf("unexpected delete query %q", r.URL.RawQuery)
					}
					if len(mutationBody) != 0 {
						t.Errorf("unexpected delete body %s", mutationBody)
					}
					keys = append(keys[:1], keys[2:]...)
					_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
				default:
					t.Errorf("unsafe lifecycle method %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()
			credential := Credential{"management_key": "management-secret"}
			resource := domain.ExternalResource{
				Kind: "client_key", ExternalID: cpaFingerprintParts("management-secret", "client-key", "target-client-key"), DisplayName: "Client key ****-key",
			}
			connector := CLIProxyAPI{}
			form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm)
			if err != nil {
				t.Fatal(err)
			}
			result, err := connector.ExecuteResourceMutation(
				context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm,
				domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": operation}},
			)
			if err != nil {
				t.Fatal(err)
			}
			if !result.Changed || result.HTTPStatus != http.StatusOK {
				t.Fatalf("unexpected lifecycle result: %+v", result)
			}
			mu.Lock()
			defer mu.Unlock()
			if strings.Contains(strings.Join(deleteQueries, "&"), "target-client-key") || strings.Contains(string(patchBody), "target-client-key") {
				t.Fatalf("lifecycle request leaked the old raw key: queries=%q body=%s", deleteQueries, patchBody)
			}
			if operation == "rotate" {
				if len(patchBody) == 0 || !reflect.DeepEqual(deleteQueries, []string{"index=1"}) || result.OneTimeSecret == "" ||
					result.OneTimeSecret != generated || !reflect.DeepEqual(keys, []string{"first-client-key", "last-client-key", generated}) {
					t.Fatalf("unexpected staged rotate result: result=%+v queries=%q keys=%v", result, deleteQueries, keys)
				}
			} else if len(patchBody) != 0 || !reflect.DeepEqual(deleteQueries, []string{"index=1"}) || result.OneTimeSecret != "" || len(keys) != 2 {
				t.Fatalf("unexpected delete result: result=%+v queries=%q body=%s keys=%d", result, deleteQueries, patchBody, len(keys))
			}
		})
	}
}

func TestCLIProxyAPIClientKeyRotationKeepsOldKeyUntilNewKeyIsVerified(t *testing.T) {
	var mu sync.Mutex
	keys := []string{"first-client-key", "target-client-key"}
	failReads := false
	deleteCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if failReads {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": append([]string(nil), keys...)})
		case http.MethodPatch:
			var body struct {
				Old *string `json:"old"`
				New string  `json:"new"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Old == nil || *body.Old != "" || body.New == "" {
				t.Errorf("unexpected staged create: %+v err=%v", body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			keys = append(keys, body.New)
			failReads = true
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case http.MethodDelete:
			deleteCalls++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	credential := Credential{"management_key": "management-secret"}
	resource := domain.ExternalResource{
		Kind: "client_key", ExternalID: cpaFingerprintParts("management-secret", "client-key", "target-client-key"),
	}
	connector := CLIProxyAPI{}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm)
	if err != nil {
		t.Fatal(err)
	}
	result, err := connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "rotate"}},
	)
	if err == nil || result.OneTimeSecret != "" {
		t.Fatalf("expected new-key verification failure: result=%+v err=%v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if deleteCalls != 0 || len(keys) != 3 || keys[1] != "target-client-key" {
		t.Fatalf("old key was retired before replacement verification: deletes=%d keys=%v", deleteCalls, keys)
	}
}

func TestCLIProxyAPIClientKeyCommandsRejectUnknownInputAndVerifyWrites(t *testing.T) {
	var mu sync.Mutex
	keys := []string{"existing-client-key"}
	patches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": append([]string(nil), keys...)})
		case http.MethodPatch:
			patches++
			// Deliberately acknowledge without applying so post-write verification fails.
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	connector := CLIProxyAPI{}
	credential := Credential{"management_key": "management-secret"}
	configResource := domain.ExternalResource{Kind: "cli_config", ExternalID: "configuration"}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, configResource, cpaClientKeyCreateForm)
	if err != nil {
		t.Fatal(err)
	}
	_, err = connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, configResource, cpaClientKeyCreateForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "create", "key": "user-controlled-key"}},
	)
	if err == nil || !strings.Contains(err.Error(), "only operation") {
		t.Fatalf("expected user-controlled key rejection, got %v", err)
	}
	mu.Lock()
	if patches != 0 {
		t.Fatal("invalid create command reached upstream")
	}
	mu.Unlock()
	result, err := connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, configResource, cpaClientKeyCreateForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "create"}},
	)
	if err == nil || !strings.Contains(err.Error(), "verification") || result.OneTimeSecret != "" {
		t.Fatalf("expected failed verification without secret, result=%+v err=%v", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if patches != 1 {
		t.Fatalf("verified create patch count = %d, want 1", patches)
	}
}

func TestCLIProxyAPIClientKeyLifecycleRejectsStaleRevisionAndCustomValues(t *testing.T) {
	var mu sync.Mutex
	keys := []string{"first-client-key", "target-client-key"}
	mutations := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": append([]string(nil), keys...)})
			return
		}
		mutations++
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}))
	defer server.Close()
	connector := CLIProxyAPI{}
	credential := Credential{"management_key": "management-secret"}
	resource := domain.ExternalResource{
		Kind: "client_key", ExternalID: cpaFingerprintParts("management-secret", "client-key", "target-client-key"),
	}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	keys = append(keys, "concurrently-added-key")
	mu.Unlock()
	_, err = connector.ExecuteResourceMutation(
		context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm,
		domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: map[string]any{"operation": "rotate"}},
	)
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected stale client-key revision conflict, got %v", err)
	}
	fresh, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm)
	if err != nil {
		t.Fatal(err)
	}
	for _, values := range []map[string]any{
		{"operation": "replace"},
		{"operation": "rotate", "value": "user-controlled-key"},
	} {
		if _, err := connector.ExecuteResourceMutation(
			context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, cpaClientKeyLifecycleForm,
			domain.ResourceMutationRequest{ExpectedRevision: fresh.Revision, Values: values},
		); err == nil {
			t.Fatalf("invalid lifecycle values were accepted: %#v", values)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if mutations != 0 {
		t.Fatalf("rejected lifecycle commands reached upstream %d times", mutations)
	}
}

func (fixture *cpaConfigFixture) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer management-secret" {
			t.Error("missing CLIProxyAPI management header")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v0/management/config" {
			t.Error("fixed form must never use the full config endpoint")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		field, ok := cpaTestConfigField(r.URL.Path)
		if !ok {
			t.Errorf("unexpected configuration path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{field.ResponseKey: fixture.values[field.Attribute]})
		case http.MethodPut:
			if r.URL.RawQuery != "" {
				t.Errorf("configuration write used query %q", r.URL.RawQuery)
			}
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(body) != 1 || len(body["value"]) == 0 {
				t.Errorf("configuration write was not a strict value body: %#v", body)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var value any
			switch field.ValueKind {
			case cpaConfigBool:
				var typed bool
				if err := json.Unmarshal(body["value"], &typed); err != nil {
					t.Error(err)
				}
				value = typed
			case cpaConfigInteger:
				var typed int64
				if err := json.Unmarshal(body["value"], &typed); err != nil {
					t.Error(err)
				}
				value = typed
			case cpaConfigString:
				var typed string
				if err := json.Unmarshal(body["value"], &typed); err != nil {
					t.Error(err)
				}
				value = typed
			}
			fixture.values[field.Attribute] = value
			fixture.writes = append(fixture.writes, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		default:
			t.Errorf("unsafe configuration method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func cpaTestConfigField(path string) (cpaConfigField, bool) {
	for _, field := range cpaSafeConfigFields {
		if field.Path == path {
			return field, true
		}
	}
	return cpaConfigField{}, false
}

func cpaTestConfigurationValues() map[string]any {
	return map[string]any{
		"usageStatisticsEnabled":  true,
		"requestRetry":            int64(3),
		"maxRetryIntervalSeconds": int64(30),
		"forceModelPrefix":        false,
		"websocketAuth":           true,
		"routingStrategy":         "round-robin",
		"quotaSwitchProject":      true,
		"quotaSwitchPreviewModel": false,
	}
}
