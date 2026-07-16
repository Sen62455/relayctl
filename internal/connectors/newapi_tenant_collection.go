package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	newAPITenantPageSize       = 100
	newAPIMaxTenantPages       = 1000
	newAPIMaxSubscriptionUsers = 1000
	newAPISubscriptionWorkers  = 6
)

type newAPIUser struct {
	ID           int    `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Role         int    `json:"role"`
	Status       int    `json:"status"`
	Email        string `json:"email"`
	Quota        int64  `json:"quota"`
	UsedQuota    int64  `json:"used_quota"`
	RequestCount int64  `json:"request_count"`
	Group        string `json:"group"`
	CreatedAt    int64  `json:"created_at"`
	LastLoginAt  int64  `json:"last_login_at"`
}

type newAPIToken struct {
	ID                 int     `json:"id"`
	UserID             int     `json:"user_id"`
	Key                string  `json:"key"`
	Status             int     `json:"status"`
	Name               string  `json:"name"`
	CreatedTime        int64   `json:"created_time"`
	AccessedTime       int64   `json:"accessed_time"`
	ExpiredTime        int64   `json:"expired_time"`
	RemainQuota        int64   `json:"remain_quota"`
	UnlimitedQuota     bool    `json:"unlimited_quota"`
	ModelLimitsEnabled bool    `json:"model_limits_enabled"`
	ModelLimits        string  `json:"model_limits"`
	AllowIPs           *string `json:"allow_ips"`
	UsedQuota          int64   `json:"used_quota"`
	Group              string  `json:"group"`
	CrossGroupRetry    bool    `json:"cross_group_retry"`
}

type newAPIRedemption struct {
	ID           int    `json:"id"`
	UserID       int    `json:"user_id"`
	Key          string `json:"key"`
	Status       int    `json:"status"`
	Name         string `json:"name"`
	Quota        int64  `json:"quota"`
	CreatedTime  int64  `json:"created_time"`
	RedeemedTime int64  `json:"redeemed_time"`
	UsedUserID   int    `json:"used_user_id"`
	ExpiredTime  int64  `json:"expired_time"`
}

type newAPISubscriptionPlanDTO struct {
	Plan newAPISubscriptionPlan `json:"plan"`
}

type newAPISubscriptionPlan struct {
	ID                      int     `json:"id"`
	Title                   string  `json:"title"`
	Subtitle                string  `json:"subtitle"`
	PriceAmount             float64 `json:"price_amount"`
	Currency                string  `json:"currency"`
	DurationUnit            string  `json:"duration_unit"`
	DurationValue           int     `json:"duration_value"`
	CustomSeconds           int64   `json:"custom_seconds"`
	Enabled                 bool    `json:"enabled"`
	SortOrder               int     `json:"sort_order"`
	AllowBalancePay         *bool   `json:"allow_balance_pay"`
	AllowWalletOverflow     *bool   `json:"allow_wallet_overflow"`
	MaxPurchasePerUser      int     `json:"max_purchase_per_user"`
	UpgradeGroup            string  `json:"upgrade_group"`
	DowngradeGroup          string  `json:"downgrade_group"`
	TotalAmount             int64   `json:"total_amount"`
	QuotaResetPeriod        string  `json:"quota_reset_period"`
	QuotaResetCustomSeconds int64   `json:"quota_reset_custom_seconds"`
	CreatedAt               int64   `json:"created_at"`
	UpdatedAt               int64   `json:"updated_at"`
}

type newAPIUserSubscriptionSummary struct {
	Subscription *newAPIUserSubscription `json:"subscription"`
}

type newAPIUserSubscription struct {
	ID                  int    `json:"id"`
	UserID              int    `json:"user_id"`
	PlanID              int    `json:"plan_id"`
	AmountTotal         int64  `json:"amount_total"`
	AmountUsed          int64  `json:"amount_used"`
	StartTime           int64  `json:"start_time"`
	EndTime             int64  `json:"end_time"`
	Status              string `json:"status"`
	Source              string `json:"source"`
	LastResetTime       int64  `json:"last_reset_time"`
	NextResetTime       int64  `json:"next_reset_time"`
	UpgradeGroup        string `json:"upgrade_group"`
	DowngradeGroup      string `json:"downgrade_group"`
	AllowWalletOverflow bool   `json:"allow_wallet_overflow"`
	CreatedAt           int64  `json:"created_at"`
	UpdatedAt           int64  `json:"updated_at"`
}

func collectNewAPITenantResources(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	collectedAt time.Time,
) ([]domain.ExternalResource, []string, error) {
	status, quotaAvailable, err := getNewAPIQuotaStatus(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	users, usersAvailable, err := collectNewAPIUsers(ctx, client, headers)
	if err != nil {
		return nil, nil, err
	}
	resources := make([]domain.ExternalResource, 0)
	kinds := make([]string, 0, 6)
	if usersAvailable {
		kinds = append(kinds, domain.TenantResourceUser)
		for _, user := range users {
			resources = append(resources, newAPIUserResource(user, status.QuotaPerUnit, quotaAvailable, collectedAt))
		}
	}
	if tokens, available, err := collectNewAPITokens(ctx, client, headers); err != nil {
		return nil, nil, err
	} else if available {
		kinds = append(kinds, domain.TenantResourceToken)
		for _, token := range tokens {
			resources = append(resources, newAPITokenResource(token, status.QuotaPerUnit, quotaAvailable, collectedAt))
		}
	}
	if plans, available, err := collectNewAPIPlans(ctx, client, headers); err != nil {
		return nil, nil, err
	} else if available {
		kinds = append(kinds, domain.TenantResourcePlan)
		for _, plan := range plans {
			resources = append(resources, newAPIPlanResource(plan.Plan, status.QuotaPerUnit, quotaAvailable, collectedAt))
		}
	}
	if usersAvailable {
		subscriptions, available, err := collectNewAPISubscriptions(ctx, client, headers, users)
		if err != nil {
			return nil, nil, err
		}
		if available {
			kinds = append(kinds, domain.TenantResourceSubscription)
			for _, subscription := range subscriptions {
				resources = append(resources, newAPISubscriptionResource(subscription, status.QuotaPerUnit, quotaAvailable, collectedAt))
			}
		}
	}
	if redemptions, available, err := collectNewAPIRedemptions(ctx, client, headers); err != nil {
		return nil, nil, err
	} else if available {
		kinds = append(kinds, domain.TenantResourceRedemption)
		for _, redemption := range redemptions {
			resources = append(resources, newAPIRedemptionResource(redemption, status.QuotaPerUnit, quotaAvailable, collectedAt))
		}
	}
	return resources, kinds, nil
}

func getNewAPIQuotaStatus(ctx context.Context, client *remoteClient) (newAPIStatus, bool, error) {
	response, err := client.getResponse(ctx, "/api/status", nil)
	if err != nil {
		if newAPIEnhancementUnavailable(err) {
			return newAPIStatus{}, false, nil
		}
		return newAPIStatus{}, false, err
	}
	var payload newAPIEnvelope[newAPIStatus]
	if err := json.Unmarshal(response.Body, &payload); err != nil || !payload.Success {
		return newAPIStatus{}, false, errors.New("decode NewAPI quota status response")
	}
	return payload.Data, payload.Data.QuotaPerUnit > 0, nil
}

func collectNewAPIUsers(ctx context.Context, client *remoteClient, headers map[string]string) ([]newAPIUser, bool, error) {
	result := make([]newAPIUser, 0)
	for page := 1; page <= newAPIMaxTenantPages; page++ {
		path := "/api/user/?p=" + strconv.Itoa(page) + "&page_size=" + strconv.Itoa(newAPITenantPageSize)
		var payload newAPIEnvelope[newAPIPage[newAPIUser]]
		available, err := decodeNewAPISensitive(ctx, client, path, headers, &payload)
		if err != nil || !available {
			return result, available, err
		}
		if !payload.Success {
			return nil, false, errors.New("NewAPI users API reported failure")
		}
		result = append(result, payload.Data.Items...)
		if len(result) >= payload.Data.Total || len(payload.Data.Items) == 0 {
			return result, true, nil
		}
	}
	return nil, false, fmt.Errorf("NewAPI users response exceeded %d pages", newAPIMaxTenantPages)
}

func collectNewAPITokens(ctx context.Context, client *remoteClient, headers map[string]string) ([]newAPIToken, bool, error) {
	result := make([]newAPIToken, 0)
	for page := 1; page <= newAPIMaxTenantPages; page++ {
		path := "/api/token/?p=" + strconv.Itoa(page) + "&size=" + strconv.Itoa(newAPITenantPageSize)
		var payload newAPIEnvelope[newAPIPage[newAPIToken]]
		available, err := decodeNewAPISensitive(ctx, client, path, headers, &payload)
		if err != nil || !available {
			return result, available, err
		}
		if !payload.Success {
			return nil, false, errors.New("NewAPI tokens API reported failure")
		}
		result = append(result, payload.Data.Items...)
		if len(result) >= payload.Data.Total || len(payload.Data.Items) == 0 {
			return result, true, nil
		}
	}
	return nil, false, fmt.Errorf("NewAPI tokens response exceeded %d pages", newAPIMaxTenantPages)
}

func collectNewAPIRedemptions(ctx context.Context, client *remoteClient, headers map[string]string) ([]newAPIRedemption, bool, error) {
	result := make([]newAPIRedemption, 0)
	for page := 1; page <= newAPIMaxTenantPages; page++ {
		path := "/api/redemption/?p=" + strconv.Itoa(page) + "&page_size=" + strconv.Itoa(newAPITenantPageSize)
		var payload newAPIEnvelope[newAPIPage[newAPIRedemption]]
		available, err := decodeNewAPISensitive(ctx, client, path, headers, &payload)
		if err != nil || !available {
			return result, available, err
		}
		if !payload.Success {
			return nil, false, errors.New("NewAPI redemptions API reported failure")
		}
		result = append(result, payload.Data.Items...)
		if len(result) >= payload.Data.Total || len(payload.Data.Items) == 0 {
			return result, true, nil
		}
	}
	return nil, false, fmt.Errorf("NewAPI redemptions response exceeded %d pages", newAPIMaxTenantPages)
}

func collectNewAPIPlans(ctx context.Context, client *remoteClient, headers map[string]string) ([]newAPISubscriptionPlanDTO, bool, error) {
	var payload newAPIEnvelope[[]newAPISubscriptionPlanDTO]
	available, err := decodeNewAPISensitive(ctx, client, "/api/subscription/admin/plans", headers, &payload)
	if err != nil || !available {
		return nil, available, err
	}
	if !payload.Success {
		return nil, false, errors.New("NewAPI subscription plans API reported failure")
	}
	return payload.Data, true, nil
}

func collectNewAPISubscriptions(ctx context.Context, client *remoteClient, headers map[string]string, users []newAPIUser) ([]newAPIUserSubscription, bool, error) {
	if len(users) > newAPIMaxSubscriptionUsers {
		users = users[:newAPIMaxSubscriptionUsers]
	}
	type result struct {
		values    []newAPIUserSubscription
		available bool
		err       error
	}
	jobs := make(chan newAPIUser)
	results := make(chan result, len(users))
	var workers sync.WaitGroup
	for range min(newAPISubscriptionWorkers, max(len(users), 1)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for user := range jobs {
				var payload newAPIEnvelope[[]newAPIUserSubscriptionSummary]
				available, err := decodeNewAPISensitive(ctx, client, "/api/subscription/admin/users/"+strconv.Itoa(user.ID)+"/subscriptions", headers, &payload)
				values := make([]newAPIUserSubscription, 0, len(payload.Data))
				if err == nil && available && payload.Success {
					for _, summary := range payload.Data {
						if summary.Subscription != nil {
							values = append(values, *summary.Subscription)
						}
					}
				} else if err == nil && available && !payload.Success {
					err = errors.New("NewAPI user subscriptions API reported failure")
				}
				results <- result{values: values, available: available, err: err}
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
	allAvailable := len(users) == 0
	values := make([]newAPIUserSubscription, 0)
	for result := range results {
		if result.err != nil {
			return nil, false, result.err
		}
		allAvailable = allAvailable || result.available
		values = append(values, result.values...)
	}
	return values, allAvailable, nil
}

func decodeNewAPISensitive(ctx context.Context, client *remoteClient, path string, headers map[string]string, target any) (bool, error) {
	response, err := client.getSensitiveResponse(ctx, path, headers)
	if err != nil {
		if newAPIEnhancementUnavailable(err) {
			return false, nil
		}
		return false, err
	}
	defer clear(response.Body)
	if err := json.Unmarshal(response.Body, target); err != nil {
		return false, errors.New("decode NewAPI tenant response")
	}
	return true, nil
}

func newAPIEnhancementUnavailable(err error) bool {
	return IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) ||
		IsStatus(err, http.StatusForbidden) || IsStatus(err, http.StatusLocked)
}

func newAPIUserResource(user newAPIUser, quotaPerUnit float64, quotaAvailable bool, at time.Time) domain.ExternalResource {
	id := strconv.Itoa(user.ID)
	name := firstText(user.DisplayName, user.Username, "User "+id)
	attributes := map[string]any{
		"username": user.Username, "email": user.Email, "role": user.Role, "group": user.Group,
		"quota": user.Quota, "usedQuota": user.UsedQuota, "requestCount": user.RequestCount,
		"currency": "USD",
	}
	if quotaAvailable {
		if balance, err := newAPIQuotaToMicrounits(user.Quota, quotaPerUnit); err == nil {
			attributes["balanceMicrounits"] = balance
		}
		if used, err := newAPIQuotaToMicrounits(user.UsedQuota, quotaPerUnit); err == nil {
			attributes["usedMicrounits"] = used
		}
	}
	setUnixAttribute(attributes, "createdAt", user.CreatedAt)
	setUnixAttribute(attributes, "lastLoginAt", user.LastLoginAt)
	return domain.ExternalResource{Kind: domain.TenantResourceUser, ExternalID: id, DisplayName: name, Status: newAPIStatusName(user.Status), Attributes: attributes, LastSeenAt: at}
}

func newAPITokenResource(token newAPIToken, quotaPerUnit float64, quotaAvailable bool, at time.Time) domain.ExternalResource {
	id := strconv.Itoa(token.ID)
	attributes := map[string]any{
		"tenantExternalId": strconv.Itoa(token.UserID), "maskedKey": maskSensitiveValue(token.Key),
		"administratorSelfOnly": true, "coverageReason": "NewAPI 官方 Token 接口只覆盖当前管理员自身",
		"unlimitedQuota": token.UnlimitedQuota, "modelLimitsEnabled": token.ModelLimitsEnabled,
		"modelLimits": token.ModelLimits, "group": token.Group, "crossGroupRetry": token.CrossGroupRetry,
		"remainQuota": token.RemainQuota, "usedQuota": token.UsedQuota, "currency": "USD",
	}
	if quotaAvailable {
		if remain, err := newAPIQuotaToMicrounits(token.RemainQuota, quotaPerUnit); err == nil {
			attributes["balanceMicrounits"] = remain
		}
		if used, err := newAPIQuotaToMicrounits(token.UsedQuota, quotaPerUnit); err == nil {
			attributes["usedMicrounits"] = used
		}
	}
	setUnixAttribute(attributes, "createdAt", token.CreatedTime)
	setUnixAttribute(attributes, "lastAccessedAt", token.AccessedTime)
	setUnixAttribute(attributes, "expiresAt", token.ExpiredTime)
	return domain.ExternalResource{Kind: domain.TenantResourceToken, ExternalID: id, DisplayName: firstText(token.Name, "Token "+id), Status: newAPIStatusName(token.Status), Attributes: attributes, LastSeenAt: at}
}

func newAPIRedemptionResource(value newAPIRedemption, quotaPerUnit float64, quotaAvailable bool, at time.Time) domain.ExternalResource {
	id := strconv.Itoa(value.ID)
	attributes := map[string]any{
		"maskedCode": maskSensitiveValue(value.Key), "creatorUserId": value.UserID,
		"usedUserId": value.UsedUserID, "quota": value.Quota, "currency": "USD",
	}
	if quotaAvailable {
		if amount, err := newAPIQuotaToMicrounits(value.Quota, quotaPerUnit); err == nil {
			attributes["amountMicrounits"] = amount
		}
	}
	setUnixAttribute(attributes, "createdAt", value.CreatedTime)
	setUnixAttribute(attributes, "redeemedAt", value.RedeemedTime)
	setUnixAttribute(attributes, "expiresAt", value.ExpiredTime)
	return domain.ExternalResource{Kind: domain.TenantResourceRedemption, ExternalID: id, DisplayName: firstText(value.Name, "Redemption "+id), Status: newAPIStatusName(value.Status), Attributes: attributes, LastSeenAt: at}
}

func newAPIPlanResource(plan newAPISubscriptionPlan, quotaPerUnit float64, quotaAvailable bool, at time.Time) domain.ExternalResource {
	id := strconv.Itoa(plan.ID)
	price, _ := toMicrounits(plan.PriceAmount)
	attributes := map[string]any{
		"subtitle": plan.Subtitle, "priceMicrounits": price, "currency": firstText(strings.ToUpper(plan.Currency), "USD"),
		"durationUnit": plan.DurationUnit, "durationValue": plan.DurationValue, "customSeconds": plan.CustomSeconds,
		"sortOrder": plan.SortOrder, "maxPurchasePerUser": plan.MaxPurchasePerUser,
		"upgradeGroup": plan.UpgradeGroup, "downgradeGroup": plan.DowngradeGroup,
		"totalAmount": plan.TotalAmount, "quotaResetPeriod": plan.QuotaResetPeriod,
		"quotaResetCustomSeconds": plan.QuotaResetCustomSeconds,
	}
	if plan.AllowBalancePay != nil {
		attributes["allowBalancePay"] = *plan.AllowBalancePay
	}
	if plan.AllowWalletOverflow != nil {
		attributes["allowWalletOverflow"] = *plan.AllowWalletOverflow
	}
	if quotaAvailable {
		if amount, err := newAPIQuotaToMicrounits(plan.TotalAmount, quotaPerUnit); err == nil {
			attributes["totalAmountMicrounits"] = amount
		}
	}
	return domain.ExternalResource{Kind: domain.TenantResourcePlan, ExternalID: id, DisplayName: firstText(plan.Title, "Plan "+id), Status: map[bool]string{true: "enabled", false: "disabled"}[plan.Enabled], Attributes: attributes, LastSeenAt: at}
}

func newAPISubscriptionResource(value newAPIUserSubscription, quotaPerUnit float64, quotaAvailable bool, at time.Time) domain.ExternalResource {
	id := strconv.Itoa(value.ID)
	attributes := map[string]any{
		"tenantExternalId": strconv.Itoa(value.UserID), "planId": value.PlanID,
		"amountTotal": value.AmountTotal, "amountUsed": value.AmountUsed, "source": value.Source,
		"upgradeGroup": value.UpgradeGroup, "downgradeGroup": value.DowngradeGroup,
		"allowWalletOverflow": value.AllowWalletOverflow, "currency": "USD",
	}
	if quotaAvailable {
		if total, err := newAPIQuotaToMicrounits(value.AmountTotal, quotaPerUnit); err == nil {
			attributes["amountTotalMicrounits"] = total
		}
		if used, err := newAPIQuotaToMicrounits(value.AmountUsed, quotaPerUnit); err == nil {
			attributes["amountUsedMicrounits"] = used
		}
	}
	for key, unix := range map[string]int64{"startsAt": value.StartTime, "expiresAt": value.EndTime, "lastResetAt": value.LastResetTime, "nextResetAt": value.NextResetTime} {
		setUnixAttribute(attributes, key, unix)
	}
	return domain.ExternalResource{Kind: domain.TenantResourceSubscription, ExternalID: id, DisplayName: "Subscription " + id, Status: strings.TrimSpace(value.Status), Attributes: attributes, LastSeenAt: at}
}

func setUnixAttribute(attributes map[string]any, key string, value int64) {
	if value > 0 {
		attributes[key] = time.Unix(value, 0).UTC()
	}
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func maskSensitiveValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) <= 8 {
		return strings.Repeat("*", len(value))
	}
	return value[:4] + strings.Repeat("*", 8) + value[len(value)-4:]
}

func newAPIStatusName(value int) string {
	if value == 1 {
		return "enabled"
	}
	return "disabled"
}

func newAPIQuery(values map[string]string) string {
	query := url.Values{}
	for key, value := range values {
		query.Set(key, value)
	}
	return query.Encode()
}

func sortNewAPITenantResources(resources []domain.ExternalResource) {
	sort.Slice(resources, func(i, j int) bool { return resources[i].Kind < resources[j].Kind })
}
