package connectors

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestNewAPICollectResourcesPaginatesAndAllowlistsFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/channel/" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer system-token" || r.Header.Get("New-Api-User") != "1" {
			t.Fatal("missing NewAPI management headers")
		}
		page := r.URL.Query().Get("p")
		if page == "1" {
			w.Header().Set("ETag", `"page-one"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"items": []map[string]any{{
						"id": 10, "name": "Sensitive channel", "type": 57, "status": 3,
						"models": "gpt-5,gpt-5", "group": "default,premium", "response_time": 321,
						"balance": 12.5, "used_quota": 4000, "test_time": 1_783_987_200,
						"channel_info": map[string]any{"is_multi_key": true, "multi_key_size": 3},
						"key":          "must-not-persist", "base_url": "https://secret-upstream.invalid",
						"header_override": `{"Authorization":"must-not-persist"}`,
					}},
					"total": 2, "page": 1, "page_size": 1,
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
			"success": true,
			"data": map[string]any{
				"items": []map[string]any{{
					"id": 2, "name": "OpenAI channel", "type": 1, "status": 1,
					"models": "gpt-4o", "group": "default",
				}},
				"total": 2, "page": 2, "page_size": 1,
			},
		})
	}))
	defer server.Close()

	collection, err := (NewAPI{}).CollectResources(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		`"channels-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(collection.Resources) != 2 || collection.Resources[0].ExternalID != "2" || collection.Resources[1].ExternalID != "10" {
		t.Fatalf("unexpected resources: %+v", collection.Resources)
	}
	if collection.ETag != "" {
		t.Fatalf("multi-page collection must not retain a page-specific ETag, got %q", collection.ETag)
	}
	channel := collection.Resources[1]
	if channel.Status != "auto_disabled" || channel.Attributes["channelTypeName"] != "ChatGPT Subscription (Codex)" {
		t.Fatalf("unexpected channel normalization: %+v", channel)
	}
	if channel.Attributes["modelCount"] != 1 || channel.Attributes["groupCount"] != 2 || channel.Attributes["keyCount"] != 3 {
		t.Fatalf("unexpected allowlisted attributes: %#v", channel.Attributes)
	}
	if channel.Attributes["balance"] != 12.5 || channel.Attributes["balanceUnit"] != "native" {
		t.Fatalf("unknown channel balance was not preserved conservatively: %#v", channel.Attributes)
	}
	if _, exists := channel.Attributes["balanceUsd"]; exists {
		t.Fatalf("unknown channel balance was incorrectly classified as USD: %#v", channel.Attributes)
	}
	openAIChannel := collection.Resources[0]
	if openAIChannel.Attributes["balance"] != float64(0) || openAIChannel.Attributes["balanceUnit"] != "USD" || openAIChannel.Attributes["balanceUsd"] != float64(0) {
		t.Fatalf("USD channel balance compatibility fields are incomplete: %#v", openAIChannel.Attributes)
	}
	serialized, err := json.Marshal(collection)
	if err != nil {
		t.Fatal(err)
	}
	value := strings.ToLower(string(serialized))
	for _, forbidden := range []string{"must-not-persist", "secret-upstream", "header_override", `"key"`, "base_url"} {
		if strings.Contains(value, forbidden) {
			t.Fatalf("collection leaked forbidden field %q: %s", forbidden, serialized)
		}
	}
}

func TestNewAPIChannelResourcePreservesBalanceUnits(t *testing.T) {
	tests := []struct {
		name           string
		channelType    int
		wantUnit       string
		wantBalanceUSD bool
	}{
		{name: "USD", channelType: 1, wantUnit: "USD", wantBalanceUSD: true},
		{name: "CNY", channelType: 43, wantUnit: "CNY"},
		{name: "points", channelType: 10, wantUnit: "points"},
		{name: "unknown native", channelType: 57, wantUnit: "native"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resource := newAPIChannelResource(newAPIChannel{
				ID:      7,
				Type:    test.channelType,
				Status:  1,
				Balance: 88.5,
			}, time.Now().UTC())
			if resource.Attributes["balance"] != 88.5 || resource.Attributes["balanceUnit"] != test.wantUnit {
				t.Fatalf("unexpected native balance attributes: %#v", resource.Attributes)
			}
			balanceUSD, exists := resource.Attributes["balanceUsd"]
			if exists != test.wantBalanceUSD {
				t.Fatalf("balanceUsd presence = %v, want %v: %#v", exists, test.wantBalanceUSD, resource.Attributes)
			}
			if exists && balanceUSD != 88.5 {
				t.Fatalf("unexpected USD compatibility balance: %#v", resource.Attributes)
			}
		})
	}
}

