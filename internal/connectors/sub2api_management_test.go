package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestSub2APIAccountGroupsFormPreviewsAndWritesAllowlistedPayload(t *testing.T) {
	currentGroups := []int64{1}
	checkCalls := 0
	putCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "admin-secret" {
			t.Fatal("missing admin credential")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/accounts/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"id": 42, "name": "Managed", "platform": "claude", "status": "active",
					"group_ids":   currentGroups,
					"credentials": map[string]any{"access_token": "must-not-surface"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/groups/all":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"id": 1, "name": "Primary", "status": "active"},
					{"id": 2, "name": "Overflow", "status": "active"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/accounts/check-mixed-channel":
			checkCalls++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if len(payload) != 3 || payload["platform"] != "claude" || payload["account_id"] != float64(42) {
				t.Fatalf("unexpected precheck body: %#v", payload)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"has_risk": false}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/accounts/42":
			putCalls++
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if len(payload) != 1 {
				t.Fatalf("write body escaped allowlist: %#v", payload)
			}
			values, ok := payload["group_ids"].([]any)
			if !ok || !reflect.DeepEqual(values, []any{float64(1), float64(2)}) {
				t.Fatalf("unexpected group_ids: %#v", payload["group_ids"])
			}
			currentGroups = []int64{1, 2}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": 42}})
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	connector := Sub2API{}
	target := Target{BaseURL: server.URL}
	credential := Credential{"api_key": "admin-secret"}
	resource := domain.ExternalResource{Kind: "account", ExternalID: "42", DisplayName: "Managed"}
	form, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, resource, sub2APIAccountGroupsForm)
	if err != nil {
		t.Fatal(err)
	}
	encodedForm, _ := json.Marshal(form)
	if string(encodedForm) == "" || containsSensitiveJSON(encodedForm, "must-not-surface") {
		t.Fatalf("form exposed credentials: %s", encodedForm)
	}
	request := domain.ResourceMutationRequest{
		ExpectedRevision: form.Revision,
		Values:           map[string]any{"groupIds": []string{"2", "1", "2"}},
	}
	preview, err := connector.PreviewResourceMutation(context.Background(), target, credential, ResourceActionContext{}, resource, sub2APIAccountGroupsForm, request)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Changed || preview.Impact["mixedChannelCheck"] != "passed" {
		t.Fatalf("unexpected preview: %#v", preview)
	}
	response, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, resource, sub2APIAccountGroupsForm, request)
	if err != nil {
		t.Fatal(err)
	}
	if !response.Changed || putCalls != 1 || checkCalls < 2 {
		t.Fatalf("unexpected execution: response=%#v prechecks=%d puts=%d", response, checkCalls, putCalls)
	}
}

func TestSub2APIMixedChannelRiskBlocksAccountGroupMutation(t *testing.T) {
	for _, data := range []map[string]any{
		{"has_risk": true, "risk_details": []string{"must-not-surface"}},
		{},
	} {
		t.Run(func() string {
			if len(data) == 0 {
				return "missing_has_risk"
			}
			return "reported_risk"
		}(), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/admin/accounts/check-mixed-channel" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
			}))
			defer server.Close()

			client, err := newRemoteClient(testTarget(server))
			if err != nil {
				t.Fatal(err)
			}
			err = checkSub2APIMixedChannel(
				context.Background(), client, map[string]string{"x-api-key": "admin-secret"},
				sub2APIAccount{ID: 42, Platform: "claude"}, []int64{1, 2},
			)
			if err == nil || containsSensitiveJSON([]byte(err.Error()), "must-not-surface") {
				t.Fatalf("unsafe mixed-channel result: %v", err)
			}
		})
	}
}

func containsSensitiveJSON(value []byte, needle string) bool {
	for index := 0; index+len(needle) <= len(value); index++ {
		if string(value[index:index+len(needle)]) == needle {
			return true
		}
	}
	return false
}
