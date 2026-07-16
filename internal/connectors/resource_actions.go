package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	actionEnable            = "enable"
	actionDisable           = "disable"
	actionTestConnection    = "test_connection"
	actionRefreshBalance    = "refresh_balance"
	actionPauseScheduling   = "pause_scheduling"
	actionResumeScheduling  = "resume_scheduling"
	actionRecoverState      = "recover_state"
	actionRefreshCredential = "refresh_credential"
	actionResetQuota        = "reset_quota"
)

func (NewAPI) ResourceActions(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceAction {
	if resource.Kind != "channel" || resource.DeletedAt != nil {
		return []domain.ResourceAction{}
	}
	actions := make([]domain.ResourceAction, 0, 4)
	if supportsCapability(actionContext, CapabilityNewAPIChannelStatus) {
		if resourceBool(resource, "enabled") {
			actions = append(actions, resourceAction(actionDisable, "停用渠道", "停用后 NewAPI 将不再把请求路由到这个渠道。", "warning"))
		} else {
			actions = append(actions, resourceAction(actionEnable, "启用渠道", "启用后 NewAPI 可以立即把请求路由到这个渠道。", "default"))
		}
	}
	if supportsCapability(actionContext, CapabilityNewAPIChannelTest) {
		actions = append(actions, resourceAction(
			actionTestConnection,
			"测试连通性",
			"这会通过 NewAPI 向真实上游发送一次测试请求，可能产生少量费用，并更新渠道响应时间。",
			"warning",
		))
	}
	if supportsCapability(actionContext, CapabilityNewAPIChannelBalance) && newAPIBalanceSupported(resource) {
		actions = append(actions, resourceAction(
			actionRefreshBalance,
			"刷新余额",
			"这会访问渠道上游的计费接口，并把最新余额写回 NewAPI。",
			"default",
		))
	}
	return actions
}

func (NewAPI) ExecuteResourceAction(
	ctx context.Context,
	target Target,
	credential Credential,
	actionContext ResourceActionContext,
	resource domain.ExternalResource,
	action string,
) (ResourceActionResponse, error) {
	if !hasResourceAction((NewAPI{}).ResourceActions(actionContext, resource), action) {
		return ResourceActionResponse{}, errors.New("management action is not available for this resource")
	}
	channelID, err := positiveExternalID(resource, "NewAPI channel")
	if err != nil {
		return ResourceActionResponse{}, err
	}
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	basePath := "/api/channel/" + strconv.FormatInt(channelID, 10)
	switch action {
	case actionEnable, actionDisable:
		status := 1
		if action == actionDisable {
			status = 2
		}
		response, err := client.jsonResponse(ctx, http.MethodPost, basePath+"/status", headers, map[string]int{"status": status})
		if err != nil {
			return ResourceActionResponse{}, err
		}
		var payload struct {
			Success bool `json:"success"`
			Data    bool `json:"data"`
		}
		if err := json.Unmarshal(response.Body, &payload); err != nil || !payload.Success {
			return ResourceActionResponse{}, errors.New("decode NewAPI channel status response")
		}
		return actionResponse(response.StatusCode, domain.ManagementActionResult{Changed: boolPointer(payload.Data)}), nil
	case actionTestConnection:
		response, err := client.getResponse(ctx, "/api/channel/test/"+strconv.FormatInt(channelID, 10), headers)
		if err != nil {
			return ResourceActionResponse{}, err
		}
		var payload struct {
			Success bool    `json:"success"`
			Time    float64 `json:"time"`
		}
		if err := json.Unmarshal(response.Body, &payload); err != nil || !payload.Success || math.IsNaN(payload.Time) || math.IsInf(payload.Time, 0) || payload.Time < 0 {
			return ResourceActionResponse{}, errors.New("decode NewAPI channel test response")
		}
		latencyMS := int64(math.Round(payload.Time * 1000))
		return actionResponse(response.StatusCode, domain.ManagementActionResult{LatencyMS: &latencyMS}), nil
	case actionRefreshBalance:
		response, err := client.getResponse(ctx, "/api/channel/update_balance/"+strconv.FormatInt(channelID, 10), headers)
		if err != nil {
			return ResourceActionResponse{}, err
		}
		var payload struct {
			Success bool    `json:"success"`
			Balance float64 `json:"balance"`
		}
		if err := json.Unmarshal(response.Body, &payload); err != nil || !payload.Success || math.IsNaN(payload.Balance) || math.IsInf(payload.Balance, 0) {
			return ResourceActionResponse{}, errors.New("decode NewAPI channel balance response")
		}
		return actionResponse(response.StatusCode, newAPIBalanceResult(resource, payload.Balance)), nil
	default:
		return ResourceActionResponse{}, errors.New("unsupported NewAPI management action")
	}
}

func (Sub2API) ResourceActions(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceAction {
	if resource.Kind != "account" || resource.DeletedAt != nil {
		return []domain.ResourceAction{}
	}
	actions := make([]domain.ResourceAction, 0, 5)
	if supportsCapability(actionContext, CapabilitySub2APIAccountStatus) {
		if strings.EqualFold(strings.TrimSpace(resource.Status), "active") {
			actions = append(actions, resourceAction(actionDisable, "停用账号", "停用后 Sub2API 将停止使用这个账号。", "warning"))
		} else {
			actions = append(actions, resourceAction(actionEnable, "启用账号", "这会把 Sub2API 账号状态恢复为 active。", "default"))
		}
	}
	if supportsCapability(actionContext, CapabilitySub2APIScheduling) {
		if resourceBool(resource, "schedulable") {
			actions = append(actions, resourceAction(actionPauseScheduling, "暂停调度", "账号保持启用，但不会再参与 Sub2API 的请求调度。", "warning"))
		} else {
			actions = append(actions, resourceAction(actionResumeScheduling, "恢复调度", "账号将重新参与 Sub2API 的请求调度。", "default"))
		}
	}
	if supportsCapability(actionContext, CapabilitySub2APIRecover) {
		actions = append(actions, resourceAction(
			actionRecoverState,
			"恢复运行态",
			"这会清除账号的错误、限流、过载和临时不可调度状态，并使 OAuth token 缓存失效。",
			"warning",
		))
	}
	accountType := resourceString(resource, "accountType")
	if supportsCapability(actionContext, CapabilitySub2APICredential) && (strings.EqualFold(accountType, "oauth") || strings.EqualFold(accountType, "setup-token")) {
		actions = append(actions, resourceAction(
			actionRefreshCredential,
			"刷新 OAuth 凭据",
			"这会立即向上游刷新 OAuth 凭据，并更新 Sub2API 中保存的账号状态。",
			"warning",
		))
	}
	return actions
}

func (Sub2API) ExecuteResourceAction(
	ctx context.Context,
	target Target,
	credential Credential,
	actionContext ResourceActionContext,
	resource domain.ExternalResource,
	action string,
) (ResourceActionResponse, error) {
	if !hasResourceAction((Sub2API{}).ResourceActions(actionContext, resource), action) {
		return ResourceActionResponse{}, errors.New("management action is not available for this resource")
	}
	accountID, err := positiveExternalID(resource, "Sub2API account")
	if err != nil {
		return ResourceActionResponse{}, err
	}
	key, err := requiredCredential(credential, "api_key", "admin API key")
	if err != nil {
		return ResourceActionResponse{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	headers := map[string]string{"x-api-key": key}
	path := "/api/v1/admin/accounts/" + strconv.FormatInt(accountID, 10)
	var method string
	var payload any
	switch action {
	case actionEnable:
		method, payload = http.MethodPut, map[string]string{"status": "active"}
	case actionDisable:
		method, payload = http.MethodPut, map[string]string{"status": "inactive"}
	case actionPauseScheduling:
		method, path, payload = http.MethodPost, path+"/schedulable", map[string]bool{"schedulable": false}
	case actionResumeScheduling:
		method, path, payload = http.MethodPost, path+"/schedulable", map[string]bool{"schedulable": true}
	case actionRecoverState:
		method, path = http.MethodPost, path+"/recover-state"
	case actionRefreshCredential:
		method, path = http.MethodPost, path+"/refresh"
	default:
		return ResourceActionResponse{}, errors.New("unsupported Sub2API management action")
	}
	var envelope struct {
		Code *int `json:"code"`
	}
	response, err := client.jsonDecodedResponse(ctx, method, path, headers, payload, &envelope)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	if envelope.Code == nil || *envelope.Code != 0 {
		return ResourceActionResponse{}, errors.New("Sub2API management API reported failure")
	}
	return actionResponse(response.StatusCode, domain.ManagementActionResult{Changed: boolPointer(true)}), nil
}

func (CLIProxyAPI) ResourceActions(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceAction {
	if resource.Kind != "auth_file" || resource.DeletedAt != nil {
		return []domain.ResourceAction{}
	}
	actions := make([]domain.ResourceAction, 0, 2)
	mutableStatus := !resourceBool(resource, "runtimeOnly") && !resourceBool(resource, "pluginVirtual")
	if mutableStatus && cpaVersionAtLeast(actionContext.InstanceVersion, 6, 7, 18) && supportsCapability(actionContext, CapabilityCPAAuthFileStatus) {
		if resourceBool(resource, "disabled") {
			actions = append(actions, resourceAction(actionEnable, "启用凭证", "CLIProxyAPI 将重新允许这个凭证参与上游请求。", "default"))
		} else {
			actions = append(actions, resourceAction(actionDisable, "停用凭证", "CLIProxyAPI 将立即停止使用这个凭证。", "warning"))
		}
	}
	if cpaVersionAtLeast(actionContext.InstanceVersion, 7, 2, 22) && supportsCapability(actionContext, CapabilityCPAAuthFileQuotaReset) {
		actions = append(actions, resourceAction(
			actionResetQuota,
			"清除配额冷却",
			"这会清除该凭证及其模型的配额与冷却状态，后续请求可能立即重新触发上游限制。",
			"warning",
		))
	}
	return actions
}

func supportsCapability(actionContext ResourceActionContext, wanted string) bool {
	if len(actionContext.Capabilities) == 0 {
		return true
	}
	hasDetailed := false
	for _, capability := range actionContext.Capabilities {
		capability = strings.TrimSpace(capability)
		if capability == wanted {
			return true
		}
		if strings.Contains(capability, ".") {
			hasDetailed = true
		}
	}
	return !hasDetailed
}

func (CLIProxyAPI) ExecuteResourceAction(
	ctx context.Context,
	target Target,
	credential Credential,
	actionContext ResourceActionContext,
	resource domain.ExternalResource,
	action string,
) (ResourceActionResponse, error) {
	if !hasResourceAction((CLIProxyAPI{}).ResourceActions(actionContext, resource), action) {
		return ResourceActionResponse{}, errors.New("management action is not available for this resource")
	}
	key, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return ResourceActionResponse{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	headers := managementHeaders(key)
	identity, authIndex, err := cpaResolveManagementIdentity(ctx, client, headers, key, resource.ExternalID)
	if err != nil {
		return ResourceActionResponse{}, err
	}
	defer func() {
		identity = ""
		authIndex = ""
	}()
	var response remoteResponse
	switch action {
	case actionEnable, actionDisable:
		response, err = client.jsonResponse(ctx, http.MethodPatch, "/v0/management/auth-files/status", headers, map[string]any{
			"name":     identity,
			"disabled": action == actionDisable,
		})
	case actionResetQuota:
		if strings.TrimSpace(authIndex) == "" {
			return ResourceActionResponse{}, errors.New("CLIProxyAPI auth file does not expose an auth index")
		}
		response, err = client.jsonResponse(ctx, http.MethodPost, "/v0/management/reset-quota", headers, map[string]string{
			"auth_index": authIndex,
		})
	default:
		return ResourceActionResponse{}, errors.New("unsupported CLIProxyAPI management action")
	}
	if err != nil {
		return ResourceActionResponse{}, err
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return ResourceActionResponse{}, errors.New("CLIProxyAPI management API reported failure")
	}
	if payload.Status != "ok" {
		return ResourceActionResponse{}, &RemoteError{StatusCode: response.StatusCode, Message: "CLIProxyAPI management API reported failure"}
	}
	return actionResponse(response.StatusCode, domain.ManagementActionResult{Changed: boolPointer(true)}), nil
}

func cpaResolveManagementIdentity(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	secret string,
	fingerprint string,
) (string, string, error) {
	response, err := client.getSensitiveResponse(ctx, "/v0/management/auth-files", headers)
	if err != nil {
		return "", "", err
	}
	defer clear(response.Body)
	var payload cpaAuthFilesPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return "", "", errors.New("decode CLIProxyAPI auth-files response")
	}
	for _, authFile := range payload.Files {
		identity := firstNonEmpty(authFile.ID, authFile.AuthIndex, authFile.Name)
		provider := firstNonEmpty(authFile.Provider, authFile.Type)
		if identity != "" && cpaFingerprintParts(secret, "auth-file", provider, identity) == fingerprint {
			return identity, strings.TrimSpace(authFile.AuthIndex), nil
		}
	}
	return "", "", ErrResourceMissing
}

func newAPIBalanceSupported(resource domain.ExternalResource) bool {
	if resourceBool(resource, "multiKey") {
		return false
	}
	switch resourceInt(resource, "channelType") {
	case 1, 8, 10, 12, 13, 20, 25, 40, 43:
		return true
	default:
		return false
	}
}

func newAPIBalanceResult(resource domain.ExternalResource, balance float64) domain.ManagementActionResult {
	unit := newAPIBalanceUnit(resource)
	result := domain.ManagementActionResult{Balance: &balance, BalanceUnit: unit}
	if unit == "USD" {
		result.BalanceUSD = &balance
	}
	return result
}

func newAPIBalanceUnit(resource domain.ExternalResource) string {
	return newAPIBalanceUnitForChannelType(resourceInt(resource, "channelType"))
}

func newAPIBalanceUnitForChannelType(channelType int64) string {
	switch channelType {
	case 10:
		return "points"
	case 40, 43:
		return "CNY"
	case 1, 8, 12, 13, 20, 25:
		return "USD"
	default:
		return "native"
	}
}

func cpaVersionAtLeast(raw string, wantedMajor, wantedMinor, wantedPatch int) bool {
	version, ok := parseCPAVersion(raw)
	if !ok {
		return false
	}
	wanted := [3]int{wantedMajor, wantedMinor, wantedPatch}
	for index := range version {
		if version[index] != wanted[index] {
			return version[index] > wanted[index]
		}
	}
	return true
}

func parseCPAVersion(raw string) ([3]int, bool) {
	var version [3]int
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "v"), "V")
	if boundary := strings.IndexAny(raw, "+- "); boundary >= 0 {
		raw = raw[:boundary]
	}
	parts := strings.Split(raw, ".")
	if len(parts) != len(version) {
		return version, false
	}
	for index, part := range parts {
		if part == "" {
			return version, false
		}
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return version, false
		}
		version[index] = value
	}
	return version, true
}

func positiveExternalID(resource domain.ExternalResource, label string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(resource.ExternalID), 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s identifier is invalid", label)
	}
	return value, nil
}

func resourceAction(id, label, confirmation, tone string) domain.ResourceAction {
	return domain.ResourceAction{ID: id, Label: label, Confirmation: confirmation, Tone: tone}
}

func hasResourceAction(actions []domain.ResourceAction, wanted string) bool {
	for _, action := range actions {
		if action.ID == wanted {
			return true
		}
	}
	return false
}

func resourceBool(resource domain.ExternalResource, key string) bool {
	value, _ := resource.Attributes[key].(bool)
	return value
}

func resourceString(resource domain.ExternalResource, key string) string {
	value, _ := resource.Attributes[key].(string)
	return strings.TrimSpace(value)
}

func resourceInt(resource domain.ExternalResource, key string) int64 {
	switch value := resource.Attributes[key].(type) {
	case int:
		return int64(value)
	case int64:
		return value
	case float64:
		if value >= math.MinInt64 && value <= math.MaxInt64 && math.Trunc(value) == value {
			return int64(value)
		}
	}
	return 0
}

func actionResponse(status int, result domain.ManagementActionResult) ResourceActionResponse {
	return ResourceActionResponse{HTTPStatus: status, Result: result}
}

func boolPointer(value bool) *bool { return &value }
