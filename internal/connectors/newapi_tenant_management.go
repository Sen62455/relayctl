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
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	newAPIUserQuotaForm        = "tenant-user-quota"
	newAPITokenStatusForm      = "tenant-token-status"
	newAPITokenLimitsForm      = "tenant-token-limits"
	newAPIRedemptionStatusForm = "redemption-status"
	newAPIRedemptionValueForm  = "redemption-value"
	newAPIMaxTenantAmountUSD   = 1_000_000_000.0
)

type newAPITenantClient struct {
	client       *remoteClient
	headers      map[string]string
	quotaPerUnit float64
}

type newAPITokenWritableState struct {
	ID                 int
	UserID             int
	Status             int
	Name               string
	ExpiredTime        int64
	RemainQuota        int64
	UnlimitedQuota     bool
	ModelLimitsEnabled bool
	ModelLimits        string
	AllowIPs           *string
	Group              string
	CrossGroupRetry    bool
}

type newAPIRedemptionWritableState struct {
	ID          int
	Status      int
	Name        string
	Quota       int64
	ExpiredTime int64
}

func newAPITenantResourceForms(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if resource.DeletedAt != nil || !positiveTenantResourceID(resource.ExternalID) {
		return []domain.ResourceFormDefinition{}
	}
	requireApproval := func(id, label, description string) domain.ResourceFormDefinition {
		return domain.ResourceFormDefinition{ID: id, Label: label, Description: description, Tone: "warning", RequiresApproval: true}
	}
	switch resource.Kind {
	case domain.TenantResourceUser:
		if supportsCapability(actionContext, CapabilityNewAPIUserQuotaWrite) {
			return []domain.ResourceFormDefinition{requireApproval(newAPIUserQuotaForm, "用户额度", "按覆盖、增加或扣减方式调整 NewAPI 用户额度。")}
		}
	case domain.TenantResourceToken:
		forms := make([]domain.ResourceFormDefinition, 0, 2)
		if supportsCapability(actionContext, CapabilityNewAPITokenStatusWrite) {
			forms = append(forms, requireApproval(newAPITokenStatusForm, "Token 状态", "启用或停用当前管理员自身的 Token。"))
		}
		if supportsCapability(actionContext, CapabilityNewAPITokenLimitsWrite) {
			forms = append(forms, requireApproval(newAPITokenLimitsForm, "Token 额度与有效期", "调整当前管理员自身 Token 的剩余额度、无限额度和到期时间。"))
		}
		return forms
	case domain.TenantResourceRedemption:
		forms := make([]domain.ResourceFormDefinition, 0, 2)
		if supportsCapability(actionContext, CapabilityNewAPIRedemptionStatusWrite) {
			forms = append(forms, requireApproval(newAPIRedemptionStatusForm, "兑换码状态", "启用或停用兑换码。"))
		}
		if supportsCapability(actionContext, CapabilityNewAPIRedemptionValueWrite) {
			forms = append(forms, requireApproval(newAPIRedemptionValueForm, "兑换码额度与有效期", "调整兑换码面额和到期时间。"))
		}
		return forms
	}
	return []domain.ResourceFormDefinition{}
}

func isNewAPITenantForm(formID string) bool {
	switch formID {
	case newAPIUserQuotaForm, newAPITokenStatusForm, newAPITokenLimitsForm,
		newAPIRedemptionStatusForm, newAPIRedemptionValueForm:
		return true
	default:
		return false
	}
}

