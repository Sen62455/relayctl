package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestCLIProxyAPICollectResourcesBuildsSafeMixedSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer management-secret" {
			t.Fatal("missing CLIProxyAPI management header")
		}
		if r.Header.Get("If-None-Match") != "" {
			t.Fatalf("mixed snapshot sent an unsafe conditional validator %q", r.Header.Get("If-None-Match"))
		}
		switch r.URL.Path {
		case "/v0/management/auth-files":
			w.Header().Set("Date", "Tue, 14 Jul 2026 12:34:56 GMT")
			w.Header().Set("ETag", `"auth-v2"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{{
					"id": "raw-auth-id-must-not-persist", "name": "secret-file-name.json",
					"type": "codex", "provider": "codex", "status": "active",
					"email": "operator@example.com", "project_id": "project-a", "account_type": "oauth",
					"success": 12, "failed": 2, "size": 2048, "priority": 7, "websockets": true,
					"recent_requests": []map[string]any{
						{"time": "12:10-12:20", "success": 3, "failed": 1},
						{"time": "12:20-12:30", "success": 4, "failed": 0},
					},
					"path":          "C:/credentials/must-not-persist.json",
					"account":       "account-secret-must-not-persist",
					"note":          "note-secret-must-not-persist",
					"access_token":  "access-token-must-not-persist",
					"refresh_token": "refresh-token-must-not-persist",
					"cookie":        "cookie-must-not-persist",
					"id_token":      map[string]any{"raw": "id-token-must-not-persist"},
				}},
			})
		case "/v0/management/api-keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"api-keys": []string{"client-secret-12345678"}})
		case "/v0/management/usage-statistics-enabled":
			_ = json.NewEncoder(w).Encode(map[string]any{"usage-statistics-enabled": true})
		case "/v0/management/request-retry":
			_ = json.NewEncoder(w).Encode(map[string]any{"request-retry": 3})
		case "/v0/management/max-retry-interval":
			_ = json.NewEncoder(w).Encode(map[string]any{"max-retry-interval": 30})
		case "/v0/management/force-model-prefix":
			_ = json.NewEncoder(w).Encode(map[string]any{"force-model-prefix": false})
		case "/v0/management/ws-auth":
			_ = json.NewEncoder(w).Encode(map[string]any{"ws-auth": true})
		case "/v0/management/routing/strategy":
			_ = json.NewEncoder(w).Encode(map[string]any{"strategy": "round-robin"})
		case "/v0/management/quota-exceeded/switch-project":
			_ = json.NewEncoder(w).Encode(map[string]any{"switch-project": true})
		case "/v0/management/quota-exceeded/switch-preview-model":
			_ = json.NewEncoder(w).Encode(map[string]any{"switch-preview-model": false})
		case "/v0/management/plugins":
			http.NotFound(w, r)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	collection, err := (CLIProxyAPI{}).CollectResources(
		context.Background(),
		testTarget(server),
		Credential{"management_key": "management-secret"},
		`"auth-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(collection.Kinds, []string{"auth_file", "client_key", "cli_config"}) || collection.ETag != "" || len(collection.Resources) != 3 {
		t.Fatalf("unexpected collection metadata: kinds=%v etag=%q count=%d", collection.Kinds, collection.ETag, len(collection.Resources))
	}
	var resource, clientKey, config domain.ExternalResource
	for _, item := range collection.Resources {
		switch item.Kind {
		case "auth_file":
			resource = item
		case "client_key":
			clientKey = item
		case "cli_config":
			config = item
		}
	}
	if resource.Kind == "" || clientKey.Kind == "" || config.Kind == "" {
		t.Fatalf("mixed snapshot did not contain all resource kinds: %+v", collection.Resources)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(resource.ExternalID) {
		t.Fatalf("auth-file identity was not fingerprinted: %q", resource.ExternalID)
	}
	if resource.DisplayName != "operator@example.com / project-a" || resource.Status != "active" {
		t.Fatalf("unexpected auth-file normalization: name=%q status=%q", resource.DisplayName, resource.Status)
	}
	if resource.Attributes["recentSuccess"] != int64(7) || resource.Attributes["recentFailed"] != int64(1) || resource.Attributes["available"] != true {
		t.Fatalf("unexpected auth-file counters: %#v", resource.Attributes)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(clientKey.ExternalID) || clientKey.DisplayName != "Client key ****5678" {
		t.Fatalf("unexpected client-key normalization: %+v", clientKey)
	}
	if config.Attributes["routingStrategy"] != "round-robin" || config.Attributes["requestRetry"] != int64(3) || config.Attributes["quotaSwitchPreviewModel"] != false {
		t.Fatalf("unexpected CLI config normalization: %#v", config.Attributes)
	}
	availableFields, ok := config.Attributes["availableFields"].([]string)
	if !ok || len(availableFields) != len(cpaSafeConfigFields) {
		t.Fatalf("unexpected available config fields: %#v", config.Attributes["availableFields"])
	}
	serialized, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"raw-auth-id-must-not-persist", "secret-file-name", "credentials/must-not-persist",
		"account-secret", "note-secret", "access-token", "refresh-token", "cookie-must-not-persist", "id-token",
		"client-secret-12345678",
	} {
		if strings.Contains(strings.ToLower(string(serialized)), forbidden) {
			t.Fatal("auth-file collection leaked a forbidden sensitive value")
		}
	}
}

func TestCLIProxyAPICollectResourcesPersistsSafeCPAMPPluginMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		case "/v0/management/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"plugins_enabled": true,
				"plugins_dir":     "C:/secret/plugins",
				"plugins": []map[string]any{{
					"id": "cpa-manager-plus", "path": "C:/secret/plugins/cpamp.dll",
					"configured": true, "registered": true, "enabled": true, "effective_enabled": true,
					"logo": "data:secret", "config_fields": []map[string]any{{"name": "admin_key"}},
					"menus": []map[string]any{{"path": "/cpamp/dashboard", "menu": "CPAMP"}},
					"metadata": map[string]any{
						"name": "CPA Manager Plus", "version": "1.2.3", "author": "router-for-me",
						"github_repository": "https://github.com/example/cpamp", "logo": "secret-logo",
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	collection, err := (CLIProxyAPI{}).CollectResources(context.Background(), testTarget(server), Credential{"management_key": "secret"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(collection.Kinds, []string{"auth_file", "plugin"}) || len(collection.Resources) != 1 {
		t.Fatalf("unexpected plugin snapshot: %+v", collection)
	}
	plugin := collection.Resources[0]
	if plugin.Kind != "plugin" || plugin.Attributes["recognizedCPAMP"] != true || plugin.Status != "active" {
		t.Fatalf("CPAMP plugin was not recognized: %+v", plugin)
	}
	serialized, err := json.Marshal(plugin)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"c:/secret", "admin_key", "secret-logo", "data:secret", "/cpamp/dashboard"} {
		if strings.Contains(strings.ToLower(string(serialized)), forbidden) {
			t.Fatalf("plugin snapshot leaked %q: %s", forbidden, serialized)
		}
	}
}

func TestCLIProxyAPICollectUsageFingerprintsAPIKeysAndBuildsTenMinuteBuckets(t *testing.T) {
	recent := make([]map[string]any, cpaRecentRequestBucketCount)
	for index := range recent {
		recent[index] = map[string]any{"time": "00:00-00:10", "success": 0, "failed": 0}
	}
	recent[18] = map[string]any{"time": "12:20-12:30", "success": 3, "failed": 1}
	recent[19] = map[string]any{"time": "12:30-12:40", "success": 4, "failed": 2}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/management/api-key-usage" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer management-secret" {
			t.Fatal("missing CLIProxyAPI management header")
		}
		w.Header().Set("Date", "Tue, 14 Jul 2026 12:34:56 GMT")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"codex": map[string]any{
				"https://api.openai.example/v1|sk-api-key-must-not-persist": map[string]any{
					"success": 7, "failed": 3, "recent_requests": recent,
				},
			},
		})
	}))
	defer server.Close()

	usage, err := (CLIProxyAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"management_key": "management-secret"},
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC),
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Buckets) != 2 {
		t.Fatalf("usage bucket count = %d, want 2", len(usage.Buckets))
	}
	first := usage.Buckets[0]
	second := usage.Buckets[1]
	if !first.BucketStart.Equal(time.Date(2026, 7, 14, 12, 20, 0, 0, time.UTC)) || !second.BucketStart.Equal(time.Date(2026, 7, 14, 12, 30, 0, 0, time.UTC)) {
		t.Fatalf("unexpected inferred bucket times: %s %s", first.BucketStart, second.BucketStart)
	}
	if first.Attempts != 4 || first.Successes != 3 || first.Errors != 1 || !first.MergeMaxCounters {
		t.Fatalf("unexpected first usage bucket counters: attempts=%d successes=%d errors=%d merge=%v", first.Attempts, first.Successes, first.Errors, first.MergeMaxCounters)
	}
	if second.Attempts != 6 || second.Successes != 4 || second.Errors != 2 {
		t.Fatalf("unexpected second usage bucket counters: attempts=%d successes=%d errors=%d", second.Attempts, second.Successes, second.Errors)
	}
	if first.Dimensions["upstreamHost"] != "api.openai.example" || first.Dimensions["provider"] != "codex" {
		t.Fatalf("unexpected safe dimensions: %#v", first.Dimensions)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}:[0-9]+$`).MatchString(first.SourceKey) {
		t.Fatalf("usage identity was not fingerprinted: %q", first.SourceKey)
	}
	serialized, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), "sk-api-key-must-not-persist") {
		t.Fatal("usage collection leaked a raw API key")
	}
}

func TestCLIProxyAPISensitiveErrorDoesNotEchoAPIKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"sk-error-body-must-not-escape"}`))
	}))
	defer server.Close()

	_, err := (CLIProxyAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"management_key": "management-secret"},
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC),
		"",
	)
	if err == nil {
		t.Fatal("expected sensitive endpoint error")
	}
	if strings.Contains(err.Error(), "sk-error-body-must-not-escape") {
		t.Fatal("sensitive response body escaped through an error")
	}
}

