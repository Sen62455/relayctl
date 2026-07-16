package connectors

import (
	"context"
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

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	sub2APIAccountPageSize = 100
	sub2APIMaxAccountPages = 1000

	sub2APIAccountResourceKind = "account"
	sub2APIGroupResourceKind   = "group"
)

type sub2APIEnvelope[T any] struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

type sub2APIPaginated[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Pages    int   `json:"pages"`
}

type sub2APIAccount struct {
	ID                 int64      `json:"id"`
	Name               string     `json:"name"`
	Platform           string     `json:"platform"`
	Type               string     `json:"type"`
	Status             string     `json:"status"`
	Schedulable        bool       `json:"schedulable"`
	GroupIDs           []int64    `json:"group_ids"`
	LastUsedAt         *time.Time `json:"last_used_at"`
	RateLimitedAt      *time.Time `json:"rate_limited_at"`
	RateLimitResetAt   *time.Time `json:"rate_limit_reset_at"`
	OverloadUntil      *time.Time `json:"overload_until"`
	UpdatedAt          time.Time  `json:"updated_at"`
	SessionWindowEnd   *time.Time `json:"session_window_end"`
	SessionWindowState string     `json:"session_window_status"`
}

type sub2APIGroup struct {
	ID                      int64     `json:"id"`
	Name                    string    `json:"name"`
	Platform                string    `json:"platform"`
	Status                  string    `json:"status"`
	RateMultiplier          float64   `json:"rate_multiplier"`
	IsExclusive             bool      `json:"is_exclusive"`
	SubscriptionType        string    `json:"subscription_type"`
	AccountCount            int64     `json:"account_count"`
	ActiveAccountCount      int64     `json:"active_account_count"`
	RateLimitedAccountCount int64     `json:"rate_limited_account_count"`
	SortOrder               int       `json:"sort_order"`
	UpdatedAt               time.Time `json:"updated_at"`
}

type sub2APIGroupUsage struct {
	GroupID   int64   `json:"group_id"`
	TodayCost float64 `json:"today_cost"`
	TotalCost float64 `json:"total_cost"`
}

type sub2APIGroupCapacity struct {
	GroupID         int64 `json:"group_id"`
	ConcurrencyUsed int64 `json:"concurrency_used"`
	ConcurrencyMax  int64 `json:"concurrency_max"`
	SessionsUsed    int64 `json:"sessions_used"`
	SessionsMax     int64 `json:"sessions_max"`
	RPMUsed         int64 `json:"rpm_used"`
	RPMMax          int64 `json:"rpm_max"`
}

type sub2APISnapshot struct {
	GeneratedAt string              `json:"generated_at"`
	StartDate   string              `json:"start_date"`
	EndDate     string              `json:"end_date"`
	Granularity string              `json:"granularity"`
	Trend       []sub2APITrendPoint `json:"trend"`
}