func TestNewAPICollectUsageAggregatesHourlyRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"quota_per_unit": 500000, "enable_data_export": true},
			})
		case "/api/data/":
			if r.Header.Get("Authorization") != "Bearer system-token" || r.Header.Get("New-Api-User") != "1" {
				t.Fatal("missing NewAPI management headers")
			}
			if r.Header.Get("If-None-Match") != `"usage-v1"` {
				t.Fatalf("unexpected usage ETag %q", r.Header.Get("If-None-Match"))
			}
			if r.URL.Query().Get("start_timestamp") != "1783900800" || r.URL.Query().Get("end_timestamp") != "1784073599" {
				t.Fatalf("unexpected usage range: %s", r.URL.RawQuery)
			}
			w.Header().Set("ETag", `"usage-v2"`)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []map[string]any{
					{
						"created_at": 1_783_900_800, "channel_id": 10, "model_name": " gpt-5 ", "use_group": " default ",
						"count": 2, "token_used": 100, "quota": 125000,
						"user_id": 91, "username": "must-not-persist-user", "token_id": 72, "node_name": "must-not-persist-node",
					},
					{"created_at": 1_783_904_400, "channel_id": 10, "model_name": "gpt-5", "use_group": "default", "count": 1, "token_used": 50, "quota": 125000},
					{"created_at": 1_783_908_000, "channel_id": 10, "model_name": "claude", "use_group": "premium", "count": 3, "token_used": 200, "quota": 250000},
					{"created_at": 1_783_987_200, "channel_id": 20, "model_name": "gpt-5", "use_group": "default", "count": 4, "token_used": 300, "quota": 500000},
				},
			})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	from := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
	usage, err := (NewAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		from,
		to,
		`"usage-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if usage.ETag != `"usage-v2"` || len(usage.Buckets) != 5 {
		t.Fatalf("unexpected usage result: %+v", usage)
	}
	first := usage.Buckets[0]
	if first.SourceStream != "usage" || first.SourceKey != "2026-07-13" || first.Requests != 6 || first.Successes != 6 || first.TotalTokens != 350 || first.CostMicrounits != 1_000_000 {
		t.Fatalf("unexpected first bucket: %+v", first)
	}
	if first.SourceNativeUnits["modelCount"] != 2 || first.SourceNativeUnits["hourlyRows"] != int64(3) {
		t.Fatalf("unexpected native units: %#v", first.SourceNativeUnits)
	}
	if first.QualityFlags["errorsUnavailable"] != true || first.QualityFlags["tokenBreakdownUnavailable"] != true {
		t.Fatalf("missing quality flags: %#v", first.QualityFlags)
	}

	dimensionalCount := 0
	var gptDefault *struct {
		requests       int64
		tokens         int64
		costMicrounits int64
		rows           int64
	}
	for index := range usage.Buckets {
		bucket := usage.Buckets[index]
		if bucket.SourceStream != newAPIUsageDimensionsSource {
			continue
		}
		dimensionalCount++
		if len(bucket.SourceKey) != sha256HexLength {
			t.Fatalf("unexpected dimensional source key length: %q", bucket.SourceKey)
		}
		if _, err := hex.DecodeString(bucket.SourceKey); err != nil {
			t.Fatalf("dimensional source key is not hexadecimal: %q", bucket.SourceKey)
		}
		if strings.Contains(bucket.SourceKey, bucket.Model) || strings.Contains(bucket.SourceKey, "default") || strings.Contains(bucket.SourceKey, "premium") {
			t.Fatalf("dimensional source key leaked source values: %q", bucket.SourceKey)
		}
		if len(bucket.Dimensions) != 5 || bucket.Dimensions["provider"] != "newapi" || bucket.Dimensions["granularity"] != "day" || bucket.Dimensions["breakdown"] != true {
			t.Fatalf("unexpected dimensional allowlist: %#v", bucket.Dimensions)
		}
		if bucket.Model == "gpt-5" && bucket.Dimensions["group"] == "default" && bucket.Dimensions["channelExternalId"] == "10" {
			gptDefault = &struct {
				requests       int64
				tokens         int64
				costMicrounits int64
				rows           int64
			}{bucket.Requests, bucket.TotalTokens, bucket.CostMicrounits, bucket.SourceNativeUnits["hourlyRows"].(int64)}
		}
	}
	if dimensionalCount != 3 {
		t.Fatalf("unexpected dimensional bucket count: %d", dimensionalCount)
	}
	if gptDefault == nil || gptDefault.requests != 3 || gptDefault.tokens != 150 || gptDefault.costMicrounits != 500_000 || gptDefault.rows != 2 {
		t.Fatalf("unexpected merged dimensional bucket: %+v", gptDefault)
	}

	serialized, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"must-not-persist-user", "must-not-persist-node", "username", "user_id", "token_id", "node_name"} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("usage leaked forbidden field %q: %s", forbidden, serialized)
		}
	}
}

func TestNewAPICollectUsageKeepsModelOnlyQuotaData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"quota_per_unit": 500000, "enable_data_export": true},
			})
		case "/api/data/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []map[string]any{{
					"created_at": 1_783_900_800,
					"channel_id": 0,
					"model_name": " gpt-5.1 ",
					"use_group":  "",
					"count":      7,
					"token_used": 900,
					"quota":      250000,
					"user_id":    91,
					"username":   "model-only-private@example.test",
					"token_id":   72,
					"node_name":  "model-only-private-node",
				}},
			})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	usage, err := (NewAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Buckets) != 2 {
		t.Fatalf("expected one total and one model-only dimensional bucket, got %+v", usage.Buckets)
	}
	if len(usage.SnapshotRanges) != 1 || usage.SnapshotRanges[0].SourceStream != newAPIUsageDimensionsSource || !usage.SnapshotRanges[0].From.Equal(time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)) || !usage.SnapshotRanges[0].To.Equal(time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected dimensional snapshot range: %+v", usage.SnapshotRanges)
	}
	dimensional := usage.Buckets[1]
	if dimensional.SourceStream != newAPIUsageDimensionsSource || dimensional.Model != "gpt-5.1" || dimensional.Requests != 7 || dimensional.TotalTokens != 900 || dimensional.CostMicrounits != 500_000 {
		t.Fatalf("unexpected model-only dimensional bucket: %+v", dimensional)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(dimensional.SourceKey) || strings.Contains(dimensional.SourceKey, dimensional.Model) {
		t.Fatalf("model-only dimensional source key was not opaque: %q", dimensional.SourceKey)
	}
	if _, exists := dimensional.Dimensions["channelExternalId"]; exists {
		t.Fatalf("zero channel dimension was persisted: %#v", dimensional.Dimensions)
	}
	if _, exists := dimensional.Dimensions["group"]; exists {
		t.Fatalf("empty group dimension was persisted: %#v", dimensional.Dimensions)
	}
	if len(dimensional.Dimensions) != 3 || dimensional.Dimensions["provider"] != "newapi" || dimensional.Dimensions["granularity"] != "day" || dimensional.Dimensions["breakdown"] != true {
		t.Fatalf("unexpected model-only dimension allowlist: %#v", dimensional.Dimensions)
	}

	serialized, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"model-only-private@example.test", "model-only-private-node", `"user_id"`, `"username"`, `"token_id"`, `"node_name"`, `"channelExternalId":"0"`, `"group":""`} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("model-only usage leaked forbidden field %q: %s", forbidden, serialized)
		}
	}
}

const sha256HexLength = 64

func TestNewAPIUsageDimensionTextRejectsUnsafeValues(t *testing.T) {
	valid, err := newAPIUsageDimensionText("  模型-a  ", newAPIUsageModelMaxRunes)
	if err != nil || valid != "模型-a" {
		t.Fatalf("unexpected valid dimension result %q, %v", valid, err)
	}
	for name, value := range map[string]string{
		"control character": "safe\nbad",
		"too long":          strings.Repeat("m", newAPIUsageModelMaxRunes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newAPIUsageDimensionText(value, newAPIUsageModelMaxRunes); err == nil {
				t.Fatalf("expected %s to be rejected", name)
			}
		})
	}
}

func TestNewAPIUsageDimensionSourceKeyIsStableAndOpaque(t *testing.T) {
	key := newAPIUsageDimensionKey{Day: "2026-07-13", ChannelID: 10, Model: "gpt-5", Group: "default"}
	first := newAPIUsageDimensionSourceKey(key)
	second := newAPIUsageDimensionSourceKey(key)
	if first != second || len(first) != sha256HexLength {
		t.Fatalf("unexpected stable key %q / %q", first, second)
	}
	if strings.Contains(first, key.Model) || strings.Contains(first, key.Group) {
		t.Fatalf("source key leaked a dimension: %q", first)
	}
	key.Group = "premium"
	if first == newAPIUsageDimensionSourceKey(key) {
		t.Fatal("different dimensions produced the same source key")
	}
}

func TestNewAPICollectUsagePersistsOnlySafeBreakdownDimensions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"quota_per_unit": 500000, "enable_data_export": true},
			})
		case "/api/data/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []map[string]any{
					{
						"created_at": 1_783_900_800, "channel_id": 7, "model_name": "gpt-5", "use_group": "paid",
						"count": 2, "token_used": 100, "quota": 250000,
						"user_id": 99, "username": "private@example.test", "token_id": 12, "node_name": "private-node",
					},
					{
						"created_at": 1_783_904_400, "channel_id": 7, "model_name": "gpt-5", "use_group": "paid",
						"count": 3, "token_used": 200, "quota": 250000,
					},
					{
						"created_at": 1_783_908_000, "channel_id": 8, "model_name": "claude", "use_group": "default",
						"count": 4, "token_used": 300, "quota": 500000,
					},
				},
			})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	usage, err := (NewAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Buckets) != 3 {
		t.Fatalf("expected one total and two dimensional buckets, got %+v", usage.Buckets)
	}
	var paidBucketFound bool
	for _, bucket := range usage.Buckets {
		if bucket.SourceStream != newAPIUsageDimensionsSource {
			continue
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(bucket.SourceKey) {
			t.Fatalf("dimensional source key was not hashed: %q", bucket.SourceKey)
		}
		if bucket.Dimensions["channelExternalId"] == "7" {
			paidBucketFound = true
			if bucket.Model != "gpt-5" || bucket.Dimensions["group"] != "paid" || bucket.Requests != 5 || bucket.TotalTokens != 300 {
				t.Fatalf("unexpected aggregated channel dimension: %+v", bucket)
			}
		}
	}
	if !paidBucketFound {
		t.Fatal("missing channel 7 dimensional bucket")
	}
	serialized, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private@example.test", "private-node", `"user_id"`, `"token_id"`, `"node_name"`} {
		if strings.Contains(string(serialized), forbidden) {
			t.Fatalf("usage breakdown leaked forbidden field %q: %s", forbidden, serialized)
		}
	}
}

func TestNewAPICollectUsageHonorsNotModified(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"quota_per_unit": 500000, "enable_data_export": true},
			})
		case "/api/data/":
			w.WriteHeader(http.StatusNotModified)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	usage, err := (NewAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		`"usage-v1"`,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !usage.NotModified || usage.ETag != `"usage-v1"` || len(usage.Buckets) != 0 {
		t.Fatalf("unexpected 304 result: %+v", usage)
	}
}

func TestNewAPICollectUsageRejectsDisabledDataExport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"quota_per_unit": 500000, "enable_data_export": false},
		})
	}))
	defer server.Close()

	_, err := (NewAPI{}).CollectUsage(
		context.Background(),
		testTarget(server),
		Credential{"access_token": "system-token", "user_id": "1"},
		time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		"",
	)
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected disabled data export error, got %v", err)
	}
}
