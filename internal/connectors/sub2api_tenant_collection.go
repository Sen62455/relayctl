package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	sub2APITenantPageSize     = 100
	sub2APIMaxTenantPages     = 1000
	sub2APIMaxEnrichmentUsers = 1000
	sub2APITenantWorkers      = 6
)

type sub2APITenantUser struct {
	ID                 int64                 `json:"id"`
	Email              string                `json:"email"`
	Username           string                `json:"username"`
	Role               string                `json:"role"`
	Balance            float64               `json:"balance"`
	FrozenBalance      float64               `json:"frozen_balance"`
	Concurrency        int                   `json:"concurrency"`
	CurrentConcurrency int                   `json:"current_concurrency"`
	Status             string                `json:"status"`
	AllowedGroups      []int64               `json:"allowed_groups"`
	LastActiveAt       *time.Time            `json:"last_active_at"`
	LastUsedAt         *time.Time            `json:"last_used_at"`
	CreatedAt          time.Time             `json:"created_at"`
	UpdatedAt          time.Time             `json:"updated_at"`
	TotalRecharged     float64               `json:"total_recharged"`
	RPMLimit           int                   `json:"rpm_limit"`
	Subscriptions      []sub2APISubscription `json:"subscriptions"`
}

type sub2APISubscription struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	GroupID            int64      `json:"group_id"`
	StartsAt           time.Time  `json:"starts_at"`
	ExpiresAt          time.Time  `json:"expires_at"`
	Status             string     `json:"status"`
	DailyWindowStart   *time.Time `json:"daily_window_start"`
	WeeklyWindowStart  *time.Time `json:"weekly_window_start"`
	MonthlyWindowStart *time.Time `json:"monthly_window_start"`
	DailyUsageUSD      float64    `json:"daily_usage_usd"`
	WeeklyUsageUSD     float64    `json:"weekly_usage_usd"`
	MonthlyUsageUSD    float64    `json:"monthly_usage_usd"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	RevokedAt          *time.Time `json:"revoked_at"`
}

type sub2APITenantKey struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	Key                string     `json:"key"`
	Name               string     `json:"name"`
	GroupID            *int64     `json:"group_id"`
	Status             string     `json:"status"`
	LastUsedAt         *time.Time `json:"last_used_at"`
	Quota              float64    `json:"quota"`
	QuotaUsed          float64    `json:"quota_used"`
	ExpiresAt          *time.Time `json:"expires_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	CurrentConcurrency int        `json:"current_concurrency"`
	RateLimit5h        float64    `json:"rate_limit_5h"`
	RateLimit1d        float64    `json:"rate_limit_1d"`
	RateLimit7d        float64    `json:"rate_limit_7d"`
	Usage5h            float64    `json:"usage_5h"`
	Usage1d            float64    `json:"usage_1d"`
	Usage7d            float64    `json:"usage_7d"`
	Reset5hAt          *time.Time `json:"reset_5h_at"`
	Reset1dAt          *time.Time `json:"reset_1d_at"`
	Reset7dAt          *time.Time `json:"reset_7d_at"`
}

type sub2APIRPMStatus struct {
	UserRPMUsed  int                     `json:"user_rpm_used"`
	UserRPMLimit int                     `json:"user_rpm_limit"`
	PerGroup     []sub2APIGroupRPMStatus `json:"per_group"`
}

type sub2APIGroupRPMStatus struct {
	GroupID   int64  `json:"group_id"`
	GroupName string `json:"group_name"`
	Used      int    `json:"used"`
	Limit     int    `json:"limit"`
	Source    string `json:"source"`
}

type sub2APIPlatformQuotaEnvelope struct {
	PlatformQuotas []sub2APIPlatformQuota `json:"platform_quotas"`
}

type sub2APIPlatformQuota struct {
	Platform              string     `json:"platform"`
	DailyUsageUSD         float64    `json:"daily_usage_usd"`
	DailyLimitUSD         *float64   `json:"daily_limit_usd"`
	DailyWindowResetsAt   *time.Time `json:"daily_window_resets_at"`
	WeeklyUsageUSD        float64    `json:"weekly_usage_usd"`
	WeeklyLimitUSD        *float64   `json:"weekly_limit_usd"`
	WeeklyWindowResetsAt  *time.Time `json:"weekly_window_resets_at"`
	MonthlyUsageUSD       float64    `json:"monthly_usage_usd"`
	MonthlyLimitUSD       *float64   `json:"monthly_limit_usd"`
	MonthlyWindowResetsAt *time.Time `json:"monthly_window_resets_at"`
}

