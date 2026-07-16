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

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	sub2APIUserBalanceForm     = "tenant-user-balance"
	sub2APIUserRPMForm         = "tenant-user-rpm"
	sub2APIKeyGroupForm        = "tenant-key-group"
	sub2APIKeyRateResetForm    = "tenant-key-rate-reset"
	sub2APIPlatformQuotaPrefix = "tenant-platform-quota-"
	sub2APIMaxTenantAmountUSD  = 1_000_000_000.0
)

var sub2APIQuotaPlatforms = []string{"anthropic", "openai", "gemini", "antigravity", "grok"}

type sub2APIPlatformQuotaInput struct {
	Platform        string   `json:"platform"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
}

func sub2APITenantResourceForms(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if resource.DeletedAt != nil {
		return []domain.ResourceFormDefinition{}
	}
	requireApproval := func(id, label, description string) domain.ResourceFormDefinition {
		return domain.ResourceFormDefinition{ID: id, Label: label, Description: description, Tone: "warning", RequiresApproval: true}
	}
	switch resource.Kind {
	case domain.TenantResourceUser:
		if !positiveSub2APIResourceID(resource.ExternalID) {
			return []domain.ResourceFormDefinition{}
		}
		forms := make([]domain.ResourceFormDefinition, 0, 7)
		if supportsCapability(actionContext, CapabilitySub2APIUserBalanceWrite) {
			forms = append(forms, requireApproval(sub2APIUserBalanceForm, "用户余额", "按覆盖、增加或扣减方式调整用户美元余额。"))
		}
		if supportsCapability(actionContext, CapabilitySub2APIUserRPMWrite) {
			forms = append(forms, requireApproval(sub2APIUserRPMForm, "用户 RPM", "设置用户级每分钟请求上限，0 表示使用平台默认值。"))
		}
		if supportsCapability(actionContext, CapabilitySub2APIPlatformQuotaWrite) {
			for _, platform := range sub2APIQuotaPlatforms {
				forms = append(forms, requireApproval(sub2APIPlatformQuotaPrefix+platform, platformLabel(platform)+" 平台配额", "设置该用户在指定平台的日、周、月美元配额。"))
			}
		}
		return forms
	case domain.TenantResourceToken:
		if !positiveSub2APIResourceID(resource.ExternalID) || sub2APITenantID(resource) <= 0 {
			return []domain.ResourceFormDefinition{}
		}
		forms := make([]domain.ResourceFormDefinition, 0, 2)
		if supportsCapability(actionContext, CapabilitySub2APIKeyGroupWrite) {
			forms = append(forms, requireApproval(sub2APIKeyGroupForm, "API Key 分组", "绑定或解绑 API Key 的固定调度分组。"))
		}
		if supportsCapability(actionContext, CapabilitySub2APIKeyRateResetWrite) {
			forms = append(forms, requireApproval(sub2APIKeyRateResetForm, "重置限速用量", "归零 API Key 的 5 小时、1 天和 7 天限速用量。"))
		}
		return forms
	}
	return []domain.ResourceFormDefinition{}
}

func isSub2APITenantForm(formID string) bool {
	if strings.HasPrefix(formID, sub2APIPlatformQuotaPrefix) {
		return sub2APIQuotaPlatformFromForm(formID) != ""
	}
	switch formID {
	case sub2APIUserBalanceForm, sub2APIUserRPMForm, sub2APIKeyGroupForm, sub2APIKeyRateResetForm:
		return true
	default:
		return false
	}
}

func sub2APIGetTenantResourceForm(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string) (domain.ManagementForm, error) {
	client, headers, err := sub2APIManagementClient(target, credential)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	platform := sub2APIQuotaPlatformFromForm(formID)
	switch formID {
	case sub2APIUserBalanceForm:
		userID, err := sub2APIRequireUserResource(resource)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		user, err := sub2APIReadTenantUser(ctx, client, headers, userID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		values := map[string]any{"mode": "set", "amountUsd": roundUSD(user.Balance)}
		return domain.ManagementForm{
			ID: formID, Label: "用户余额", Revision: sub2APIFormRevision(map[string]any{"id": user.ID, "balance": roundUSD(user.Balance)}), RequiresApproval: true,
			Values: values, Warnings: []string{"余额变更会立即影响用户可继续调用的金额"},
			Fields: []domain.ManagementFormField{
				{ID: "mode", Label: "调整方式", Type: "command", Required: true, Options: []domain.ManagementFormOption{{Value: "set", Label: "覆盖"}, {Value: "add", Label: "增加"}, {Value: "subtract", Label: "扣减"}}},
				sub2APIAmountField("amountUsd", "金额 (USD)", true),
			},
		}, nil
	case sub2APIUserRPMForm:
		userID, err := sub2APIRequireUserResource(resource)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		user, err := sub2APIReadTenantUser(ctx, client, headers, userID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		minimum, maximum := float64(0), float64(1_000_000)
		values := map[string]any{"rpmLimit": user.RPMLimit}
		return domain.ManagementForm{
			ID: formID, Label: "用户 RPM", Revision: sub2APIFormRevision(map[string]any{"id": user.ID, "rpmLimit": user.RPMLimit}), RequiresApproval: true,
			Values: values, Warnings: []string{"0 表示取消用户专属 RPM 上限并使用平台默认值"},
			Fields: []domain.ManagementFormField{{ID: "rpmLimit", Label: "每分钟请求上限", Type: "integer", Required: true, Min: &minimum, Max: &maximum}},
		}, nil
	case sub2APIKeyGroupForm, sub2APIKeyRateResetForm:
		keyID, userID, err := sub2APIRequireTokenResource(resource)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		key, err := sub2APIReadTenantKey(ctx, client, headers, userID, keyID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		if formID == sub2APIKeyGroupForm {
			groups, err := getSub2APIGroups(ctx, client, headers)
			if err != nil {
				return domain.ManagementForm{}, err
			}
			options := []domain.ManagementFormOption{{Value: "0", Label: "不绑定固定分组"}}
			for _, group := range groups {
				if group.ID <= 0 || strings.TrimSpace(group.Status) != "active" {
					continue
				}
				options = append(options, domain.ManagementFormOption{Value: strconv.FormatInt(group.ID, 10), Label: firstText(group.Name, "Group "+strconv.FormatInt(group.ID, 10))})
			}
			sort.Slice(options[1:], func(i, j int) bool { return options[i+1].Label < options[j+1].Label })
			groupID := int64(0)
			if key.GroupID != nil {
				groupID = *key.GroupID
			}
			return domain.ManagementForm{
				ID: formID, Label: "API Key 分组", Revision: sub2APIKeyRevision(key), RequiresApproval: true,
				Values: map[string]any{"groupId": strconv.FormatInt(groupID, 10)}, Warnings: []string{"分组变更会立即改变此 API Key 的调度和计费路径"},
				Fields: []domain.ManagementFormField{{ID: "groupId", Label: "固定分组", Type: "select", Required: true, Options: options}},
			}, nil
		}
		return domain.ManagementForm{
			ID: formID, Label: "重置限速用量", Revision: sub2APIKeyRevision(key), RequiresApproval: true,
			Values: map[string]any{"command": "reset"}, Warnings: []string{"执行后 5 小时、1 天和 7 天限速窗口会立即归零，无法撤销"},
			Fields: []domain.ManagementFormField{{ID: "command", Label: "操作", Type: "command", Required: true, Options: []domain.ManagementFormOption{{Value: "reset", Label: "重置全部限速窗口"}}}},
		}, nil
	default:
		if platform == "" {
			return domain.ManagementForm{}, errors.New("Sub2API tenant form is not supported")
		}
		userID, err := sub2APIRequireUserResource(resource)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		quotas, err := sub2APIReadAllQuotas(ctx, client, headers, userID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		quota := sub2APIQuotaForPlatform(quotas, platform)
		values := sub2APIQuotaFormValues(quota)
		return domain.ManagementForm{
			ID: formID, Label: platformLabel(platform) + " 平台配额", Revision: sub2APIQuotaRevision(userID, quotas), RequiresApproval: true,
			Values:   values,
			Warnings: []string{"留空表示无限额，0 表示完全禁止该平台调用", "Sub2API 使用全量替换接口；RelayCtl 会保留其他平台当前配额并在执行前重新校验修订"},
			Fields: []domain.ManagementFormField{
				sub2APIAmountField("dailyLimitUsd", "每日上限 (USD)", false),
				sub2APIAmountField("weeklyLimitUsd", "每周上限 (USD)", false),
				sub2APIAmountField("monthlyLimitUsd", "每月上限 (USD)", false),
			},
		}, nil
	}
}

func sub2APIPreviewTenantResourceMutation(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (domain.ManagementMutationPreview, error) {
	form, err := sub2APIGetTenantResourceForm(ctx, target, credential, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	if request.ExpectedRevision != form.Revision {
		return domain.ManagementMutationPreview{}, fmt.Errorf("%w: Sub2API tenant resource", ErrRevisionConflict)
	}
	preview := domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: form.Label, Revision: form.Revision, Before: cloneAnyMap(form.Values), After: cloneAnyMap(form.Values),
		Impact: map[string]any{"approvalRequired": true}, Warnings: append([]string(nil), form.Warnings...),
	}
	platform := sub2APIQuotaPlatformFromForm(formID)
	switch formID {
	case sub2APIUserBalanceForm:
		mode, amount, err := sub2APIParseBalanceMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		before, _ := finiteNumber(form.Values["amountUsd"])
		after := amount
		switch mode {
		case "add":
			after = before + amount
		case "subtract":
			if amount > before {
				return domain.ManagementMutationPreview{}, errors.New("Sub2API balance subtraction exceeds current balance")
			}
			after = before - amount
		}
		preview.Before = map[string]any{"amountUsd": roundUSD(before)}
		preview.After = map[string]any{"amountUsd": roundUSD(after)}
		preview.Changed = math.Abs(after-before) >= 0.0000005
		preview.Impact["operation"] = mode
		preview.Impact["deltaUsd"] = roundUSD(after - before)
		if preview.Changed {
			preview.ChangedFields = []string{"amountUsd"}
		}
	case sub2APIUserRPMForm:
		rpm, err := sub2APIParseRPMMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.After["rpmLimit"] = rpm
		preview.Changed = !managementValuesEqual(preview.Before["rpmLimit"], rpm)
		preview.Impact["requestLimitPerMinute"] = rpm
		if preview.Changed {
			preview.ChangedFields = []string{"rpmLimit"}
		}
	case sub2APIKeyGroupForm:
		groupID, err := sub2APIParseKeyGroupMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.After["groupId"] = strconv.FormatInt(groupID, 10)
		preview.Changed = !managementValuesEqual(preview.Before["groupId"], preview.After["groupId"])
		preview.Impact["routingChanged"] = preview.Changed
		if preview.Changed {
			preview.ChangedFields = []string{"groupId"}
		}
	case sub2APIKeyRateResetForm:
		if len(request.Values) != 1 || request.Values["command"] != "reset" {
			return domain.ManagementMutationPreview{}, errors.New("Sub2API key reset form accepts only the reset command")
		}
		preview.Changed = true
		preview.ChangedFields = []string{"command"}
		preview.After["command"] = "reset"
		preview.Impact["windowsReset"] = []string{"5h", "1d", "7d"}
	default:
		if platform == "" {
			return domain.ManagementMutationPreview{}, errors.New("Sub2API tenant form is not supported")
		}
		values, err := sub2APIParseQuotaMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.After = values
		for _, field := range []string{"dailyLimitUsd", "weeklyLimitUsd", "monthlyLimitUsd"} {
			if !managementValuesEqual(preview.Before[field], preview.After[field]) {
				preview.ChangedFields = append(preview.ChangedFields, field)
			}
		}
		preview.Changed = len(preview.ChangedFields) > 0
		preview.Impact["platform"] = platform
		preview.Impact["replacementScope"] = "all-user-platform-quotas"
	}
	return preview, nil
}

func sub2APIExecuteTenantResourceMutation(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (ResourceMutationResponse, error) {
	preview, err := sub2APIPreviewTenantResourceMutation(ctx, target, credential, resource, formID, request)
	if err != nil || !preview.Changed {
		return ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: false}, err
	}
	client, headers, err := sub2APIManagementClient(target, credential)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	platform := sub2APIQuotaPlatformFromForm(formID)
	status := http.StatusOK
	switch formID {
	case sub2APIUserBalanceForm:
		userID, parseErr := sub2APIRequireUserResource(resource)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		mode, amount, parseErr := sub2APIParseBalanceMutation(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		response, writeErr := sub2APIWriteEnvelope(ctx, client, headers, http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/balance", userID), map[string]any{"balance": amount, "operation": mode, "notes": "RelayCtl approved balance change"})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := sub2APIReadTenantUser(ctx, client, headers, userID)
		expected, _ := finiteNumber(preview.After["amountUsd"])
		if readErr != nil || math.Abs(roundUSD(updated.Balance)-roundUSD(expected)) >= 0.0000005 {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("Sub2API user balance read-back did not match requested value")
		}
	case sub2APIUserRPMForm:
		userID, parseErr := sub2APIRequireUserResource(resource)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		rpm, parseErr := sub2APIParseRPMMutation(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		response, writeErr := sub2APIWriteEnvelope(ctx, client, headers, http.MethodPut, fmt.Sprintf("/api/v1/admin/users/%d", userID), map[string]any{"rpm_limit": rpm})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := sub2APIReadTenantUser(ctx, client, headers, userID)
		if readErr != nil || updated.RPMLimit != rpm {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("Sub2API user RPM read-back did not match requested value")
		}
	case sub2APIKeyGroupForm, sub2APIKeyRateResetForm:
		keyID, userID, parseErr := sub2APIRequireTokenResource(resource)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		body := map[string]any{}
		if formID == sub2APIKeyGroupForm {
			groupID, groupErr := sub2APIParseKeyGroupMutation(request.Values)
			if groupErr != nil {
				return ResourceMutationResponse{}, groupErr
			}
			body["group_id"] = groupID
		} else {
			body["reset_rate_limit_usage"] = true
		}
		response, writeErr := sub2APIWriteEnvelope(ctx, client, headers, http.MethodPut, "/api/v1/admin/api-keys/"+url.PathEscape(strconv.FormatInt(keyID, 10)), body)
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := sub2APIReadTenantKey(ctx, client, headers, userID, keyID)
		if readErr != nil {
			return ResourceMutationResponse{HTTPStatus: status}, readErr
		}
		if formID == sub2APIKeyGroupForm {
			wanted, _ := sub2APIParseKeyGroupMutation(request.Values)
			actual := int64(0)
			if updated.GroupID != nil {
				actual = *updated.GroupID
			}
			if actual != wanted {
				return ResourceMutationResponse{HTTPStatus: status}, errors.New("Sub2API API key group read-back did not match requested value")
			}
		} else if !sub2APIKeyRateUsageZero(updated) {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("Sub2API API key rate-limit reset read-back did not return zero usage")
		}
	default:
		if platform == "" {
			return ResourceMutationResponse{}, errors.New("Sub2API tenant form is not supported")
		}
		userID, parseErr := sub2APIRequireUserResource(resource)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		quotas, readErr := sub2APIReadAllQuotas(ctx, client, headers, userID)
		if readErr != nil {
			return ResourceMutationResponse{}, readErr
		}
		values, parseErr := sub2APIParseQuotaMutation(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		inputs := sub2APIReplaceQuota(quotas, platform, values)
		response, writeErr := sub2APIWriteEnvelope(ctx, client, headers, http.MethodPut, fmt.Sprintf("/api/v1/admin/users/%d/platform-quotas", userID), map[string]any{"quotas": inputs})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := sub2APIReadAllQuotas(ctx, client, headers, userID)
		if readErr != nil || !managementValuesEqual(sub2APIQuotaFormValues(sub2APIQuotaForPlatform(updated, platform)), values) {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("Sub2API platform quota read-back did not match requested values")
		}
	}
	return ResourceMutationResponse{HTTPStatus: status, Changed: true}, nil
}

func sub2APIReadTenantUser(ctx context.Context, client *remoteClient, headers map[string]string, userID int64) (sub2APITenantUser, error) {
	var payload sub2APIEnvelope[sub2APITenantUser]
	_, err := client.jsonDecodedResponse(ctx, http.MethodGet, fmt.Sprintf("/api/v1/admin/users/%d", userID), headers, nil, &payload)
	if err != nil {
		return sub2APITenantUser{}, err
	}
	if payload.Code != 0 || payload.Data.ID != userID {
		return sub2APITenantUser{}, ErrResourceMissing
	}
	return payload.Data, nil
}

func sub2APIReadTenantKey(ctx context.Context, client *remoteClient, headers map[string]string, userID, keyID int64) (sub2APITenantKey, error) {
	keys, available, err := collectSub2APIUserKeys(ctx, client, headers, userID)
	if err != nil {
		return sub2APITenantKey{}, err
	}
	if !available {
		return sub2APITenantKey{}, errors.New("Sub2API API key read endpoint is unavailable")
	}
	for index := range keys {
		keys[index].Key = ""
	}
	for index := range keys {
		key := keys[index]
		if key.ID == keyID {
			return key, nil
		}
	}
	return sub2APITenantKey{}, ErrResourceMissing
}

func sub2APIReadAllQuotas(ctx context.Context, client *remoteClient, headers map[string]string, userID int64) ([]sub2APIPlatformQuota, error) {
	quotas, available, err := collectSub2APIQuotas(ctx, client, headers, userID)
	if err != nil {
		return nil, err
	}
	if !available {
		return nil, errors.New("Sub2API platform quota endpoint is unavailable")
	}
	sort.Slice(quotas, func(i, j int) bool { return quotas[i].Platform < quotas[j].Platform })
	return quotas, nil
}

func sub2APIWriteEnvelope(ctx context.Context, client *remoteClient, headers map[string]string, method, path string, body any) (int, error) {
	var payload sub2APIEnvelope[json.RawMessage]
	response, err := client.jsonDecodedResponse(ctx, method, path, headers, body, &payload)
	if err != nil {
		return 0, err
	}
	if payload.Code != 0 {
		return response.StatusCode, errors.New("Sub2API tenant management API reported failure")
	}
	return response.StatusCode, nil
}

func sub2APIParseBalanceMutation(values map[string]any) (string, float64, error) {
	if len(values) != 2 {
		return "", 0, errors.New("Sub2API balance form accepts only mode and amountUsd")
	}
	mode, ok := values["mode"].(string)
	mode = strings.TrimSpace(mode)
	amount, err := finiteNumber(values["amountUsd"])
	if !ok || (mode != "set" && mode != "add" && mode != "subtract") || err != nil || amount <= 0 || amount > sub2APIMaxTenantAmountUSD {
		return "", 0, errors.New("Sub2API balance mutation is invalid")
	}
	return mode, roundUSD(amount), nil
}

func sub2APIParseRPMMutation(values map[string]any) (int, error) {
	if len(values) != 1 {
		return 0, errors.New("Sub2API RPM form accepts only rpmLimit")
	}
	numeric, err := finiteNumber(values["rpmLimit"])
	if err != nil || numeric < 0 || numeric > 1_000_000 || numeric != math.Trunc(numeric) {
		return 0, errors.New("Sub2API rpmLimit must be an integer between 0 and 1000000")
	}
	return int(numeric), nil
}

func sub2APIParseKeyGroupMutation(values map[string]any) (int64, error) {
	if len(values) != 1 {
		return 0, errors.New("Sub2API API key group form accepts only groupId")
	}
	value, ok := values["groupId"].(string)
	groupID, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if !ok || err != nil || groupID < 0 {
		return 0, errors.New("Sub2API API key groupId is invalid")
	}
	return groupID, nil
}

func sub2APIParseQuotaMutation(values map[string]any) (map[string]any, error) {
	if len(values) != 3 {
		return nil, errors.New("Sub2API platform quota form contains unsupported fields")
	}
	result := make(map[string]any, 3)
	for _, field := range []string{"dailyLimitUsd", "weeklyLimitUsd", "monthlyLimitUsd"} {
		value, exists := values[field]
		if !exists {
			return nil, errors.New("Sub2API platform quota fields are required")
		}
		if value == nil || value == "" {
			result[field] = nil
			continue
		}
		numeric, err := finiteNumber(value)
		if err != nil || numeric < 0 || numeric > sub2APIMaxTenantAmountUSD {
			return nil, errors.New("Sub2API platform quota limit is out of range")
		}
		result[field] = roundUSD(numeric)
	}
	return result, nil
}

func sub2APIReplaceQuota(quotas []sub2APIPlatformQuota, platform string, values map[string]any) []sub2APIPlatformQuotaInput {
	byPlatform := make(map[string]sub2APIPlatformQuotaInput, len(quotas)+1)
	for _, quota := range quotas {
		if !validSub2APIQuotaPlatform(quota.Platform) {
			continue
		}
		byPlatform[quota.Platform] = sub2APIPlatformQuotaInput{Platform: quota.Platform, DailyLimitUSD: quota.DailyLimitUSD, WeeklyLimitUSD: quota.WeeklyLimitUSD, MonthlyLimitUSD: quota.MonthlyLimitUSD}
	}
	byPlatform[platform] = sub2APIPlatformQuotaInput{
		Platform: platform, DailyLimitUSD: optionalFloat64(values["dailyLimitUsd"]), WeeklyLimitUSD: optionalFloat64(values["weeklyLimitUsd"]), MonthlyLimitUSD: optionalFloat64(values["monthlyLimitUsd"]),
	}
	result := make([]sub2APIPlatformQuotaInput, 0, len(byPlatform))
	for _, allowed := range sub2APIQuotaPlatforms {
		if value, exists := byPlatform[allowed]; exists {
			result = append(result, value)
		}
	}
	return result
}

func sub2APIQuotaForPlatform(quotas []sub2APIPlatformQuota, platform string) sub2APIPlatformQuota {
	for _, quota := range quotas {
		if quota.Platform == platform {
			return quota
		}
	}
	return sub2APIPlatformQuota{Platform: platform}
}

func sub2APIQuotaFormValues(quota sub2APIPlatformQuota) map[string]any {
	return map[string]any{
		"dailyLimitUsd": optionalRoundedFloat(quota.DailyLimitUSD), "weeklyLimitUsd": optionalRoundedFloat(quota.WeeklyLimitUSD), "monthlyLimitUsd": optionalRoundedFloat(quota.MonthlyLimitUSD),
	}
}

func sub2APIQuotaRevision(userID int64, quotas []sub2APIPlatformQuota) string {
	values := make([]sub2APIPlatformQuotaInput, 0, len(quotas))
	for _, quota := range quotas {
		values = append(values, sub2APIPlatformQuotaInput{Platform: quota.Platform, DailyLimitUSD: quota.DailyLimitUSD, WeeklyLimitUSD: quota.WeeklyLimitUSD, MonthlyLimitUSD: quota.MonthlyLimitUSD})
	}
	return sub2APIFormRevision(map[string]any{"userId": userID, "quotas": values})
}

func sub2APIKeyRevision(key sub2APITenantKey) string {
	return sub2APIFormRevision(map[string]any{
		"id": key.ID, "userId": key.UserID, "groupId": key.GroupID,
		"usage5h": key.Usage5h, "usage1d": key.Usage1d, "usage7d": key.Usage7d,
		"reset5hAt": key.Reset5hAt, "reset1dAt": key.Reset1dAt, "reset7dAt": key.Reset7dAt,
	})
}

func sub2APIKeyRateUsageZero(key sub2APITenantKey) bool {
	return math.Abs(key.Usage5h) < 0.0000005 && math.Abs(key.Usage1d) < 0.0000005 && math.Abs(key.Usage7d) < 0.0000005
}

func sub2APIRequireUserResource(resource domain.ExternalResource) (int64, error) {
	if resource.Kind != domain.TenantResourceUser {
		return 0, errors.New("Sub2API user form is unavailable for this resource")
	}
	value, err := strconv.ParseInt(strings.TrimSpace(resource.ExternalID), 10, 64)
	if err != nil || value <= 0 {
		return 0, ErrResourceMissing
	}
	return value, nil
}

func sub2APIRequireTokenResource(resource domain.ExternalResource) (int64, int64, error) {
	if resource.Kind != domain.TenantResourceToken {
		return 0, 0, errors.New("Sub2API API key form is unavailable for this resource")
	}
	keyID, err := strconv.ParseInt(strings.TrimSpace(resource.ExternalID), 10, 64)
	userID := sub2APITenantID(resource)
	if err != nil || keyID <= 0 || userID <= 0 {
		return 0, 0, ErrResourceMissing
	}
	return keyID, userID, nil
}

func sub2APITenantID(resource domain.ExternalResource) int64 {
	value, exists := resource.Attributes["tenantExternalId"]
	if !exists {
		return 0
	}
	switch typed := value.(type) {
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return parsed
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		if typed == math.Trunc(typed) {
			return int64(typed)
		}
	}
	return 0
}

func sub2APIQuotaPlatformFromForm(formID string) string {
	if !strings.HasPrefix(formID, sub2APIPlatformQuotaPrefix) {
		return ""
	}
	platform := strings.TrimPrefix(formID, sub2APIPlatformQuotaPrefix)
	if validSub2APIQuotaPlatform(platform) {
		return platform
	}
	return ""
}

func validSub2APIQuotaPlatform(value string) bool {
	for _, platform := range sub2APIQuotaPlatforms {
		if value == platform {
			return true
		}
	}
	return false
}

func positiveSub2APIResourceID(value string) bool {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	return err == nil && parsed > 0
}

func sub2APIAmountField(id, label string, required bool) domain.ManagementFormField {
	minimum, maximum := float64(0), sub2APIMaxTenantAmountUSD
	return domain.ManagementFormField{ID: id, Label: label, Type: "number", Required: required, Min: &minimum, Max: &maximum}
}

func platformLabel(platform string) string {
	switch platform {
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "gemini":
		return "Gemini"
	case "antigravity":
		return "Antigravity"
	case "grok":
		return "Grok"
	default:
		return platform
	}
}

func optionalRoundedFloat(value *float64) any {
	if value == nil {
		return nil
	}
	return roundUSD(*value)
}

func optionalFloat64(value any) *float64 {
	if value == nil {
		return nil
	}
	numeric, err := finiteNumber(value)
	if err != nil {
		return nil
	}
	numeric = roundUSD(numeric)
	return &numeric
}

func roundUSD(value float64) float64 {
	return math.Round(value*1_000_000) / 1_000_000
}