type sub2APITrendPoint struct {
	Date                string  `json:"date"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	Cost                float64 `json:"cost"`
	ActualCost          float64 `json:"actual_cost"`
}

func (Sub2API) CollectResources(
	ctx context.Context,
	target Target,
	credential Credential,
	previousETag string,
) (domain.ResourceCollection, error) {
	key, err := requiredCredential(credential, "api_key", "admin API key")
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
	accountsNotModified := false
	for page := 1; page <= pageCount; page++ {
		values := url.Values{}
		values.Set("page", strconv.Itoa(page))
		values.Set("page_size", strconv.Itoa(sub2APIAccountPageSize))
		values.Set("sort_by", "created_at")
		values.Set("sort_order", "asc")
		headers := map[string]string{"x-api-key": key}
		if page == 1 && strings.TrimSpace(previousETag) != "" {
			headers["If-None-Match"] = previousETag
		}
		response, err := client.getResponse(ctx, "/api/v1/admin/accounts?"+values.Encode(), headers)
		if err != nil {
			return domain.ResourceCollection{}, err
		}
		if response.StatusCode == http.StatusNotModified {
			accountsNotModified = true
			collectionETag = previousETag
			break
		}

		var payload sub2APIEnvelope[sub2APIPaginated[sub2APIAccount]]
		if err := json.Unmarshal(response.Body, &payload); err != nil {
			return domain.ResourceCollection{}, errors.New("decode Sub2API accounts response")
		}
		if payload.Code != 0 {
			return domain.ResourceCollection{}, errors.New("Sub2API accounts API reported failure")
		}
		if page == 1 {
			pageCount = max(payload.Data.Pages, 1)
			if pageCount > sub2APIMaxAccountPages {
				return domain.ResourceCollection{}, fmt.Errorf("Sub2API accounts response exceeded %d pages", sub2APIMaxAccountPages)
			}
			if pageCount == 1 {
				collectionETag = strings.TrimSpace(response.Header.Get("ETag"))
			}
		}
		for _, account := range payload.Data.Items {
			resources = append(resources, sub2APIAccountResource(account, collectedAt))
		}
	}

	groupResources, groupsAvailable, err := collectSub2APIGroupResources(ctx, client, key, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	kinds := make([]string, 0, 2)
	if !accountsNotModified {
		kinds = append(kinds, sub2APIAccountResourceKind)
	}
	if groupsAvailable {
		kinds = append(kinds, sub2APIGroupResourceKind)
		resources = append(resources, groupResources...)
	}
	tenantResources, tenantKinds, err := collectSub2APITenantResources(ctx, client, key, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	resources = append(resources, tenantResources...)
	kinds = append(kinds, tenantKinds...)
	if accountsNotModified && !groupsAvailable && len(tenantKinds) == 0 {
		return domain.ResourceCollection{
			Kind:        sub2APIAccountResourceKind,
			Kinds:       []string{sub2APIAccountResourceKind},
			CollectedAt: collectedAt,
			ETag:        collectionETag,
			NotModified: true,
		}, nil
	}
	sortSub2APIResources(resources)
	return domain.ResourceCollection{
		Kind:        sub2APIAccountResourceKind,
		Kinds:       kinds,
		Resources:   resources,
		CollectedAt: collectedAt,
		ETag:        collectionETag,
	}, nil
}

func collectSub2APIGroupResources(
	ctx context.Context,
	client *remoteClient,
	key string,
	collectedAt time.Time,
) ([]domain.ExternalResource, bool, error) {
	headers := map[string]string{"x-api-key": key}
	groups, available, err := getSub2APIEnhancement[[]sub2APIGroup](
		ctx, client, "/api/v1/admin/groups/all?include_inactive=true", headers, "groups",
	)
	if err != nil || !available {
		return nil, false, err
	}

	usage, _, err := getSub2APIEnhancement[[]sub2APIGroupUsage](
		ctx, client, "/api/v1/admin/groups/usage-summary?timezone=UTC", headers, "group usage",
	)
	if err != nil {
		return nil, false, err
	}
	capacity, _, err := getSub2APIEnhancement[[]sub2APIGroupCapacity](
		ctx, client, "/api/v1/admin/groups/capacity-summary", headers, "group capacity",
	)
	if err != nil {
		return nil, false, err
	}

	usageByGroupID := make(map[int64]sub2APIGroupUsage, len(usage))
	for _, item := range usage {
		if item.GroupID > 0 {
			usageByGroupID[item.GroupID] = item
		}
	}
	capacityByGroupID := make(map[int64]sub2APIGroupCapacity, len(capacity))
	for _, item := range capacity {
		if item.GroupID > 0 {
			capacityByGroupID[item.GroupID] = item
		}
	}

	groupsByID := make(map[int64]sub2APIGroup, len(groups))
	for _, group := range groups {
		if group.ID <= 0 {
			return nil, false, errors.New("Sub2API groups response contained an invalid group ID")
		}
		groupsByID[group.ID] = group
	}
	resources := make([]domain.ExternalResource, 0, len(groupsByID))
	for _, group := range groupsByID {
		groupUsage, hasUsage := usageByGroupID[group.ID]
		groupCapacity, hasCapacity := capacityByGroupID[group.ID]
		resource, err := sub2APIGroupResource(group, groupUsage, hasUsage, groupCapacity, hasCapacity, collectedAt)
		if err != nil {
			return nil, false, err
		}
		resources = append(resources, resource)
	}
	return resources, true, nil
}

func getSub2APIEnhancement[T any](
	ctx context.Context,
	client *remoteClient,
	path string,
	headers map[string]string,
	label string,
) (T, bool, error) {
	var zero T
	response, err := client.getResponse(ctx, path, headers)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
			return zero, false, nil
		}
		return zero, false, fmt.Errorf("collect Sub2API %s: %w", label, err)
	}
	var payload sub2APIEnvelope[T]
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return zero, false, fmt.Errorf("decode Sub2API %s response", label)
	}
	if payload.Code != 0 {
		return zero, false, fmt.Errorf("Sub2API %s API reported failure", label)
	}
	return payload.Data, true, nil
}

func (Sub2API) CollectUsage(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	previousETag string,
) (domain.UsageCollection, error) {
	key, err := requiredCredential(credential, "api_key", "admin API key")
	if err != nil {
		return domain.UsageCollection{}, err
	}
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return domain.UsageCollection{}, errors.New("Sub2API usage range is invalid")
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	values := url.Values{}
	values.Set("start_date", from.UTC().Format("2006-01-02"))
	values.Set("end_date", to.UTC().Add(-24*time.Hour).Format("2006-01-02"))
	values.Set("granularity", "day")
	values.Set("timezone", "UTC")
	values.Set("include_stats", "false")
	values.Set("include_trend", "true")
	values.Set("include_model_stats", "false")
	values.Set("include_group_stats", "false")
	values.Set("include_users_trend", "false")
	headers := map[string]string{"x-api-key": key}
	if strings.TrimSpace(previousETag) != "" {
		headers["If-None-Match"] = previousETag
	}
	response, err := client.getResponse(ctx, "/api/v1/admin/dashboard/snapshot-v2?"+values.Encode(), headers)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	collectedAt := time.Now().UTC()
	if response.StatusCode == http.StatusNotModified {
		tenantBuckets, tenantRanges, tenantErr := collectSub2APITenantUsage(ctx, client, key, from, to)
		if tenantErr != nil {
			return domain.UsageCollection{}, tenantErr
		}
		if len(tenantRanges) > 0 {
			return domain.UsageCollection{
				Buckets: tenantBuckets, SnapshotRanges: tenantRanges,
				CollectedAt: collectedAt, ETag: previousETag,
			}, nil
		}
		return domain.UsageCollection{
			CollectedAt: collectedAt,
			ETag:        previousETag,
			NotModified: true,
		}, nil
	}

	var payload sub2APIEnvelope[sub2APISnapshot]
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return domain.UsageCollection{}, errors.New("decode Sub2API usage response")
	}
	if payload.Code != 0 {
		return domain.UsageCollection{}, errors.New("Sub2API usage API reported failure")
	}
	buckets := make([]domain.UsageBucket, 0, len(payload.Data.Trend))
	for _, point := range payload.Data.Trend {
		bucketStart, err := time.Parse("2006-01-02", strings.TrimSpace(point.Date))
		if err != nil {
			return domain.UsageCollection{}, errors.New("Sub2API usage response contained an invalid date")
		}
		costMicrounits, err := toMicrounits(point.Cost)
		if err != nil {
			return domain.UsageCollection{}, err
		}
		actualCostMicrounits, err := toMicrounits(point.ActualCost)
		if err != nil {
			return domain.UsageCollection{}, err
		}
		buckets = append(buckets, domain.UsageBucket{
			MeasurementLayer: domain.MeasurementUpstream,
			SourceStream:     domain.CollectionStreamUsage,
			SourceKey:        point.Date,
			BucketStart:      bucketStart.UTC(),
			BucketEnd:        bucketStart.UTC().Add(24 * time.Hour),
			Attempts:         point.Requests,
			InputTokens:      point.InputTokens,
			OutputTokens:     point.OutputTokens,
			CachedTokens:     point.CacheCreationTokens + point.CacheReadTokens,
			TotalTokens:      point.TotalTokens,
			CostMicrounits:   costMicrounits,
			Currency:         "USD",
			SourceNativeUnits: map[string]any{
				"actualCostMicrounits": actualCostMicrounits,
				"cacheCreationTokens":  point.CacheCreationTokens,
				"cacheReadTokens":      point.CacheReadTokens,
				"reportedTotalTokens":  point.TotalTokens,
			},
			AvailableMetrics: []string{"attempts", "input_tokens", "output_tokens", "cached_tokens", "total_tokens", "cost_microunits"},
			QualityFlags:     map[string]any{},
			Dimensions:       map[string]any{"granularity": "day", "provider": "sub2api"},
		})
	}
	tenantBuckets, tenantRanges, err := collectSub2APITenantUsage(ctx, client, key, from, to)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	buckets = append(buckets, tenantBuckets...)
	return domain.UsageCollection{
		Buckets:        buckets,
		SnapshotRanges: tenantRanges,
		CollectedAt:    collectedAt,
		ETag:           strings.TrimSpace(response.Header.Get("ETag")),
	}, nil
}

func sub2APIAccountResource(account sub2APIAccount, collectedAt time.Time) domain.ExternalResource {
	displayName := strings.TrimSpace(account.Name)
	if displayName == "" {
		displayName = "Account " + strconv.FormatInt(account.ID, 10)
	}
	groupIDs := normalizedSub2APIGroupIDs(account.GroupIDs)
	attributes := map[string]any{
		"platform":    strings.TrimSpace(account.Platform),
		"accountType": strings.TrimSpace(account.Type),
		"schedulable": account.Schedulable,
		"groupCount":  len(groupIDs),
		"groupIds":    groupIDs,
	}
	setTimeAttribute(attributes, "lastUsedAt", account.LastUsedAt)
	setTimeAttribute(attributes, "rateLimitedAt", account.RateLimitedAt)
	setTimeAttribute(attributes, "rateLimitResetAt", account.RateLimitResetAt)
	setTimeAttribute(attributes, "overloadUntil", account.OverloadUntil)
	setTimeAttribute(attributes, "sessionWindowEnd", account.SessionWindowEnd)
	if !account.UpdatedAt.IsZero() {
		attributes["sourceUpdatedAt"] = account.UpdatedAt.UTC()
	}
	if state := strings.TrimSpace(account.SessionWindowState); state != "" {
		attributes["sessionWindowStatus"] = state
	}
	return domain.ExternalResource{
		Kind:        sub2APIAccountResourceKind,
		ExternalID:  strconv.FormatInt(account.ID, 10),
		DisplayName: displayName,
		Status:      strings.TrimSpace(account.Status),
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}
}

func sub2APIGroupResource(
	group sub2APIGroup,
	usage sub2APIGroupUsage,
	hasUsage bool,
	capacity sub2APIGroupCapacity,
	hasCapacity bool,
	collectedAt time.Time,
) (domain.ExternalResource, error) {
	displayName := strings.TrimSpace(group.Name)
	if displayName == "" {
		displayName = "Group " + strconv.FormatInt(group.ID, 10)
	}
	if group.AccountCount < 0 || group.ActiveAccountCount < 0 || group.RateLimitedAccountCount < 0 {
		return domain.ExternalResource{}, errors.New("Sub2API groups response contained an invalid account count")
	}
	if math.IsNaN(group.RateMultiplier) || math.IsInf(group.RateMultiplier, 0) || group.RateMultiplier < 0 {
		return domain.ExternalResource{}, errors.New("Sub2API groups response contained an invalid rate multiplier")
	}
	attributes := map[string]any{
		"platform":                strings.TrimSpace(group.Platform),
		"rateMultiplier":          group.RateMultiplier,
		"exclusive":               group.IsExclusive,
		"subscriptionType":        strings.TrimSpace(group.SubscriptionType),
		"accountCount":            group.AccountCount,
		"activeAccountCount":      group.ActiveAccountCount,
		"rateLimitedAccountCount": group.RateLimitedAccountCount,
		"sortOrder":               group.SortOrder,
	}
	if !group.UpdatedAt.IsZero() {
		attributes["sourceUpdatedAt"] = group.UpdatedAt.UTC()
	}
	if hasUsage {
		todayCost, err := toMicrounits(usage.TodayCost)
		if err != nil {
			return domain.ExternalResource{}, errors.New("Sub2API group usage response contained an invalid today cost")
		}
		totalCost, err := toMicrounits(usage.TotalCost)
		if err != nil {
			return domain.ExternalResource{}, errors.New("Sub2API group usage response contained an invalid total cost")
		}
		attributes["todayCostMicrounits"] = todayCost
		attributes["totalCostMicrounits"] = totalCost
		attributes["currency"] = "USD"
	}
	if hasCapacity {
		if capacity.ConcurrencyUsed < 0 || capacity.ConcurrencyMax < 0 ||
			capacity.SessionsUsed < 0 || capacity.SessionsMax < 0 ||
			capacity.RPMUsed < 0 || capacity.RPMMax < 0 {
			return domain.ExternalResource{}, errors.New("Sub2API group capacity response contained an invalid counter")
		}
		attributes["concurrencyUsed"] = capacity.ConcurrencyUsed
		attributes["concurrencyMax"] = capacity.ConcurrencyMax
		attributes["sessionsUsed"] = capacity.SessionsUsed
		attributes["sessionsMax"] = capacity.SessionsMax
		attributes["rpmUsed"] = capacity.RPMUsed
		attributes["rpmMax"] = capacity.RPMMax
	}
	return domain.ExternalResource{
		Kind:        sub2APIGroupResourceKind,
		ExternalID:  strconv.FormatInt(group.ID, 10),
		DisplayName: displayName,
		Status:      strings.TrimSpace(group.Status),
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}, nil
}

func normalizedSub2APIGroupIDs(values []int64) []int64 {
	result := make([]int64, 0, len(values))
	seen := make(map[int64]struct{}, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func sortSub2APIResources(resources []domain.ExternalResource) {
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
}

func setTimeAttribute(attributes map[string]any, key string, value *time.Time) {
	if value != nil && !value.IsZero() {
		attributes[key] = value.UTC()
	}
}

func toMicrounits(value float64) (int64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > float64(math.MaxInt64)/1_000_000 {
		return 0, errors.New("Sub2API usage response contained an invalid cost")
	}
	return int64(math.Round(value * 1_000_000)), nil
}