type sub2APITenantEnrichment struct {
	userID          int64
	keys            []sub2APITenantKey
	keysAvailable   bool
	rpm             *sub2APIRPMStatus
	quotas          []sub2APIPlatformQuota
	quotasAvailable bool
	err             error
}

func collectSub2APITenantResources(ctx context.Context, client *remoteClient, key string, at time.Time) ([]domain.ExternalResource, []string, error) {
	headers := map[string]string{"x-api-key": key}
	users, available, err := collectSub2APITenantUsers(ctx, client, headers)
	if err != nil || !available {
		return nil, nil, err
	}
	resources := make([]domain.ExternalResource, 0, len(users))
	userIndex := make(map[int64]int, len(users))
	for index, user := range users {
		userIndex[user.ID] = index
		resources = append(resources, sub2APITenantUserResource(user, nil, at))
	}
	enrichments, err := collectSub2APITenantEnrichments(ctx, client, headers, users)
	if err != nil {
		return nil, nil, err
	}
	keysAvailable, quotasAvailable := false, false
	for _, enrichment := range enrichments {
		keysAvailable = keysAvailable || enrichment.keysAvailable
		quotasAvailable = quotasAvailable || enrichment.quotasAvailable
		index, exists := userIndex[enrichment.userID]
		if !exists {
			continue
		}
		user := users[index]
		resources[index] = sub2APITenantUserResource(user, enrichment.rpm, at)
		for index := range enrichment.keys {
			resources = append(resources, sub2APITenantKeyResource(enrichment.keys[index], at))
			enrichment.keys[index].Key = ""
		}
		for _, quota := range enrichment.quotas {
			resources = append(resources, sub2APIPlatformQuotaResource(user.ID, quota, at))
		}
	}
	for _, user := range users {
		for _, subscription := range user.Subscriptions {
			resources = append(resources, sub2APISubscriptionResource(subscription, user.ID, at))
		}
	}
	kinds := []string{domain.TenantResourceUser, domain.TenantResourceSubscription}
	if keysAvailable {
		kinds = append(kinds, domain.TenantResourceToken)
	}
	if quotasAvailable {
		kinds = append(kinds, domain.TenantResourceQuota)
	}
	return resources, kinds, nil
}

func collectSub2APITenantUsers(ctx context.Context, client *remoteClient, headers map[string]string) ([]sub2APITenantUser, bool, error) {
	result := make([]sub2APITenantUser, 0)
	for page := 1; page <= sub2APIMaxTenantPages; page++ {
		path := fmt.Sprintf("/api/v1/admin/users?page=%d&page_size=%d&sort_by=created_at&sort_order=asc&include_subscriptions=true", page, sub2APITenantPageSize)
		var payload sub2APIEnvelope[sub2APIPaginated[sub2APITenantUser]]
		available, err := decodeSub2APISensitive(ctx, client, path, headers, &payload)
		if err != nil || !available {
			return result, available, err
		}
		if payload.Code != 0 {
			return nil, false, errors.New("Sub2API users API reported failure")
		}
		result = append(result, payload.Data.Items...)
		if page >= max(payload.Data.Pages, 1) {
			return result, true, nil
		}
	}
	return nil, false, fmt.Errorf("Sub2API users response exceeded %d pages", sub2APIMaxTenantPages)
}

func collectSub2APITenantEnrichments(ctx context.Context, client *remoteClient, headers map[string]string, users []sub2APITenantUser) ([]sub2APITenantEnrichment, error) {
	if len(users) > sub2APIMaxEnrichmentUsers {
		users = users[:sub2APIMaxEnrichmentUsers]
	}
	jobs := make(chan sub2APITenantUser)
	results := make(chan sub2APITenantEnrichment, len(users))
	var workers sync.WaitGroup
	for range min(sub2APITenantWorkers, max(len(users), 1)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for user := range jobs {
				enrichment := sub2APITenantEnrichment{userID: user.ID}
				enrichment.keys, enrichment.keysAvailable, enrichment.err = collectSub2APIUserKeys(ctx, client, headers, user.ID)
				if enrichment.err == nil {
					enrichment.rpm, _, enrichment.err = collectSub2APIRPM(ctx, client, headers, user.ID)
				}
				if enrichment.err == nil {
					enrichment.quotas, enrichment.quotasAvailable, enrichment.err = collectSub2APIQuotas(ctx, client, headers, user.ID)
				}
				results <- enrichment
			}
		}()
	}
	go func() {
		for _, user := range users {
			jobs <- user
		}
		close(jobs)
		workers.Wait()
		close(results)
	}()
	result := make([]sub2APITenantEnrichment, 0, len(users))
	for enrichment := range results {
		if enrichment.err != nil {
			return nil, enrichment.err
		}
		result = append(result, enrichment)
	}
	return result, nil
}

