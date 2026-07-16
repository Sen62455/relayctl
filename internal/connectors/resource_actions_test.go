package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestNewAPIResourceActionsUseOfficialSingleChannelRoutes(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer admin-token" || r.Header.Get("New-Api-User") != "1" {
			t.Fatal("missing NewAPI management headers")
		}
		switch r.URL.Path {
		case "/api/channel/42/status":
			if r.Method != http.MethodPost {
				t.Fatalf("status method = %s", r.Method)
			}
			var body map[string]int
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["status"] != 2 {
				t.Fatalf("unexpected status body: %#v err=%v", body, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": true})
		case "/api/channel/test/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "time": 0.123})
		case "/api/channel/update_balance/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "balance": 12.5})
		default:
			t.Fatalf("unexpected NewAPI action path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	connector := NewAPI{}
	resource := domain.ExternalResource{
		Kind:       "channel",
		ExternalID: "42",
		Attributes: map[string]any{"enabled": true, "channelType": 1, "multiKey": false},
	}
	actions := connector.ResourceActions(ResourceActionContext{}, resource)
	for _, expected := range []string{actionDisable, actionTestConnection, actionRefreshBalance} {
		if !hasResourceAction(actions, expected) {
			t.Fatalf("missing action %q in %+v", expected, actions)
		}
	}
	credential := Credential{"access_token": "admin-token", "user_id": "1"}
	statusResult, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, actionDisable)
	if err != nil || statusResult.Result.Changed == nil || !*statusResult.Result.Changed {
		t.Fatalf("unexpected disable result: %+v err=%v", statusResult, err)
	}
	testResult, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, actionTestConnection)
	if err != nil || testResult.Result.LatencyMS == nil || *testResult.Result.LatencyMS != 123 {
		t.Fatalf("unexpected test result: %+v err=%v", testResult, err)
	}
	balanceResult, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), credential, ResourceActionContext{}, resource, actionRefreshBalance)
	if err != nil || balanceResult.Result.Balance == nil || *balanceResult.Result.Balance != 12.5 ||
		balanceResult.Result.BalanceUnit != "USD" || balanceResult.Result.BalanceUSD == nil || *balanceResult.Result.BalanceUSD != 12.5 {
		t.Fatalf("unexpected balance result: %+v err=%v", balanceResult, err)
	}
	if requests.Load() != 3 {
		t.Fatalf("requests = %d, want 3", requests.Load())
	}
}

func TestNewAPIMultiKeyBalanceAndArbitraryActionAreBlocked(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	resource := domain.ExternalResource{
		Kind:       "channel",
		ExternalID: "7",
		Attributes: map[string]any{"enabled": true, "channelType": 1, "multiKey": true},
	}
	connector := NewAPI{}
	if hasResourceAction(connector.ResourceActions(ResourceActionContext{}, resource), actionRefreshBalance) {
		t.Fatal("multi-key channel exposed unsupported balance action")
	}
	_, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), Credential{"access_token": "x", "user_id": "1"}, ResourceActionContext{}, resource, "delete")
	if err == nil || requests.Load() != 0 {
		t.Fatalf("arbitrary action reached upstream: requests=%d err=%v", requests.Load(), err)
	}
}

func TestNewAPIBalancePreservesNonUSDCurrency(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/channel/update_balance/43" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "balance": 88.5})
	}))
	defer server.Close()

	resource := domain.ExternalResource{
		Kind:       "channel",
		ExternalID: "43",
		Attributes: map[string]any{"enabled": true, "channelType": 43, "multiKey": false},
	}
	result, err := (NewAPI{}).ExecuteResourceAction(
		context.Background(), testTarget(server), Credential{"access_token": "admin-token", "user_id": "1"},
		ResourceActionContext{}, resource, actionRefreshBalance,
	)
	if err != nil || result.Result.Balance == nil || *result.Result.Balance != 88.5 || result.Result.BalanceUnit != "CNY" {
		t.Fatalf("unexpected CNY balance result: %+v err=%v", result, err)
	}
	if result.Result.BalanceUSD != nil {
		t.Fatalf("CNY balance was also exposed as USD: %+v", result.Result)
	}
}

