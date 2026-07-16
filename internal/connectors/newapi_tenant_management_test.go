package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestNewAPITenantQuotaAndTokenFormsRequireApprovalAndUseClosedWrites(t *testing.T) {
	var mu sync.Mutex
	userQuota := int64(500_000)
	tokenStatus := 1
	quotaWrites := 0
	statusWrites := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" && (r.Header.Get("Authorization") != "Bearer admin-token" || r.Header.Get("New-Api-User") != "1") {
			t.Fatal("missing NewAPI administrator headers")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 500_000}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/42":
			mu.Lock()
			quota := userQuota
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 42, "username": "tenant", "quota": quota}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/user/manage":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 4 || body["id"] != float64(42) || body["action"] != "add_quota" || body["mode"] != "add" || body["value"] != float64(250_000) {
				t.Fatalf("quota write escaped allowlist: %#v", body)
			}
			mu.Lock()
			quotaWrites++
			userQuota += 250_000
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/token/7":
			mu.Lock()
			status := tokenStatus
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
				"id": 7, "user_id": 1, "key": "full-token-must-not-surface", "status": status, "name": "ops",
				"expired_time": -1, "remain_quota": 500_000, "unlimited_quota": false,
				"model_limits_enabled": false, "model_limits": "", "allow_ips": "", "group": "default", "cross_group_retry": false,
			}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/token/" && r.URL.Query().Get("status_only") == "true":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 2 || body["id"] != float64(7) || body["status"] != float64(2) {
				t.Fatalf("token status write escaped allowlist: %#v", body)
			}
			mu.Lock()
			statusWrites++
			tokenStatus = 2
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			t.Fatalf("unexpected NewAPI request %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	connector := NewAPI{}
	target := testTarget(server)
	credential := Credential{"access_token": "admin-token", "user_id": "1"}
	userResource := domain.ExternalResource{Kind: domain.TenantResourceUser, ExternalID: "42"}
	forms := connector.ResourceForms(ResourceActionContext{Capabilities: []string{CapabilityNewAPIUserQuotaWrite}}, userResource)
	if len(forms) != 1 || !forms[0].RequiresApproval || forms[0].ID != newAPIUserQuotaForm {
		t.Fatalf("unexpected user tenant forms: %+v", forms)
	}
	userForm, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, userResource, newAPIUserQuotaForm)
	if err != nil {
		t.Fatal(err)
	}
	request := domain.ResourceMutationRequest{ExpectedRevision: userForm.Revision, Values: map[string]any{"mode": "add", "amountUsd": 0.5}}
	preview, err := connector.PreviewResourceMutation(context.Background(), target, credential, ResourceActionContext{}, userResource, newAPIUserQuotaForm, request)
	if err != nil || !preview.Changed || preview.After["amountUsd"] != 1.5 {
		t.Fatalf("unexpected quota preview: %+v err=%v", preview, err)
	}
	if _, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, userResource, newAPIUserQuotaForm, request); err != nil {
		t.Fatal(err)
	}

	tokenResource := domain.ExternalResource{Kind: domain.TenantResourceToken, ExternalID: "7"}
	tokenForm, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, tokenResource, newAPITokenStatusForm)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(tokenForm)
	if strings.Contains(string(encoded), "full-token-must-not-surface") || !tokenForm.RequiresApproval {
		t.Fatalf("token form leaked a raw token or skipped approval: %s", encoded)
	}
	tokenRequest := domain.ResourceMutationRequest{ExpectedRevision: tokenForm.Revision, Values: map[string]any{"status": "2"}}
	if _, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, tokenResource, newAPITokenStatusForm, tokenRequest); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if quotaWrites != 1 || statusWrites != 1 || userQuota != 750_000 || tokenStatus != 2 {
		t.Fatalf("unexpected writes: quota=%d status=%d userQuota=%d tokenStatus=%d", quotaWrites, statusWrites, userQuota, tokenStatus)
	}
}

func TestNewAPITenantMutationRejectsUnknownFieldsBeforeWrite(t *testing.T) {
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 500_000}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 42, "quota": 500_000}})
		case r.Method == http.MethodPost:
			writes++
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	connector := NewAPI{}
	resource := domain.ExternalResource{Kind: domain.TenantResourceUser, ExternalID: "42"}
	credential := Credential{"access_token": "admin-token", "user_id": "1"}
	form, err := connector.GetResourceForm(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, newAPIUserQuotaForm)
	if err != nil {
		t.Fatal(err)
	}
	_, err = connector.ExecuteResourceMutation(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, newAPIUserQuotaForm, domain.ResourceMutationRequest{
		ExpectedRevision: form.Revision,
		Values:           map[string]any{"mode": "override", "amountUsd": 2, "token": "forbidden"},
	})
	if err == nil || writes != 0 {
		t.Fatalf("unknown field reached upstream: writes=%d err=%v", writes, err)
	}
}