func newAPIGetTenantResourceForm(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string) (domain.ManagementForm, error) {
	client, err := newAPINewTenantClient(ctx, target, credential)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	id, err := positiveTenantResourceIDValue(resource)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	switch formID {
	case newAPIUserQuotaForm:
		if resource.Kind != domain.TenantResourceUser {
			return domain.ManagementForm{}, errors.New("NewAPI user quota form is unavailable for this resource")
		}
		user, err := client.readUser(ctx, id)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		amount := newAPIQuotaUSD(user.Quota, client.quotaPerUnit)
		values := map[string]any{"mode": "override", "amountUsd": amount}
		return domain.ManagementForm{
			ID: formID, Label: "用户额度", Revision: newAPITenantRevision(map[string]any{"id": user.ID, "quota": user.Quota, "quotaPerUnit": client.quotaPerUnit}),
			RequiresApproval: true, Values: values,
			Warnings: []string{"额度变更会立即影响用户可继续调用的余额"},
			Fields: []domain.ManagementFormField{
				{ID: "mode", Label: "调整方式", Type: "command", Required: true, Options: []domain.ManagementFormOption{{Value: "override", Label: "覆盖"}, {Value: "add", Label: "增加"}, {Value: "subtract", Label: "扣减"}}},
				newAPIAmountField("amountUsd", "金额 (USD)", 0),
			},
		}, nil
	case newAPITokenStatusForm, newAPITokenLimitsForm:
		if resource.Kind != domain.TenantResourceToken {
			return domain.ManagementForm{}, errors.New("NewAPI token form is unavailable for this resource")
		}
		token, err := client.readToken(ctx, id)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		if formID == newAPITokenStatusForm {
			values := map[string]any{"status": strconv.Itoa(token.Status)}
			return domain.ManagementForm{
				ID: formID, Label: "Token 状态", Revision: newAPITenantRevision(map[string]any{"id": token.ID, "userId": token.UserID, "status": token.Status}),
				RequiresApproval: true, Values: values, Warnings: []string{"NewAPI 官方 Token 接口只允许管理当前管理员自身的 Token"},
				Fields: []domain.ManagementFormField{{ID: "status", Label: "状态", Type: "select", Required: true, Options: newAPITokenStatusOptions(token.Status)}},
			}, nil
		}
		values := map[string]any{
			"quotaUsd": newAPIQuotaUSD(token.RemainQuota, client.quotaPerUnit), "unlimitedQuota": token.UnlimitedQuota,
			"expiresAt": newAPIExpirationFormValue(token.ExpiredTime, -1),
		}
		return domain.ManagementForm{
			ID: formID, Label: "Token 额度与有效期", Revision: newAPITenantRevision(token), RequiresApproval: true,
			Values: values, Warnings: []string{"留空到期时间表示永不过期", "NewAPI 官方 Token 接口只允许管理当前管理员自身的 Token"},
			Fields: []domain.ManagementFormField{
				newAPIAmountField("quotaUsd", "剩余额度 (USD)", 0),
				{ID: "unlimitedQuota", Label: "无限额度", Type: "boolean"},
				{ID: "expiresAt", Label: "到期时间 (UTC)", Type: "datetime"},
			},
		}, nil
	case newAPIRedemptionStatusForm, newAPIRedemptionValueForm:
		if resource.Kind != domain.TenantResourceRedemption {
			return domain.ManagementForm{}, errors.New("NewAPI redemption form is unavailable for this resource")
		}
		redemption, err := client.readRedemption(ctx, id)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		if formID == newAPIRedemptionStatusForm {
			return domain.ManagementForm{
				ID: formID, Label: "兑换码状态", Revision: newAPITenantRevision(map[string]any{"id": redemption.ID, "status": redemption.Status}), RequiresApproval: true,
				Values: map[string]any{"status": strconv.Itoa(redemption.Status)}, Warnings: []string{"已使用的兑换码不能恢复为未使用状态"},
				Fields: []domain.ManagementFormField{{ID: "status", Label: "状态", Type: "select", Required: true, Options: newAPIRedemptionStatusOptions(redemption.Status)}},
			}, nil
		}
		return domain.ManagementForm{
			ID: formID, Label: "兑换码额度与有效期", Revision: newAPITenantRevision(redemption), RequiresApproval: true,
			Values:   map[string]any{"quotaUsd": newAPIQuotaUSD(redemption.Quota, client.quotaPerUnit), "expiresAt": newAPIExpirationFormValue(redemption.ExpiredTime, 0)},
			Warnings: []string{"留空到期时间表示永不过期", "修改仅影响尚未兑换的兑换码"},
			Fields:   []domain.ManagementFormField{newAPIAmountField("quotaUsd", "兑换额度 (USD)", 0), {ID: "expiresAt", Label: "到期时间 (UTC)", Type: "datetime"}},
		}, nil
	default:
		return domain.ManagementForm{}, errors.New("NewAPI tenant form is not supported")
	}
}

