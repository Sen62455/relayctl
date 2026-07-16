package connectors

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSub2APICollectResourcesPaginatesAndAllowlistsFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/admin/groups/all" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path != "/api/v1/admin/accounts" {
			http.NotFound(w, r)
		}
		if r.Header.Get("x-api-key") != "test-admin" {
			t.Fatal("missing x-api-key")
		}
		page := r.URL.Query().Get("page")
		if page == "1" {
			w.Header().Set("ETag", `"page-one"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items": []map[string]any{{
						"id": 2, "name": "Beta", "platform": "anthropic", "type": "oauth",
						"status": "active", "schedulable": true, "group_ids": []int{1, 2},
						"credentials": map[string]string{"access_token": "must-not-persist"},
						"extra":       map[string]string{"cookie": "must-not-persist"},
					}},
					"total": 2, "page": 1, "page_size": 100, "pages": 2,
				},
			})
			return
		}
		if page != "2" {
			t.Fatalf("unexpected page %q", page)
		}
		if r.Header.Get("If-None-Match") != "" {
			t.Fatal("page-specific ETag was incorrectly reused for page 2")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"items": []map[string]any{{
					"id": 1, "name": "Alpha", "platform": "openai", "type": "apikey",
					"status": "disabled", "schedulable": false, "group_ids": []int{},
				}},
				"total": 2, "page": 2, "page_size": 100, "pages": 2,
			},
		})
	}))
	defer server.Close()

	collection, err := (Sub2API{}).CollectResources(
		context.Background(),
		testTarget(server),
		Credential{"api_key": "test-admin"},
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(collection.Resources) != 2 || collection.Resources[0].ExternalID != "1" || collection.Resources[1].ExternalID != "2" {
		t.Fatalf("unexpected resources: %+v", collection.Resources)
	}
	if collection.ETag != "" {
		t.Fatalf("multi-page collection must not retain a page-specific ETag, got %q", collection.ETag)
	}
	serialized, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	value := strings.ToLower(string(serialized))
	for _, forbidden := range []string{"must-not-persist", "credentials", "access_token", "cookie", `"extra"`} {
		if strings.Contains(value, forbidden) {
			t.Fatalf("collection leaked forbidden field %q: %s", forbidden, serialized)
		}
	}
	attributes := collection.Resources[1].Attributes
	if attributes["platform"] != "anthropic" || attributes["accountType"] != "oauth" || attributes["groupCount"] != 2 {
		t.Fatalf("unexpected allowlisted attributes: %#v", attributes)
	}
}

func TestSub2APICollectorsHonorETagAndNormalizeUsage(t *testing.T) {
	var accountCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			accountCalls++
			if r.Header.Get("If-None-Match") != `"accounts-v1"` {
				t.Fatalf("unexpected account ETag %q", r.Header.Get("If-None-Match"))
			}
			w.WriteHeader(http.StatusNotModified)
		case "/api/v1/admin/dashboard/snapshot-v2":
			if r.URL.Query().Get("start_date") != "2026-06-15" || r.URL.Query().Get("end_date") != "2026-07-14" {
				t.Fatalf("unexpected usage range: %s", r.URL.RawQuery)
			}
			w.Header().Set("ETag", `"usage-v2"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"trend": []map[string]any{{
						"date": "2026-07-13", "requests": 17,
						"input_tokens": 100, "output_tokens": 40,
						"cache_creation_tokens": 5, "cache_read_tokens": 7,
						"total_tokens": 152, "cost": 1.234567, "actual_cost": 0.75,
					}},
				},
			})
		case "/api/v1/admin/groups/all":
			w.WriteHeader(http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	resources, err := (Sub2API{}).CollectResources(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, `"accounts-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !resources.NotModified || resources.ETag != `"accounts-v1"` || accountCalls != 1 {
		t.Fatalf("unexpected 304 result: %+v", resources)
	}

	from := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
	usage, err := (Sub2API{}).CollectUsage(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, from, to, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ETag != `"usage-v2"` || len(usage.Buckets) != 1 {
		t.Fatalf("unexpected usage result: %+v", usage)
	}
	bucket := usage.Buckets[0]
	if bucket.Attempts != 17 || bucket.CachedTokens != 12 || bucket.TotalTokens != 152 || bucket.CostMicrounits != 1_234_567 {
		t.Fatalf("unexpected normalized bucket: %+v", bucket)
	}
	if bucket.SourceNativeUnits["actualCostMicrounits"] != int64(750_000) {
		t.Fatalf("unexpected native units: %#v", bucket.SourceNativeUnits)
	}
}

func TestSub2APICollectResourcesMergesSafeGroupSummaries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-admin" {
			t.Fatal("missing x-api-key")
		}
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items": []map[string]any{{
						"id": 7, "name": "Account Seven", "platform": "openai", "type": "oauth",
						"status": "active", "schedulable": true, "group_ids": []int64{2, 2, -1, 1},
					}},
					"total": 1, "page": 1, "page_size": 100, "pages": 1,
				},
			})
		case "/api/v1/admin/groups/all":
			if r.URL.Query().Get("include_inactive") != "true" {
				t.Fatalf("inactive groups were not requested: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{{
					"id": 1, "name": "Primary", "platform": "openai", "status": "active",
					"rate_multiplier": 1.25, "is_exclusive": true, "subscription_type": "standard",
					"account_count": 4, "active_account_count": 3, "rate_limited_account_count": 1,
					"sort_order": 2, "updated_at": "2026-07-14T02:03:04Z",
					"description":    "private-description-must-not-persist",
					"model_routing":  map[string]any{"private-model-must-not-persist": []int{7}},
					"account_groups": []map[string]any{{"credentials": map[string]string{"refresh_token": "must-not-persist"}}},
				}},
			})
		case "/api/v1/admin/groups/usage-summary":
			if r.URL.Query().Get("timezone") != "UTC" {
				t.Fatalf("unexpected group usage timezone: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"group_id": 1, "today_cost": 1.25, "total_cost": 12.5},
					{"group_id": 999, "today_cost": 100, "total_cost": 1000},
				},
			})
		case "/api/v1/admin/groups/capacity-summary":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{{
					"group_id": 1, "concurrency_used": 2, "concurrency_max": 10,
					"sessions_used": 3, "sessions_max": 20, "rpm_used": 4, "rpm_max": 30,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	collection, err := (Sub2API{}).CollectResources(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, "",
	)
	if err != nil {
		t.Fatal(err)
	}
	if collection.Kind != "account" || len(collection.Kinds) != 2 || collection.Kinds[0] != "account" || collection.Kinds[1] != "group" {
		t.Fatalf("unexpected collection kinds: kind=%q kinds=%v", collection.Kind, collection.Kinds)
	}
	if len(collection.Resources) != 2 || collection.Resources[0].Kind != "account" || collection.Resources[1].Kind != "group" {
		t.Fatalf("unexpected mixed resources: %+v", collection.Resources)
	}
	accountGroupIDs, ok := collection.Resources[0].Attributes["groupIds"].([]int64)
	if !ok || len(accountGroupIDs) != 2 || accountGroupIDs[0] != 2 || accountGroupIDs[1] != 1 {
		t.Fatalf("unexpected normalized account group IDs: %#v", collection.Resources[0].Attributes["groupIds"])
	}
	group := collection.Resources[1]
	if group.ExternalID != "1" || group.DisplayName != "Primary" || group.Status != "active" {
		t.Fatalf("unexpected group identity: %+v", group)
	}
	wantAttributes := map[string]any{
		"accountCount":        int64(4),
		"todayCostMicrounits": int64(1_250_000),
		"totalCostMicrounits": int64(12_500_000),
		"concurrencyUsed":     int64(2),
		"concurrencyMax":      int64(10),
		"sessionsUsed":        int64(3),
		"sessionsMax":         int64(20),
		"rpmUsed":             int64(4),
		"rpmMax":              int64(30),
	}
	for key, want := range wantAttributes {
		if got := group.Attributes[key]; got != want {
			t.Fatalf("unexpected group attribute %s: got %#v want %#v", key, got, want)
		}
	}
	serialized, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	value := strings.ToLower(string(serialized))
	for _, forbidden := range []string{
		"private-description-must-not-persist", "private-model-must-not-persist", "must-not-persist",
		"model_routing", "account_groups", "credentials", "refresh_token",
	} {
		if strings.Contains(value, forbidden) {
			t.Fatalf("collection leaked forbidden group field %q: %s", forbidden, serialized)
		}
	}
}

func TestSub2APICollectResourcesDowngradesUnavailableGroupEnhancements(t *testing.T) {
	tests := []struct {
		name            string
		unavailablePath string
		status          int
		wantGroups      int
	}{
		{name: "groups not found", unavailablePath: "/api/v1/admin/groups/all", status: http.StatusNotFound, wantGroups: 0},
		{name: "groups method not allowed", unavailablePath: "/api/v1/admin/groups/all", status: http.StatusMethodNotAllowed, wantGroups: 0},
		{name: "usage not found", unavailablePath: "/api/v1/admin/groups/usage-summary", status: http.StatusNotFound, wantGroups: 1},
		{name: "capacity method not allowed", unavailablePath: "/api/v1/admin/groups/capacity-summary", status: http.StatusMethodNotAllowed, wantGroups: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tt.unavailablePath {
					w.WriteHeader(tt.status)
					return
				}
				switch r.URL.Path {
				case "/api/v1/admin/accounts":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": map[string]any{
							"items": []map[string]any{{"id": 1, "name": "Account", "status": "active"}},
							"total": 1, "page": 1, "page_size": 100, "pages": 1,
						},
					})
				case "/api/v1/admin/groups/all":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": []map[string]any{{"id": 2, "name": "Group", "status": "active", "rate_multiplier": 1}},
					})
				case "/api/v1/admin/groups/usage-summary", "/api/v1/admin/groups/capacity-summary":
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": []map[string]any{}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			collection, err := (Sub2API{}).CollectResources(
				context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, "",
			)
			if err != nil {
				t.Fatal(err)
			}
			groups := 0
			accounts := 0
			for _, resource := range collection.Resources {
				switch resource.Kind {
				case "account":
					accounts++
				case "group":
					groups++
				}
			}
			if accounts != 1 || groups != tt.wantGroups {
				t.Fatalf("unexpected degraded resources: accounts=%d groups=%d collection=%+v", accounts, groups, collection)
			}
		})
	}
}

func TestSub2APICollectResourcesRefreshesGroupsWhenAccountsNotModified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			if r.Header.Get("If-None-Match") != `"accounts-v1"` {
				t.Fatalf("unexpected account ETag %q", r.Header.Get("If-None-Match"))
			}
			w.WriteHeader(http.StatusNotModified)
		case "/api/v1/admin/groups/all":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{{"id": 3, "name": "Changed Group", "status": "active", "rate_multiplier": 1}},
			})
		case "/api/v1/admin/groups/usage-summary", "/api/v1/admin/groups/capacity-summary":
			w.WriteHeader(http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	collection, err := (Sub2API{}).CollectResources(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, `"accounts-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if collection.NotModified || collection.ETag != `"accounts-v1"` || len(collection.Kinds) != 1 || collection.Kinds[0] != "group" {
		t.Fatalf("unexpected group-only refresh metadata: %+v", collection)
	}
	if len(collection.Resources) != 1 || collection.Resources[0].Kind != "group" || collection.Resources[0].ExternalID != "3" {
		t.Fatalf("unexpected group-only refresh resources: %+v", collection.Resources)
	}
}

func TestSub2APICollectResourcesRejectsNonCompatibilityEnhancementFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/admin/accounts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"items": []map[string]any{}, "total": 0, "page": 1, "page_size": 100, "pages": 1},
			})
		case "/api/v1/admin/groups/all":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{{"id": 1, "name": "Group", "rate_multiplier": 1}},
			})
		case "/api/v1/admin/groups/usage-summary":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	_, err := (Sub2API{}).CollectResources(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, "",
	)
	if err == nil || !strings.Contains(err.Error(), "collect Sub2API group usage") {
		t.Fatalf("expected non-compatibility enhancement failure, got %v", err)
	}
}

func TestSub2APICollectResourcesRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes+1)))
	}))
	defer server.Close()

	_, err := (Sub2API{}).CollectResources(
		context.Background(), testTarget(server), Credential{"api_key": "test-admin"}, "",
	)
	if err == nil || !strings.Contains(err.Error(), "2 MiB") {
		t.Fatalf("expected response limit error, got %v", err)
	}
}
