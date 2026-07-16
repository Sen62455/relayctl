package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	newAPIChannelPageSize         = 100
	newAPIMaxChannelPages         = 1000
	newAPIUsageDimensionsSource   = "usage_dimensions"
	newAPIUsageModelMaxRunes      = 160
	newAPIUsageGroupMaxRunes      = 128
	newAPIUsageDimensionKeyDomain = "relayctl:newapi:usage-dimensions:v1"
)

type newAPIEnvelope[T any] struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type newAPIPage[T any] struct {
	Items    []T `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

type newAPIChannel struct {
	ID           int64             `json:"id"`
	Type         int               `json:"type"`
	Status       int               `json:"status"`
	Name         string            `json:"name"`
	Weight       *uint64           `json:"weight"`
	TestTime     int64             `json:"test_time"`
	ResponseTime int64             `json:"response_time"`
	Balance      float64           `json:"balance"`
	Models       string            `json:"models"`
	Group        string            `json:"group"`
	UsedQuota    int64             `json:"used_quota"`
	Priority     *int64            `json:"priority"`
	Tag          *string           `json:"tag"`
	ChannelInfo  newAPIChannelInfo `json:"channel_info"`
}

type newAPIChannelInfo struct {
	IsMultiKey   bool `json:"is_multi_key"`
	MultiKeySize int  `json:"multi_key_size"`
}

type newAPIStatus struct {
	QuotaPerUnit     float64 `json:"quota_per_unit"`
	EnableDataExport *bool   `json:"enable_data_export"`
}

type newAPIQuotaPoint struct {
	CreatedAt int64  `json:"created_at"`
	ChannelID int64  `json:"channel_id"`
	ModelName string `json:"model_name"`
	UseGroup  string `json:"use_group"`
	TokenUsed int64  `json:"token_used"`
	Count     int64  `json:"count"`
	Quota     int64  `json:"quota"`
}

type newAPIUsageDay struct {
	BucketStart time.Time
	Requests    int64
	TotalTokens int64
	Quota       int64
	Rows        int64
	Models      map[string]struct{}
}

type newAPIUsageDimensionKey struct {
	Day       string
	ChannelID int64
	Model     string
	Group     string
}

type newAPIUsageDimension struct {
	BucketStart time.Time
	Requests    int64
	TotalTokens int64
	Quota       int64
	Rows        int64
}

func (NewAPI) CollectResources(
	ctx context.Context,
	target Target,
	credential Credential,
	previousETag string,
) (domain.ResourceCollection, error) {
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ResourceCollection{}, err
	}

	collectedAt := time.Now().UTC()
	resources := make([]domain.ExternalResource, 0)
	pageCount := 1
	collectionETag := ""
	channelsNotModified := false
	for page := 1; page <= pageCount; page++ {
		values := url.Values{}
		values.Set("p", strconv.Itoa(page))
		values.Set("page_size", strconv.Itoa(newAPIChannelPageSize))
		values.Set("sort_by", "id")
		values.Set("sort_order", "asc")
		pageHeaders := cloneHeaders(headers)
		if page == 1 && strings.TrimSpace(previousETag) != "" {
			pageHeaders["If-None-Match"] = previousETag
		}
		response, err := client.getResponse(ctx, "/api/channel/?"+values.Encode(), pageHeaders)
		if err != nil {
			return domain.ResourceCollection{}, err
		}
		if response.StatusCode == http.StatusNotModified {
			channelsNotModified = true
			collectionETag = previousETag
			break
		}

		var payload newAPIEnvelope[newAPIPage[newAPIChannel]]
		if err := json.Unmarshal(response.Body, &payload); err != nil {
			return domain.ResourceCollection{}, errors.New("decode NewAPI channels response")
		}
		if !payload.Success {
			return domain.ResourceCollection{}, errors.New("NewAPI channels API reported failure")
		}
		if page == 1 {
			pageSize := payload.Data.PageSize
			if pageSize <= 0 {
				pageSize = newAPIChannelPageSize
			}
			pageCount = max((payload.Data.Total+pageSize-1)/pageSize, 1)
			if pageCount > newAPIMaxChannelPages {
				return domain.ResourceCollection{}, fmt.Errorf("NewAPI channels response exceeded %d pages", newAPIMaxChannelPages)
			}
			if pageCount == 1 {
				collectionETag = strings.TrimSpace(response.Header.Get("ETag"))
			}
		}
		for _, channel := range payload.Data.Items {
			resources = append(resources, newAPIChannelResource(channel, collectedAt))
		}
	}
	kinds := make([]string, 0, 7)
	if !channelsNotModified {
		kinds = append(kinds, "channel")
	}
	tenantResources, tenantKinds, err := collectNewAPITenantResources(ctx, client, headers, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	resources = append(resources, tenantResources...)
	kinds = append(kinds, tenantKinds...)
	if channelsNotModified && len(kinds) == 0 {
		return domain.ResourceCollection{
			Kind: "channel", Kinds: []string{"channel"}, CollectedAt: collectedAt,
			ETag: collectionETag, NotModified: true,
		}, nil
	}

	sort.Slice(resources, func(i, j int) bool {
		if resources[i].Kind != resources[j].Kind {
			return resources[i].Kind < resources[j].Kind
		}
		left, leftErr := strconv.ParseInt(resources[i].ExternalID, 10, 64)
		right, rightErr := strconv.ParseInt(resources[j].ExternalID, 10, 64)
		if leftErr == nil && rightErr == nil {
			return left < right
		}
		return resources[i].ExternalID < resources[j].ExternalID
	})
	return domain.ResourceCollection{
		Kind:        "channel",
		Kinds:       kinds,
		Resources:   resources,
		CollectedAt: collectedAt,
		ETag:        collectionETag,
	}, nil
}

func (NewAPI) CollectUsage(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	previousETag string,
) (domain.UsageCollection, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return domain.UsageCollection{}, errors.New("NewAPI usage range is invalid")
	}
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.UsageCollection{}, err
	}

	statusResponse, err := client.getResponse(ctx, "/api/status", nil)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	var statusPayload newAPIEnvelope[newAPIStatus]
	if err := json.Unmarshal(statusResponse.Body, &statusPayload); err != nil {
		return domain.UsageCollection{}, errors.New("decode NewAPI status response")
	}
	if !statusPayload.Success {
		return domain.UsageCollection{}, errors.New("NewAPI status API reported failure")
	}
	if statusPayload.Data.EnableDataExport != nil && !*statusPayload.Data.EnableDataExport {
		return domain.UsageCollection{}, errors.New("NewAPI data export is disabled")
	}
	if statusPayload.Data.QuotaPerUnit <= 0 || math.IsNaN(statusPayload.Data.QuotaPerUnit) || math.IsInf(statusPayload.Data.QuotaPerUnit, 0) {
		return domain.UsageCollection{}, errors.New("NewAPI quota_per_unit is invalid")
	}

	values := url.Values{}
	values.Set("start_timestamp", strconv.FormatInt(from.UTC().Unix(), 10))
	values.Set("end_timestamp", strconv.FormatInt(to.UTC().Add(-time.Second).Unix(), 10))
	if strings.TrimSpace(previousETag) != "" {
		headers["If-None-Match"] = previousETag
	}
	response, err := client.getResponse(ctx, "/api/data/?"+values.Encode(), headers)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	collectedAt := time.Now().UTC()
	if response.StatusCode == http.StatusNotModified {
		return domain.UsageCollection{
			CollectedAt: collectedAt,
			ETag:        previousETag,
			NotModified: true,
		}, nil
	}

	var payload newAPIEnvelope[[]newAPIQuotaPoint]
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return domain.UsageCollection{}, errors.New("decode NewAPI usage response")
	}
	if !payload.Success {
		return domain.UsageCollection{}, errors.New("NewAPI usage API reported failure")
	}

	days := make(map[string]*newAPIUsageDay)
	dimensionalUsage := make(map[newAPIUsageDimensionKey]*newAPIUsageDimension)
	for _, point := range payload.Data {
		if point.Count < 0 || point.TokenUsed < 0 || point.Quota < 0 {
			return domain.UsageCollection{}, errors.New("NewAPI usage response contained a negative counter")
		}
		if point.ChannelID < 0 {
			return domain.UsageCollection{}, errors.New("NewAPI usage response contained an invalid channel dimension")
		}
		model, err := newAPIUsageDimensionText(point.ModelName, newAPIUsageModelMaxRunes)
		if err != nil {
			return domain.UsageCollection{}, errors.New("NewAPI usage response contained an invalid model dimension")
		}
		group, err := newAPIUsageDimensionText(point.UseGroup, newAPIUsageGroupMaxRunes)
		if err != nil {
			return domain.UsageCollection{}, errors.New("NewAPI usage response contained an invalid group dimension")
		}
		observedAt := time.Unix(point.CreatedAt, 0).UTC()
		if observedAt.Before(from.UTC()) || !observedAt.Before(to.UTC()) {
			continue
		}
		bucketStart := time.Date(observedAt.Year(), observedAt.Month(), observedAt.Day(), 0, 0, 0, 0, time.UTC)
		key := bucketStart.Format("2006-01-02")
		day := days[key]
		if day == nil {
			day = &newAPIUsageDay{BucketStart: bucketStart, Models: map[string]struct{}{}}
			days[key] = day
		}
		if day.Requests, err = addCounter(day.Requests, point.Count); err != nil {
			return domain.UsageCollection{}, err
		}
		if day.TotalTokens, err = addCounter(day.TotalTokens, point.TokenUsed); err != nil {
			return domain.UsageCollection{}, err
		}
		if day.Quota, err = addCounter(day.Quota, point.Quota); err != nil {
			return domain.UsageCollection{}, err
		}
		day.Rows++
		if model != "" {
			day.Models[model] = struct{}{}
		}
		if point.ChannelID == 0 && model == "" && group == "" {
			continue
		}
		dimensionKey := newAPIUsageDimensionKey{
			Day:       key,
			ChannelID: point.ChannelID,
			Model:     model,
			Group:     group,
		}
		dimension := dimensionalUsage[dimensionKey]
		if dimension == nil {
			dimension = &newAPIUsageDimension{BucketStart: bucketStart}
			dimensionalUsage[dimensionKey] = dimension
		}
		if dimension.Requests, err = addCounter(dimension.Requests, point.Count); err != nil {
			return domain.UsageCollection{}, err
		}
		if dimension.TotalTokens, err = addCounter(dimension.TotalTokens, point.TokenUsed); err != nil {
			return domain.UsageCollection{}, err
		}
		if dimension.Quota, err = addCounter(dimension.Quota, point.Quota); err != nil {
			return domain.UsageCollection{}, err
		}
		dimension.Rows++
	}

	keys := make([]string, 0, len(days))
	for key := range days {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	buckets := make([]domain.UsageBucket, 0, len(keys)+len(dimensionalUsage))
	for _, key := range keys {
		day := days[key]
		costMicrounits, err := newAPIQuotaToMicrounits(day.Quota, statusPayload.Data.QuotaPerUnit)
		if err != nil {
			return domain.UsageCollection{}, err
		}
		buckets = append(buckets, domain.UsageBucket{
			MeasurementLayer: domain.MeasurementEdge,
			SourceStream:     domain.CollectionStreamUsage,
			SourceKey:        key,
			BucketStart:      day.BucketStart,
			BucketEnd:        day.BucketStart.Add(24 * time.Hour),
			Requests:         day.Requests,
			Successes:        day.Requests,
			TotalTokens:      day.TotalTokens,
			CostMicrounits:   costMicrounits,
			Currency:         "USD",
			SourceNativeUnits: map[string]any{
				"quota":        day.Quota,
				"quotaPerUnit": statusPayload.Data.QuotaPerUnit,
				"hourlyRows":   day.Rows,
				"modelCount":   len(day.Models),
			},
			AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
			QualityFlags: map[string]any{
				"errorsUnavailable":         true,
				"tokenBreakdownUnavailable": true,
			},
			Dimensions: map[string]any{"granularity": "day", "provider": "newapi"},
		})
	}

	dimensionKeys := make([]newAPIUsageDimensionKey, 0, len(dimensionalUsage))
	for key := range dimensionalUsage {
		dimensionKeys = append(dimensionKeys, key)
	}
	sort.Slice(dimensionKeys, func(i, j int) bool {
		left, right := dimensionKeys[i], dimensionKeys[j]
		if left.Day != right.Day {
			return left.Day < right.Day
		}
		if left.ChannelID != right.ChannelID {
			return left.ChannelID < right.ChannelID
		}
		if left.Model != right.Model {
			return left.Model < right.Model
		}
		return left.Group < right.Group
	})
	for _, key := range dimensionKeys {
		dimension := dimensionalUsage[key]
		costMicrounits, err := newAPIQuotaToMicrounits(dimension.Quota, statusPayload.Data.QuotaPerUnit)
		if err != nil {
			return domain.UsageCollection{}, err
		}
		dimensions := map[string]any{
			"provider":    "newapi",
			"granularity": "day",
			"breakdown":   true,
		}
		if key.ChannelID > 0 {
			dimensions["channelExternalId"] = strconv.FormatInt(key.ChannelID, 10)
		}
		if key.Group != "" {
			dimensions["group"] = key.Group
		}
		buckets = append(buckets, domain.UsageBucket{
			MeasurementLayer: domain.MeasurementEdge,
			SourceStream:     newAPIUsageDimensionsSource,
			SourceKey:        newAPIUsageDimensionSourceKey(key),
			BucketStart:      dimension.BucketStart,
			BucketEnd:        dimension.BucketStart.Add(24 * time.Hour),
			Model:            key.Model,
			Requests:         dimension.Requests,
			Successes:        dimension.Requests,
			TotalTokens:      dimension.TotalTokens,
			CostMicrounits:   costMicrounits,
			Currency:         "USD",
			SourceNativeUnits: map[string]any{
				"quota":        dimension.Quota,
				"quotaPerUnit": statusPayload.Data.QuotaPerUnit,
				"hourlyRows":   dimension.Rows,
			},
			AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
			QualityFlags: map[string]any{
				"errorsUnavailable":         true,
				"tokenBreakdownUnavailable": true,
			},
			Dimensions: dimensions,
		})
	}

	return domain.UsageCollection{
		Buckets: buckets,
		SnapshotRanges: []domain.UsageSnapshotRange{{
			SourceStream: newAPIUsageDimensionsSource,
			From:         from.UTC(),
			To:           to.UTC(),
		}},
		CollectedAt: collectedAt,
		ETag:        strings.TrimSpace(response.Header.Get("ETag")),
	}, nil
}

func newAPIUsageDimensionText(value string, maxRunes int) (string, error) {
	value = strings.TrimSpace(value)
	if maxRunes <= 0 {
		return "", errors.New("dimension length limit is invalid")
	}
	runeCount := 0
	for _, current := range value {
		if unicode.IsControl(current) {
			return "", errors.New("dimension contains a control character")
		}
		runeCount++
		if runeCount > maxRunes {
			return "", errors.New("dimension is too long")
		}
	}
	return value, nil
}

func newAPIUsageDimensionSourceKey(key newAPIUsageDimensionKey) string {
	digest := sha256.New()
	parts := []string{
		newAPIUsageDimensionKeyDomain,
		key.Day,
		strconv.FormatInt(key.ChannelID, 10),
		key.Model,
		key.Group,
	}
	for index, part := range parts {
		if index > 0 {
			_, _ = digest.Write([]byte{0})
		}
		_, _ = digest.Write([]byte(part))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func newAPIManagementHeaders(credential Credential) (map[string]string, error) {
	token, err := requiredCredential(credential, "access_token", "administrator access token")
	if err != nil {
		return nil, err
	}
	userID, err := requiredCredential(credential, "user_id", "administrator user ID")
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"Authorization": "Bearer " + token,
		"New-Api-User":  userID,
	}, nil
}

func cloneHeaders(values map[string]string) map[string]string {
	result := make(map[string]string, len(values)+1)
	for key, value := range values {
		result[key] = value
	}
	return result
}

func newAPIChannelResource(channel newAPIChannel, collectedAt time.Time) domain.ExternalResource {
	displayName := strings.TrimSpace(channel.Name)
	if displayName == "" {
		displayName = "Channel " + strconv.FormatInt(channel.ID, 10)
	}
	balanceUnit := newAPIBalanceUnitForChannelType(int64(channel.Type))
	attributes := map[string]any{
		"channelType":     channel.Type,
		"channelTypeName": newAPIChannelTypeName(channel.Type),
		"enabled":         channel.Status == 1,
		"modelCount":      csvValueCount(channel.Models),
		"groupCount":      csvValueCount(channel.Group),
		"responseTimeMs":  channel.ResponseTime,
		"balance":         channel.Balance,
		"balanceUnit":     balanceUnit,
		"usedQuota":       channel.UsedQuota,
		"multiKey":        channel.ChannelInfo.IsMultiKey,
		"keyCount":        channel.ChannelInfo.MultiKeySize,
		"models":          sortedCSVValues(channel.Models),
		"groups":          sortedCSVValues(channel.Group),
	}
	if balanceUnit == "USD" {
		attributes["balanceUsd"] = channel.Balance
	}
	if channel.Weight != nil {
		attributes["weight"] = *channel.Weight
	}
	if channel.Priority != nil {
		attributes["priority"] = *channel.Priority
	}
	if channel.Tag != nil && strings.TrimSpace(*channel.Tag) != "" {
		attributes["tag"] = strings.TrimSpace(*channel.Tag)
	}
	if channel.TestTime > 0 {
		attributes["lastTestAt"] = time.Unix(channel.TestTime, 0).UTC()
	}
	return domain.ExternalResource{
		Kind:        "channel",
		ExternalID:  strconv.FormatInt(channel.ID, 10),
		DisplayName: displayName,
		Status:      newAPIChannelStatus(channel.Status),
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}
}

func newAPIChannelStatus(status int) string {
	switch status {
	case 1:
		return "enabled"
	case 2:
		return "disabled"
	case 3:
		return "auto_disabled"
	default:
		return "unknown"
	}
}

func newAPIChannelTypeName(channelType int) string {
	if name, ok := newAPIChannelTypeNames[channelType]; ok {
		return name
	}
	return "Unknown"
}

func csvValueCount(value string) int {
	seen := map[string]struct{}{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			seen[item] = struct{}{}
		}
	}
	return len(seen)
}

func sortedCSVValues(value string) []string {
	seen := map[string]struct{}{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			seen[item] = struct{}{}
		}
	}
	values := make([]string, 0, len(seen))
	for item := range seen {
		values = append(values, item)
	}
	sort.Strings(values)
	return values
}

func addCounter(current, value int64) (int64, error) {
	if value < 0 || current > math.MaxInt64-value {
		return 0, errors.New("NewAPI usage response exceeded supported counter range")
	}
	return current + value, nil
}

func newAPIQuotaToMicrounits(quota int64, quotaPerUnit float64) (int64, error) {
	value := float64(quota) / quotaPerUnit * 1_000_000
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > float64(math.MaxInt64) {
		return 0, errors.New("NewAPI usage response contained an invalid quota cost")
	}
	return int64(math.Round(value)), nil
}

var newAPIChannelTypeNames = map[int]string{
	0:  "Unknown",
	1:  "OpenAI",
	2:  "Midjourney",
	3:  "Azure",
	4:  "Ollama",
	5:  "MidjourneyPlus",
	6:  "OpenAIMax",
	7:  "OhMyGPT",
	8:  "Custom",
	9:  "AILS",
	10: "AIProxy",
	11: "PaLM",
	12: "API2GPT",
	13: "AIGC2D",
	14: "Anthropic",
	15: "Baidu",
	16: "Zhipu",
	17: "Ali",
	18: "Xunfei",
	19: "360",
	20: "OpenRouter",
	21: "AIProxyLibrary",
	22: "FastGPT",
	23: "Tencent",
	24: "Gemini",
	25: "Moonshot",
	26: "ZhipuV4",
	27: "Perplexity",
	31: "LingYiWanWu",
	33: "AWS",
	34: "Cohere",
	35: "MiniMax",
	36: "SunoAPI",
	37: "Dify",
	38: "Jina",
	39: "Cloudflare",
	40: "SiliconFlow",
	41: "VertexAI",
	42: "Mistral",
	43: "DeepSeek",
	44: "MokaAI",
	45: "VolcEngine",
	46: "BaiduV2",
	47: "Xinference",
	48: "xAI",
	49: "Coze",
	50: "Kling",
	51: "Jimeng",
	52: "Vidu",
	53: "Submodel",
	54: "DoubaoVideo",
	55: "Sora",
	56: "Replicate",
	57: "ChatGPT Subscription (Codex)",
	58: "Advanced Custom",
}
