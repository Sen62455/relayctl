package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestSub2APITenantBalanceQuotaAndKeyFormsUseApprovedClosedWrites(t *testing.T) {
	var mu sync.Mutex
	balance := 10.0
	rpm := 60
	keyGroup := int64(1)
	quotaDaily := 5.0
	quotaMonthly := 20.0
	writes := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "admin-secret" {
			t.Fatal("missing Sub2API administrator key")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users/5":
			mu.Lock()
			currentBalance, currentRPM := balance, rpm
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": 5, "username": "tenant", "status": "active", "balance": currentBalance, "rpm_limit": currentRPM}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/5/balance":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body) != 3 || body["operation"] != "add" || body["balance"] != 2.5 || body["notes"] != "RelayCtl approved balance change" {
				t.Fatalf("balance write escaped allowlist: %#v", body)
			}
			mu.Lock()
			writes["balance"]++
			balance += 2.5
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": 5}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users/5/platform-quotas":
			mu.Lock()
			daily, monthly := quotaDaily, quotaMonthly
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"platform_quotas": []map[string]any{{"platform": "openai", "daily_limit_usd": daily, "monthly_limit_usd": monthly}}}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/users/5/platform-quotas":
			var body struct {
				Quotas []map[string]any `json:"quotas"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.Quotas) != 1 || len(body.Quotas[0]) != 4 || body.Quotas[0]["platform"] != "openai" || body.Quotas[0]["daily_limit_usd"] != 10.0 || body.Quotas[0]["weekly_limit_usd"] != nil || body.Quotas[0]["monthly_limit_usd"] != 30.0 {
				t.Fatalf("quota replacement escaped allowlist: %#v", body.Quotas)
			}
			mu.Lock()
			writes["quota"]++
			quotaDaily, quotaMonthly = 10, 30
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"platform_quotas": body.Quotas}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users/5/api-keys":
			mu.Lock()
			group := keyGroup
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []map[string]any{{"id": 9, "user_id": 5, "key": "full-key-must-not-surface", "name": "ops", "status": "active", "group_id": group}}, "total": 1, "page": 1, "page_size": 100, "pages": 1}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/groups/all":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{{"id": 1, "name": "Primary", "status": "active"}, {"id": 2, "name": "Overflow", "status": "active"}}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/api-keys/9":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body, map[string]any{"group_id": float64(2)}) {
				t.Fatalf("API key write escaped allowlist: %#v", body)
			}
			mu.Lock()
			writes["key"]++
			keyGroup = 2
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"api_key": map[string]any{"id": 9}}})
		default:
			t.Fatalf("unexpected Sub2API request %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	connector := Sub2API{}
	target := testTarget(server)
	credential := Credential{"api_key": "admin-secret"}
	userResource := domain.ExternalResource{Kind: domain.TenantResourceUser, ExternalID: "5"}
	forms := connector.ResourceForms(ResourceActionContext{Capabilities: []string{CapabilitySub2APIUserBalanceWrite}}, userResource)
	if len(forms) != 1 || forms[0].ID != sub2APIUserBalanceForm || !forms[0].RequiresApproval {
		t.Fatalf("unexpected Sub2API balance forms: %+v", forms)
	}
	balanceForm, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, userResource, sub2APIUserBalanceForm)
	if err != nil {
		t.Fatal(err)
	}
	balanceRequest := domain.ResourceMutationRequest{ExpectedRevision: balanceForm.Revision, Values: map[string]any{"mode": "add", "amountUsd": 2.5}}
	if _, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, userResource, sub2APIUserBalanceForm, balanceRequest); err != nil {
		t.Fatal(err)
	}

	quotaForm, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, userResource, sub2APIPlatformQuotaPrefix+"openai")
	if err != nil {
		t.Fatal(err)
	}
	quotaRequest := domain.ResourceMutationRequest{ExpectedRevision: quotaForm.Revision, Values: map[string]any{"dailyLimitUsd": 10.0, "weeklyLimitUsd": "", "monthlyLimitUsd": 30.0}}
	preview, err := connector.PreviewResourceMutation(context.Background(), target, credential, ResourceActionContext{}, userResource, sub2APIPlatformQuotaPrefix+"openai", quotaRequest)
	if err != nil || !preview.Changed || preview.Impact["replacementScope"] != "all-user-platform-quotas" {
		t.Fatalf("unexpected quota preview: %+v err=%v", preview, err)
	}
	if _, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, userResource, sub2APIPlatformQuotaPrefix+"openai", quotaRequest); err != nil {
		t.Fatal(err)
	}

	keyResource := domain.ExternalResource{Kind: domain.TenantResourceToken, ExternalID: "9", Attributes: map[string]any{"tenantExternalId": "5"}}
	keyForm, err := connector.GetResourceForm(context.Background(), target, credential, ResourceActionContext{}, keyResource, sub2APIKeyGroupForm)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(keyForm)
	if strings.Contains(string(encoded), "full-key-must-not-surface") || !keyForm.RequiresApproval {
		t.Fatalf("API key form leaked a full key or skipped approval: %s", encoded)
	}
	keyRequest := domain.ResourceMutationRequest{ExpectedRevision: keyForm.Revision, Values: map[string]any{"groupId": "2"}}
	if _, err := connector.ExecuteResourceMutation(context.Background(), target, credential, ResourceActionContext{}, keyResource, sub2APIKeyGroupForm, keyRequest); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if writes["balance"] != 1 || writes["quota"] != 1 || writes["key"] != 1 || balance != 12.5 || quotaDaily != 10 || quotaMonthly != 30 || keyGroup != 2 {
		t.Fatalf("unexpected tenant writes: writes=%v balance=%f quotas=%f/%f keyGroup=%d", writes, balance, quotaDaily, quotaMonthly, keyGroup)
	}
}