func TestSub2APIResourceActionsKeepStatusAndSchedulingSeparate(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sub-admin" {
			t.Fatal("missing Sub2API admin header")
		}
		seen = append(seen, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "success", "data": map[string]any{"id": 9}})
	}))
	defer server.Close()
	connector := Sub2API{}
	resource := domain.ExternalResource{
		Kind:       "account",
		ExternalID: "9",
		Status:     "active",
		Attributes: map[string]any{"schedulable": true, "accountType": "oauth"},
	}
	actions := connector.ResourceActions(ResourceActionContext{}, resource)
	for _, expected := range []string{actionDisable, actionPauseScheduling, actionRecoverState, actionRefreshCredential} {
		if !hasResourceAction(actions, expected) {
			t.Fatalf("missing action %q in %+v", expected, actions)
		}
	}
	for _, action := range []string{actionDisable, actionPauseScheduling, actionRecoverState, actionRefreshCredential} {
		result, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), Credential{"api_key": "sub-admin"}, ResourceActionContext{}, resource, action)
		if err != nil || result.Result.Changed == nil || !*result.Result.Changed {
			t.Fatalf("action %s result=%+v err=%v", action, result, err)
		}
	}
	want := []string{
		"PUT /api/v1/admin/accounts/9",
		"POST /api/v1/admin/accounts/9/schedulable",
		"POST /api/v1/admin/accounts/9/recover-state",
		"POST /api/v1/admin/accounts/9/refresh",
	}
	if len(seen) != len(want) {
		t.Fatalf("seen routes = %#v", seen)
	}
	for index := range want {
		if seen[index] != want[index] {
			t.Fatalf("route %d = %q, want %q", index, seen[index], want[index])
		}
	}
}

func TestSub2APISetupTokenCanRefreshCredentials(t *testing.T) {
	resource := domain.ExternalResource{
		Kind:       "account",
		ExternalID: "11",
		Status:     "active",
		Attributes: map[string]any{"accountType": "setup-token"},
	}
	if !hasResourceAction((Sub2API{}).ResourceActions(ResourceActionContext{}, resource), actionRefreshCredential) {
		t.Fatal("setup-token account did not expose the official refresh action")
	}
}

func TestSub2APIManagementResponseRequiresExplicitSuccessCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "success"})
	}))
	defer server.Close()

	resource := domain.ExternalResource{
		Kind:       "account",
		ExternalID: "11",
		Status:     "active",
		Attributes: map[string]any{"schedulable": true},
	}
	result, err := (Sub2API{}).ExecuteResourceAction(
		context.Background(), testTarget(server), Credential{"api_key": "sub-admin"},
		ResourceActionContext{}, resource, actionDisable,
	)
	if err == nil || result.Result.Changed != nil {
		t.Fatalf("missing Sub2API success code was accepted: result=%+v err=%v", result, err)
	}
}

func TestDecodedJSONResponseDoesNotRetainSensitivePayload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"credentials": map[string]any{"access_token": "must-not-be-retained"}},
		})
	}))
	defer server.Close()

	client, err := newRemoteClient(testTarget(server))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Code int `json:"code"`
	}
	response, err := client.jsonDecodedResponse(
		context.Background(), http.MethodPost, "/api/v1/admin/accounts/1/recover-state", nil, nil, &envelope,
	)
	if err != nil || envelope.Code != 0 {
		t.Fatalf("decode response: %+v err=%v", envelope, err)
	}
	if response.Body != nil || response.Payload != nil {
		t.Fatalf("sensitive response was retained: body=%q payload=%#v", response.Body, response.Payload)
	}
}