func collectSub2APIUserKeys(ctx context.Context, client *remoteClient, headers map[string]string, userID int64) ([]sub2APITenantKey, bool, error) {
	result := make([]sub2APITenantKey, 0)
	for page := 1; page <= sub2APIMaxTenantPages; page++ {
		path := fmt.Sprintf("/api/v1/admin/users/%d/api-keys?page=%d&page_size=%d&sort_by=created_at&sort_order=asc", userID, page, sub2APITenantPageSize)
		var payload sub2APIEnvelope[sub2APIPaginated[sub2APITenantKey]]
		available, err := decodeSub2APISensitive(ctx, client, path, headers, &payload)
		if err != nil || !available {
			return result, available, err
		}
		if payload.Code != 0 {
			return nil, false, errors.New("Sub2API API keys API reported failure")
		}
		result = append(result, payload.Data.Items...)
		if page >= max(payload.Data.Pages, 1) {
			return result, true, nil
		}
	}
	return nil, false, fmt.Errorf("Sub2API API keys response exceeded %d pages", sub2APIMaxTenantPages)
}

func collectSub2APIRPM(ctx context.Context, client *remoteClient, headers map[string]string, userID int64) (*sub2APIRPMStatus, bool, error) {
	var payload sub2APIEnvelope[sub2APIRPMStatus]
	available, err := decodeSub2APISensitive(ctx, client, fmt.Sprintf("/api/v1/admin/users/%d/rpm-status", userID), headers, &payload)
	if err != nil || !available {
		return nil, available, err
	}
	if payload.Code != 0 {
		return nil, false, errors.New("Sub2API RPM status API reported failure")
	}
	return &payload.Data, true, nil
}

func collectSub2APIQuotas(ctx context.Context, client *remoteClient, headers map[string]string, userID int64) ([]sub2APIPlatformQuota, bool, error) {
	var payload sub2APIEnvelope[sub2APIPlatformQuotaEnvelope]
	available, err := decodeSub2APISensitive(ctx, client, fmt.Sprintf("/api/v1/admin/users/%d/platform-quotas", userID), headers, &payload)
	if err != nil || !available {
		return nil, available, err
	}
	if payload.Code != 0 {
		return nil, false, errors.New("Sub2API platform quotas API reported failure")
	}
	return payload.Data.PlatformQuotas, true, nil
}

func decodeSub2APISensitive(ctx context.Context, client *remoteClient, path string, headers map[string]string, target any) (bool, error) {
	response, err := client.getSensitiveResponse(ctx, path, headers)
	if err != nil {
		if sub2APITenantUnavailable(err) {
			return false, nil
		}
		return false, err
	}
	defer clear(response.Body)
	if err := json.Unmarshal(response.Body, target); err != nil {
		return false, errors.New("decode Sub2API tenant response")
	}
	return true, nil
}

func sub2APITenantUnavailable(err error) bool {
	return IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) ||
		IsStatus(err, http.StatusForbidden) || IsStatus(err, http.StatusNotImplemented)
}

func sub2APITenantUserResource(user sub2APITenantUser, rpm *sub2APIRPMStatus, at time.Time) domain.ExternalResource {
	id := strconv.FormatInt(user.ID, 10)
	balance, _ := toMicrounits(user.Balance)
	frozen, _ := toMicrounits(user.FrozenBalance)
	recharged, _ := toMicrounits(user.TotalRecharged)
	attributes := map[string]any{
		"email": user.Email, "username": user.Username, "role": user.Role,
		"balanceMicrounits": balance, "frozenBalanceMicrounits": frozen,
		"totalRechargedMicrounits": recharged, "currency": "USD",
		"concurrency": user.Concurrency, "currentConcurrency": user.CurrentConcurrency,
		"allowedGroupIds": user.AllowedGroups, "rpmLimit": user.RPMLimit,
	}
	setTimeAttribute(attributes, "lastActiveAt", user.LastActiveAt)
	setTimeAttribute(attributes, "lastUsedAt", user.LastUsedAt)
	if rpm != nil {
		attributes["rpmUsed"] = rpm.UserRPMUsed
		attributes["rpmEffectiveLimit"] = rpm.UserRPMLimit
		attributes["rpmGroups"] = rpm.PerGroup
	}
	return domain.ExternalResource{Kind: domain.TenantResourceUser, ExternalID: id, DisplayName: firstText(user.Username, user.Email, "User "+id), Status: user.Status, Attributes: attributes, LastSeenAt: at}
}