func TestCLIProxyAPICollectResourcesIgnoresAuthFileETagForMixedSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "" {
			t.Fatalf("unexpected conditional validator %q", r.Header.Get("If-None-Match"))
		}
		if r.URL.Path == "/v0/management/auth-files" {
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	collection, err := (CLIProxyAPI{}).CollectResources(
		context.Background(),
		testTarget(server),
		Credential{"management_key": "management-secret"},
		`"auth-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if collection.NotModified || collection.ETag != "" || !reflect.DeepEqual(collection.Kinds, []string{"auth_file"}) {
		t.Fatalf("unexpected mixed snapshot metadata: notModified=%v etag=%q kinds=%v", collection.NotModified, collection.ETag, collection.Kinds)
	}
}

func TestCLIProxyAPICollectResourcesMarksExpandedPluginAuthsWithoutPersistingSourceName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []map[string]any{
				{"id": "virtual-a", "auth_index": "index-a", "name": "plugin-source.json", "provider": "plugin", "status": "active"},
				{"id": "virtual-b", "auth_index": "index-b", "name": "plugin-source.json", "provider": "plugin", "status": "active"},
			}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	collection, err := (CLIProxyAPI{}).CollectResources(
		context.Background(), testTarget(server), Credential{"management_key": "management-secret"}, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(collection.Resources) != 2 {
		t.Fatalf("resources = %d, want 2", len(collection.Resources))
	}
	for _, resource := range collection.Resources {
		if resource.Attributes["pluginVirtual"] != true {
			t.Fatalf("expanded auth was not marked plugin virtual: %+v", resource)
		}
		raw, err := json.Marshal(resource)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "plugin-source.json") || strings.Contains(string(raw), "virtual-a") || strings.Contains(string(raw), "virtual-b") {
			t.Fatalf("plugin source identity escaped normalized resource: %s", raw)
		}
	}
}

func TestCLIProxyAPIClientKeyFingerprintAndMaskAreStable(t *testing.T) {
	key := "client-key-ABCD1234"
	first := cpaFingerprintParts("management-secret", "client-key", key)
	second := cpaFingerprintParts("management-secret", "client-key", key)
	if first != second || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(first) {
		t.Fatalf("client-key fingerprint is not stable: %q %q", first, second)
	}
	if first == cpaFingerprintParts("other-management-secret", "client-key", key) {
		t.Fatal("client-key fingerprint was not keyed by the management secret")
	}
	if got := cpaClientKeyDisplayName(key); got != "Client key ****1234" {
		t.Fatalf("client-key mask = %q", got)
	}
	if got := cpaClientKeyDisplayName("short"); got != "Client key ****" {
		t.Fatalf("short client key was exposed: %q", got)
	}
}

func TestCLIProxyAPICollectResourcesDegradesOptionalEndpoints(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/management/auth-files" {
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
			return
		}
		if r.URL.Path == "/v0/management/api-keys" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	collection, err := (CLIProxyAPI{}).CollectResources(
		context.Background(), testTarget(server), Credential{"management_key": "management-secret"}, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(collection.Kinds, []string{"auth_file"}) || len(collection.Resources) != 0 {
		t.Fatalf("optional endpoints were not omitted cleanly: kinds=%v resources=%+v", collection.Kinds, collection.Resources)
	}
}

func TestCLIProxyAPICollectResourcesRejectsMalformedAndOversizedClientKeys(t *testing.T) {
	tests := []struct {
		name    string
		payload any
		want    string
	}{
		{name: "missing typed field", payload: map[string]any{}, want: "decode CLIProxyAPI api-keys response"},
		{name: "wrong typed field", payload: map[string]any{"api-keys": []any{42}}, want: "decode CLIProxyAPI api-keys response"},
		{name: "too many", payload: map[string]any{"api-keys": make([]string, cpaMaxClientKeys+1)}, want: "too many entries"},
		{name: "key too long", payload: map[string]any{"api-keys": []string{strings.Repeat("x", cpaMaxClientKeyBytes+1)}}, want: "invalid key"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v0/management/auth-files":
					_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
				case "/v0/management/api-keys":
					_ = json.NewEncoder(w).Encode(test.payload)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			_, err := (CLIProxyAPI{}).CollectResources(
				context.Background(), testTarget(server), Credential{"management_key": "management-secret"}, "",
			)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestCLIProxyAPICollectResourcesRejectsMalformedConfigField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		case "/v0/management/api-keys":
			w.WriteHeader(http.StatusNotFound)
		case "/v0/management/usage-statistics-enabled":
			_ = json.NewEncoder(w).Encode(map[string]any{"usage-statistics-enabled": "true"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := (CLIProxyAPI{}).CollectResources(
		context.Background(), testTarget(server), Credential{"management_key": "management-secret"}, "",
	)
	if err == nil || !strings.Contains(err.Error(), "decode CLIProxyAPI configuration response") {
		t.Fatalf("expected malformed config error, got %v", err)
	}
}