func TestCLIProxyAPIResourceActionsRespectVersionAndResourceSafety(t *testing.T) {
	base := domain.ExternalResource{
		Kind:       "auth_file",
		ExternalID: "fingerprint",
		Attributes: map[string]any{"disabled": false, "runtimeOnly": false, "pluginVirtual": false},
	}
	tests := []struct {
		name           string
		version        string
		attributes     map[string]any
		wantStatus     bool
		wantResetQuota bool
	}{
		{name: "unknown version", version: "", wantStatus: false, wantResetQuota: false},
		{name: "before status", version: "v6.7.17", wantStatus: false, wantResetQuota: false},
		{name: "status introduced", version: "v6.7.18", wantStatus: true, wantResetQuota: false},
		{name: "before reset quota", version: "v7.2.21", wantStatus: true, wantResetQuota: false},
		{name: "reset quota introduced", version: "v7.2.22", wantStatus: true, wantResetQuota: true},
		{name: "runtime only", version: "v7.2.74", attributes: map[string]any{"runtimeOnly": true}, wantStatus: false, wantResetQuota: true},
		{name: "plugin virtual", version: "v7.2.74", attributes: map[string]any{"pluginVirtual": true}, wantStatus: false, wantResetQuota: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resource := base
			resource.Attributes = map[string]any{}
			for key, value := range base.Attributes {
				resource.Attributes[key] = value
			}
			for key, value := range test.attributes {
				resource.Attributes[key] = value
			}
			actions := (CLIProxyAPI{}).ResourceActions(ResourceActionContext{InstanceVersion: test.version}, resource)
			if got := hasResourceAction(actions, actionDisable); got != test.wantStatus {
				t.Fatalf("status action = %v, want %v: %+v", got, test.wantStatus, actions)
			}
			if got := hasResourceAction(actions, actionResetQuota); got != test.wantResetQuota {
				t.Fatalf("reset quota action = %v, want %v: %+v", got, test.wantResetQuota, actions)
			}
		})
	}
}

func TestParseCPAVersionRejectsUnknownAndAcceptsReleaseMetadata(t *testing.T) {
	for _, version := range []string{"", "dev", "v7.2", "v7.2.x"} {
		if cpaVersionAtLeast(version, 6, 7, 18) {
			t.Fatalf("unknown version %q was treated as supported", version)
		}
	}
	for _, version := range []string{"v7.2.22", "7.2.22+build", "V7.2.74-dev"} {
		if !cpaVersionAtLeast(version, 7, 2, 22) {
			t.Fatalf("release version %q was not accepted", version)
		}
	}
}

func TestCLIProxyAPIResourceActionResolvesFingerprintServerSide(t *testing.T) {
	const secret = "management-secret"
	identity := "operator.json"
	fingerprint := cpaFingerprintParts(secret, "auth-file", "openai", identity)
	var authListRequests atomic.Int32
	var statusRequests atomic.Int32
	var resetRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Fatal("missing CLIProxyAPI management header")
		}
		switch r.URL.Path {
		case "/v0/management/auth-files":
			authListRequests.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []map[string]any{{
				"id": identity, "auth_index": "auth-17", "provider": "openai", "disabled": false,
			}}})
		case "/v0/management/auth-files/status":
			statusRequests.Add(1)
			var body struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Name != identity || !body.Disabled || r.Method != http.MethodPatch {
				t.Fatalf("unexpected status request: %+v method=%s", body, r.Method)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "disabled": true})
		case "/v0/management/reset-quota":
			resetRequests.Add(1)
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["auth_index"] != "auth-17" {
				t.Fatalf("unexpected reset body: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "auth_index": "auth-17"})
		default:
			t.Fatalf("unexpected CPA action path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	connector := CLIProxyAPI{}
	resource := domain.ExternalResource{
		Kind:       "auth_file",
		ExternalID: fingerprint,
		Attributes: map[string]any{"disabled": false, "runtimeOnly": false},
	}
	actionContext := ResourceActionContext{InstanceVersion: "v7.2.74"}
	for _, action := range []string{actionDisable, actionResetQuota} {
		result, err := connector.ExecuteResourceAction(context.Background(), testTarget(server), Credential{"management_key": secret}, actionContext, resource, action)
		if err != nil || result.Result.Changed == nil || !*result.Result.Changed {
			t.Fatalf("action %s result=%+v err=%v", action, result, err)
		}
	}
	if authListRequests.Load() != 2 || statusRequests.Load() != 1 || resetRequests.Load() != 1 {
		t.Fatalf("unexpected request counts list=%s status=%s reset=%s", strconv.Itoa(int(authListRequests.Load())), strconv.Itoa(int(statusRequests.Load())), strconv.Itoa(int(resetRequests.Load())))
	}
}