func sub2APITenantKeyResource(key sub2APITenantKey, at time.Time) domain.ExternalResource {
	id := strconv.FormatInt(key.ID, 10)
	quota, _ := toMicrounits(key.Quota)
	used, _ := toMicrounits(key.QuotaUsed)
	attributes := map[string]any{
		"tenantExternalId": strconv.FormatInt(key.UserID, 10), "maskedKey": maskSensitiveValue(key.Key),
		"quotaMicrounits": quota, "usedMicrounits": used, "balanceMicrounits": max(quota-used, 0),
		"currency": "USD", "currentConcurrency": key.CurrentConcurrency,
	}
	if key.GroupID != nil {
		attributes["groupId"] = *key.GroupID
	}
	for name, value := range map[string]float64{"rateLimit5h": key.RateLimit5h, "rateLimit1d": key.RateLimit1d, "rateLimit7d": key.RateLimit7d, "usage5h": key.Usage5h, "usage1d": key.Usage1d, "usage7d": key.Usage7d} {
		if amount, err := toMicrounits(value); err == nil {
			attributes[name+"Microunits"] = amount
		}
	}
	setTimeAttribute(attributes, "lastUsedAt", key.LastUsedAt)
	setTimeAttribute(attributes, "expiresAt", key.ExpiresAt)
	setTimeAttribute(attributes, "reset5hAt", key.Reset5hAt)
	setTimeAttribute(attributes, "reset1dAt", key.Reset1dAt)
	setTimeAttribute(attributes, "reset7dAt", key.Reset7dAt)
	return domain.ExternalResource{Kind: domain.TenantResourceToken, ExternalID: id, DisplayName: firstText(key.Name, "API Key "+id), Status: key.Status, Attributes: attributes, LastSeenAt: at}
}

func sub2APISubscriptionResource(value sub2APISubscription, fallbackUserID int64, at time.Time) domain.ExternalResource {
	userID := value.UserID
	if userID <= 0 {
		userID = fallbackUserID
	}
	id := strconv.FormatInt(value.ID, 10)
	daily, _ := toMicrounits(value.DailyUsageUSD)
	weekly, _ := toMicrounits(value.WeeklyUsageUSD)
	monthly, _ := toMicrounits(value.MonthlyUsageUSD)
	attributes := map[string]any{
		"tenantExternalId": strconv.FormatInt(userID, 10), "groupId": value.GroupID,
		"startsAt": value.StartsAt, "expiresAt": value.ExpiresAt,
		"dailyUsageMicrounits": daily, "weeklyUsageMicrounits": weekly,
		"monthlyUsageMicrounits": monthly, "currency": "USD",
	}
	setTimeAttribute(attributes, "revokedAt", value.RevokedAt)
	return domain.ExternalResource{Kind: domain.TenantResourceSubscription, ExternalID: id, DisplayName: "Subscription " + id, Status: value.Status, Attributes: attributes, LastSeenAt: at}
}

func sub2APIPlatformQuotaResource(userID int64, quota sub2APIPlatformQuota, at time.Time) domain.ExternalResource {
	platform := strings.TrimSpace(quota.Platform)
	id := strconv.FormatInt(userID, 10) + ":" + platform
	attributes := map[string]any{"tenantExternalId": strconv.FormatInt(userID, 10), "platform": platform, "currency": "USD"}
	for name, value := range map[string]float64{"dailyUsage": quota.DailyUsageUSD, "weeklyUsage": quota.WeeklyUsageUSD, "monthlyUsage": quota.MonthlyUsageUSD} {
		if amount, err := toMicrounits(value); err == nil {
			attributes[name+"Microunits"] = amount
		}
	}
	for name, value := range map[string]*float64{"dailyLimit": quota.DailyLimitUSD, "weeklyLimit": quota.WeeklyLimitUSD, "monthlyLimit": quota.MonthlyLimitUSD} {
		if value != nil {
			if amount, err := toMicrounits(*value); err == nil {
				attributes[name+"Microunits"] = amount
			}
		}
	}
	setTimeAttribute(attributes, "dailyResetsAt", quota.DailyWindowResetsAt)
	setTimeAttribute(attributes, "weeklyResetsAt", quota.WeeklyWindowResetsAt)
	setTimeAttribute(attributes, "monthlyResetsAt", quota.MonthlyWindowResetsAt)
	return domain.ExternalResource{Kind: domain.TenantResourceQuota, ExternalID: id, DisplayName: platform + " quota", Status: "active", Attributes: attributes, LastSeenAt: at}
}