func newAPIPreviewTenantResourceMutation(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (domain.ManagementMutationPreview, error) {
	form, err := newAPIGetTenantResourceForm(ctx, target, credential, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	if request.ExpectedRevision != form.Revision {
		return domain.ManagementMutationPreview{}, fmt.Errorf("%w: NewAPI tenant resource", ErrRevisionConflict)
	}
	client, err := newAPINewTenantClient(ctx, target, credential)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	preview := domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: form.Label, Revision: form.Revision,
		Before: cloneAnyMap(form.Values), After: cloneAnyMap(form.Values), Impact: map[string]any{"approvalRequired": true}, Warnings: append([]string(nil), form.Warnings...),
	}
	switch formID {
	case newAPIUserQuotaForm:
		mode, amount, err := newAPIParseQuotaOperation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		currentQuota, err := newAPIUSDToQuota(amount, client.quotaPerUnit)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		beforeQuota, err := newAPIUSDToQuota(form.Values["amountUsd"], client.quotaPerUnit)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		afterQuota, err := newAPIApplyQuotaOperation(beforeQuota, currentQuota, mode)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.Before = map[string]any{"amountUsd": newAPIQuotaUSD(beforeQuota, client.quotaPerUnit)}
		preview.After = map[string]any{"amountUsd": newAPIQuotaUSD(afterQuota, client.quotaPerUnit)}
		preview.Impact["operation"] = mode
		preview.Impact["deltaUsd"] = newAPIQuotaUSD(afterQuota-beforeQuota, client.quotaPerUnit)
		preview.Changed = afterQuota != beforeQuota
		if preview.Changed {
			preview.ChangedFields = []string{"amountUsd"}
		}
	case newAPITokenStatusForm, newAPIRedemptionStatusForm:
		current, err := newAPISingleStatus(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		before, _ := strconv.Atoi(fmt.Sprint(form.Values["status"]))
		if current != before && current != 1 && current != 2 {
			return domain.ManagementMutationPreview{}, errors.New("status can only be changed to enabled or disabled")
		}
		preview.After["status"] = strconv.Itoa(current)
		preview.Changed = current != before
		if preview.Changed {
			preview.ChangedFields = []string{"status"}
		}
	case newAPITokenLimitsForm, newAPIRedemptionValueForm:
		quota, unlimited, expiresAt, err := newAPIParseValueMutation(request.Values, formID == newAPITokenLimitsForm, client.quotaPerUnit)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.After["quotaUsd"] = newAPIQuotaUSD(quota, client.quotaPerUnit)
		preview.After["expiresAt"] = newAPIExpirationFormValue(expiresAt, map[bool]int64{true: -1, false: 0}[formID == newAPITokenLimitsForm])
		if formID == newAPITokenLimitsForm {
			preview.After["unlimitedQuota"] = unlimited
		}
		for _, field := range []string{"quotaUsd", "unlimitedQuota", "expiresAt"} {
			if _, exists := preview.After[field]; exists && !managementValuesEqual(preview.Before[field], preview.After[field]) {
				preview.ChangedFields = append(preview.ChangedFields, field)
			}
		}
		preview.Changed = len(preview.ChangedFields) > 0
		preview.Impact["expires"] = expiresAt > 0
	default:
		return domain.ManagementMutationPreview{}, errors.New("NewAPI tenant form is not supported")
	}
	return preview, nil
}

func newAPIExecuteTenantResourceMutation(ctx context.Context, target Target, credential Credential, resource domain.ExternalResource, formID string, request domain.ResourceMutationRequest) (ResourceMutationResponse, error) {
	preview, err := newAPIPreviewTenantResourceMutation(ctx, target, credential, resource, formID, request)
	if err != nil || !preview.Changed {
		return ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: false}, err
	}
	client, err := newAPINewTenantClient(ctx, target, credential)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	id, err := positiveTenantResourceIDValue(resource)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	status := http.StatusOK
	switch formID {
	case newAPIUserQuotaForm:
		mode, amount, parseErr := newAPIParseQuotaOperation(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		value, parseErr := newAPIUSDToQuota(amount, client.quotaPerUnit)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		var payload newAPIEnvelope[json.RawMessage]
		response, writeErr := client.client.jsonDecodedResponse(ctx, http.MethodPost, "/api/user/manage", client.headers, map[string]any{"id": id, "action": "add_quota", "mode": mode, "value": value}, &payload)
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		if !payload.Success {
			return ResourceMutationResponse{HTTPStatus: response.StatusCode}, errors.New("NewAPI user quota API reported failure")
		}
		status = response.StatusCode
		user, readErr := client.readUser(ctx, id)
		if readErr != nil {
			return ResourceMutationResponse{HTTPStatus: status}, readErr
		}
		expected, convertErr := newAPIUSDToQuota(preview.After["amountUsd"], client.quotaPerUnit)
		if convertErr != nil || user.Quota != expected {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("NewAPI user quota read-back did not match requested value")
		}
	case newAPITokenStatusForm:
		wanted, parseErr := newAPISingleStatus(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		response, writeErr := newAPIWriteEnvelope(ctx, client, http.MethodPut, "/api/token/?status_only=true", map[string]any{"id": id, "status": wanted})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := client.readToken(ctx, id)
		if readErr != nil || updated.Status != wanted {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("NewAPI token status read-back did not match requested value")
		}
	case newAPITokenLimitsForm:
		current, readErr := client.readToken(ctx, id)
		if readErr != nil {
			return ResourceMutationResponse{}, readErr
		}
		quota, unlimited, expiresAt, parseErr := newAPIParseValueMutation(request.Values, true, client.quotaPerUnit)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		body := map[string]any{
			"id": current.ID, "name": current.Name, "expired_time": expiresAt, "remain_quota": quota, "unlimited_quota": unlimited,
			"model_limits_enabled": current.ModelLimitsEnabled, "model_limits": current.ModelLimits, "allow_ips": current.AllowIPs,
			"group": current.Group, "cross_group_retry": current.CrossGroupRetry,
		}
		response, writeErr := newAPIWriteEnvelope(ctx, client, http.MethodPut, "/api/token/", body)
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := client.readToken(ctx, id)
		if readErr != nil || updated.RemainQuota != quota || updated.UnlimitedQuota != unlimited || updated.ExpiredTime != expiresAt {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("NewAPI token limits read-back did not match requested values")
		}
	case newAPIRedemptionStatusForm:
		wanted, parseErr := newAPISingleStatus(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		response, writeErr := newAPIWriteEnvelope(ctx, client, http.MethodPut, "/api/redemption/?status_only=true", map[string]any{"id": id, "status": wanted})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := client.readRedemption(ctx, id)
		if readErr != nil || updated.Status != wanted {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("NewAPI redemption status read-back did not match requested value")
		}
	case newAPIRedemptionValueForm:
		current, readErr := client.readRedemption(ctx, id)
		if readErr != nil {
			return ResourceMutationResponse{}, readErr
		}
		quota, _, expiresAt, parseErr := newAPIParseValueMutation(request.Values, false, client.quotaPerUnit)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		response, writeErr := newAPIWriteEnvelope(ctx, client, http.MethodPut, "/api/redemption/", map[string]any{"id": id, "name": current.Name, "quota": quota, "expired_time": expiresAt})
		if writeErr != nil {
			return ResourceMutationResponse{}, writeErr
		}
		status = response
		updated, readErr := client.readRedemption(ctx, id)
		if readErr != nil || updated.Quota != quota || updated.ExpiredTime != expiresAt {
			return ResourceMutationResponse{HTTPStatus: status}, errors.New("NewAPI redemption value read-back did not match requested values")
		}
	default:
		return ResourceMutationResponse{}, errors.New("NewAPI tenant form is not supported")
	}
	return ResourceMutationResponse{HTTPStatus: status, Changed: true}, nil
}

func newAPINewTenantClient(ctx context.Context, target Target, credential Credential) (newAPITenantClient, error) {
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return newAPITenantClient{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return newAPITenantClient{}, err
	}
	status, available, err := getNewAPIQuotaStatus(ctx, client)
	if err != nil {
		return newAPITenantClient{}, err
	}
	if !available || status.QuotaPerUnit <= 0 || math.IsNaN(status.QuotaPerUnit) || math.IsInf(status.QuotaPerUnit, 0) {
		return newAPITenantClient{}, errors.New("NewAPI quota conversion is unavailable")
	}
	return newAPITenantClient{client: client, headers: headers, quotaPerUnit: status.QuotaPerUnit}, nil
}

func (c newAPITenantClient) readUser(ctx context.Context, id int) (newAPIUser, error) {
	var payload newAPIEnvelope[*newAPIUser]
	_, err := c.client.jsonDecodedResponse(ctx, http.MethodGet, "/api/user/"+strconv.Itoa(id), c.headers, nil, &payload)
	if err != nil {
		return newAPIUser{}, err
	}
	if !payload.Success || payload.Data == nil || payload.Data.ID != id {
		return newAPIUser{}, ErrResourceMissing
	}
	return *payload.Data, nil
}

func (c newAPITenantClient) readToken(ctx context.Context, id int) (newAPITokenWritableState, error) {
	var payload newAPIEnvelope[*newAPIToken]
	_, err := c.client.jsonDecodedResponse(ctx, http.MethodGet, "/api/token/"+strconv.Itoa(id), c.headers, nil, &payload)
	if err != nil {
		return newAPITokenWritableState{}, err
	}
	if !payload.Success || payload.Data == nil || payload.Data.ID != id {
		return newAPITokenWritableState{}, ErrResourceMissing
	}
	value := payload.Data
	value.Key = ""
	return newAPITokenWritableState{
		ID: value.ID, UserID: value.UserID, Status: value.Status, Name: value.Name,
		ExpiredTime: value.ExpiredTime, RemainQuota: value.RemainQuota, UnlimitedQuota: value.UnlimitedQuota,
		ModelLimitsEnabled: value.ModelLimitsEnabled, ModelLimits: value.ModelLimits, AllowIPs: value.AllowIPs,
		Group: value.Group, CrossGroupRetry: value.CrossGroupRetry,
	}, nil
}

func (c newAPITenantClient) readRedemption(ctx context.Context, id int) (newAPIRedemptionWritableState, error) {
	var payload newAPIEnvelope[*newAPIRedemption]
	_, err := c.client.jsonDecodedResponse(ctx, http.MethodGet, "/api/redemption/"+strconv.Itoa(id), c.headers, nil, &payload)
	if err != nil {
		return newAPIRedemptionWritableState{}, err
	}
	if !payload.Success || payload.Data == nil || payload.Data.ID != id {
		return newAPIRedemptionWritableState{}, ErrResourceMissing
	}
	value := payload.Data
	value.Key = ""
	return newAPIRedemptionWritableState{ID: value.ID, Status: value.Status, Name: value.Name, Quota: value.Quota, ExpiredTime: value.ExpiredTime}, nil
}

func newAPIWriteEnvelope(ctx context.Context, client newAPITenantClient, method, path string, body any) (int, error) {
	var payload newAPIEnvelope[json.RawMessage]
	response, err := client.client.jsonDecodedResponse(ctx, method, path, client.headers, body, &payload)
	if err != nil {
		return 0, err
	}
	if !payload.Success {
		return response.StatusCode, errors.New("NewAPI management API reported failure")
	}
	return response.StatusCode, nil
}

func newAPIParseQuotaOperation(values map[string]any) (string, any, error) {
	if len(values) != 2 {
		return "", nil, errors.New("NewAPI user quota form accepts only mode and amountUsd")
	}
	mode, ok := values["mode"].(string)
	mode = strings.TrimSpace(mode)
	if !ok || (mode != "override" && mode != "add" && mode != "subtract") {
		return "", nil, errors.New("NewAPI user quota mode is invalid")
	}
	amount, exists := values["amountUsd"]
	if !exists {
		return "", nil, errors.New("NewAPI user quota amountUsd is required")
	}
	numeric, err := finiteNumber(amount)
	if err != nil || numeric < 0 || numeric > newAPIMaxTenantAmountUSD || (mode != "override" && numeric <= 0) {
		return "", nil, errors.New("NewAPI user quota amountUsd is out of range")
	}
	return mode, numeric, nil
}

func newAPIApplyQuotaOperation(before, amount int64, mode string) (int64, error) {
	switch mode {
	case "override":
		return amount, nil
	case "add":
		if amount > math.MaxInt64-before {
			return 0, errors.New("NewAPI user quota addition overflowed")
		}
		return before + amount, nil
	case "subtract":
		if amount > before {
			return 0, errors.New("NewAPI user quota subtraction exceeds current quota")
		}
		return before - amount, nil
	default:
		return 0, errors.New("NewAPI user quota mode is invalid")
	}
}

func newAPIParseValueMutation(values map[string]any, token bool, quotaPerUnit float64) (int64, bool, int64, error) {
	wanted := 2
	if token {
		wanted = 3
	}
	if len(values) != wanted {
		return 0, false, 0, errors.New("NewAPI value form contains unsupported fields")
	}
	quota, err := newAPIUSDToQuota(values["quotaUsd"], quotaPerUnit)
	if err != nil {
		return 0, false, 0, err
	}
	unlimited := false
	if token {
		var ok bool
		unlimited, ok = values["unlimitedQuota"].(bool)
		if !ok {
			return 0, false, 0, errors.New("NewAPI token unlimitedQuota must be boolean")
		}
	}
	never := int64(0)
	if token {
		never = -1
	}
	expiresAt, err := newAPIParseExpiration(values["expiresAt"], never)
	if err != nil {
		return 0, false, 0, err
	}
	return quota, unlimited, expiresAt, nil
}

func newAPISingleStatus(values map[string]any) (int, error) {
	if len(values) != 1 {
		return 0, errors.New("NewAPI status form accepts only status")
	}
	statusText, ok := values["status"].(string)
	status, err := strconv.Atoi(strings.TrimSpace(statusText))
	if !ok || err != nil || status < 1 || status > 4 {
		return 0, errors.New("NewAPI status is invalid")
	}
	return status, nil
}

func newAPIUSDToQuota(value any, quotaPerUnit float64) (int64, error) {
	amount, err := finiteNumber(value)
	if err != nil || amount < 0 || amount > newAPIMaxTenantAmountUSD {
		return 0, errors.New("NewAPI USD amount is out of range")
	}
	converted := amount * quotaPerUnit
	if converted > math.MaxInt64 || math.Abs(converted-math.Round(converted)) > 0.000001 {
		return 0, errors.New("NewAPI USD amount cannot be represented exactly by quota units")
	}
	return int64(math.Round(converted)), nil
}

func newAPIQuotaUSD(quota int64, quotaPerUnit float64) float64 {
	return math.Round((float64(quota)/quotaPerUnit)*1_000_000) / 1_000_000
}

func newAPIParseExpiration(value any, never int64) (int64, error) {
	text, ok := value.(string)
	if !ok {
		return 0, errors.New("NewAPI expiration must be a UTC date-time string")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return never, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", time.RFC3339} {
		parsed, err := time.Parse(layout, text)
		if err == nil {
			if !parsed.After(time.Now().UTC()) {
				return 0, errors.New("NewAPI expiration must be in the future")
			}
			return parsed.UTC().Unix(), nil
		}
	}
	return 0, errors.New("NewAPI expiration must use a valid UTC date and time")
}

func newAPIExpirationFormValue(value, never int64) string {
	if value <= 0 || value == never {
		return ""
	}
	return time.Unix(value, 0).UTC().Format("2006-01-02T15:04:05")
}

func newAPITenantRevision(value any) string {
	encoded, _ := json.Marshal(value)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func newAPIAmountField(id, label string, minimum float64) domain.ManagementFormField {
	maximum := newAPIMaxTenantAmountUSD
	return domain.ManagementFormField{ID: id, Label: label, Type: "number", Required: true, Min: &minimum, Max: &maximum}
}

func newAPITokenStatusOptions(current int) []domain.ManagementFormOption {
	options := []domain.ManagementFormOption{{Value: "1", Label: "启用"}, {Value: "2", Label: "停用"}}
	if current == 3 {
		options = append(options, domain.ManagementFormOption{Value: "3", Label: "已过期 (只读状态)"})
	}
	if current == 4 {
		options = append(options, domain.ManagementFormOption{Value: "4", Label: "额度耗尽 (只读状态)"})
	}
	return options
}

func newAPIRedemptionStatusOptions(current int) []domain.ManagementFormOption {
	options := []domain.ManagementFormOption{{Value: "1", Label: "启用"}, {Value: "2", Label: "停用"}}
	if current == 3 {
		options = append(options, domain.ManagementFormOption{Value: "3", Label: "已使用 (只读状态)"})
	}
	return options
}

func positiveTenantResourceID(value string) bool {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	return err == nil && parsed > 0
}

func positiveTenantResourceIDValue(resource domain.ExternalResource) (int, error) {
	value, err := strconv.Atoi(strings.TrimSpace(resource.ExternalID))
	if err != nil || value <= 0 {
		return 0, ErrResourceMissing
	}
	return value, nil
}

func finiteNumber(value any) (float64, error) {
	var result float64
	switch typed := value.(type) {
	case float64:
		result = typed
	case float32:
		result = float64(typed)
	case int:
		result = float64(typed)
	case int64:
		result = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, err
		}
		result = parsed
	default:
		return 0, errors.New("value must be numeric")
	}
	if math.IsNaN(result) || math.IsInf(result, 0) {
		return 0, errors.New("value must be finite")
	}
	return result, nil
}
