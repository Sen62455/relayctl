package connectors

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	cpaConfigurationForm      = "configuration"
	cpaClientKeyCreateForm    = "client-key-create"
	cpaClientKeyLifecycleForm = "client-key-lifecycle"

	cpaRequestRetryMin     = int64(0)
	cpaRequestRetryMax     = int64(10)
	cpaRetryIntervalMin    = int64(0)
	cpaRetryIntervalMax    = int64(3600)
	cpaGeneratedKeyBytes   = 32
	cpaKeyGenerationTrials = 4
)

type cpaConfigSnapshot struct {
	Values   map[string]any
	Revision string
}

type cpaClientKeySnapshot struct {
	Keys     []string
	Revision string
}

type cpaMutationState struct {
	client   *remoteClient
	headers  map[string]string
	secret   string
	config   *cpaConfigSnapshot
	keys     *cpaClientKeySnapshot
	keyIndex int
	form     domain.ManagementForm
}

type cpaMutationStatus struct {
	Status string `json:"status"`
}

var _ ResourceMutationManager = CLIProxyAPI{}

func (CLIProxyAPI) ResourceForms(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if resource.DeletedAt != nil {
		return []domain.ResourceFormDefinition{}
	}
	switch {
	case resource.Kind == "cli_config" && strings.TrimSpace(resource.ExternalID) == "configuration":
		forms := make([]domain.ResourceFormDefinition, 0, 2)
		if cpaFullConfigurationAvailable(resource.Attributes) && supportsCapability(actionContext, CapabilityCPAConfigWrite) {
			forms = append(forms, domain.ResourceFormDefinition{
				ID: cpaConfigurationForm, Label: "固定配置", Description: "修改 CLIProxyAPI 的安全运行参数", Tone: "warning",
			})
		}
		if available, _ := resource.Attributes["clientKeyManagementAvailable"].(bool); available && supportsCapability(actionContext, CapabilityCPAClientKeysWrite) {
			forms = append(forms, domain.ResourceFormDefinition{
				ID: cpaClientKeyCreateForm, Label: "创建客户端 API Key", Description: "生成并添加一个新的客户端访问密钥", Tone: "warning",
			})
		}
		return forms
	case resource.Kind == "client_key" && strings.TrimSpace(resource.ExternalID) != "":
		if !supportsCapability(actionContext, CapabilityCPAClientKeysWrite) {
			return []domain.ResourceFormDefinition{}
		}
		return []domain.ResourceFormDefinition{{
			ID: cpaClientKeyLifecycleForm, Label: "API Key 生命周期", Description: "轮换或删除这个客户端访问密钥", Tone: "warning",
		}}
	default:
		return []domain.ResourceFormDefinition{}
	}
}

func cpaFullConfigurationAvailable(attributes map[string]any) bool {
	raw, exists := attributes["availableFields"]
	if !exists {
		return false
	}
	available := make(map[string]struct{}, len(cpaSafeConfigFields))
	switch values := raw.(type) {
	case []string:
		for _, value := range values {
			available[strings.TrimSpace(value)] = struct{}{}
		}
	case []any:
		for _, rawValue := range values {
			value, ok := rawValue.(string)
			if !ok {
				return false
			}
			available[strings.TrimSpace(value)] = struct{}{}
		}
	default:
		return false
	}
	for _, field := range cpaSafeConfigFields {
		if _, exists := available[field.Attribute]; !exists {
			return false
		}
	}
	return true
}

func (CLIProxyAPI) GetResourceForm(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
) (domain.ManagementForm, error) {
	state, err := cpaLoadMutationState(ctx, target, credential, resource, formID)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	defer state.clear()
	return state.form, nil
}

func (CLIProxyAPI) PreviewResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	state, err := cpaLoadMutationState(ctx, target, credential, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	defer state.clear()
	return cpaMutationPreview(state, resource, formID, request)
}

func (CLIProxyAPI) ExecuteResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (ResourceMutationResponse, error) {
	state, err := cpaLoadMutationState(ctx, target, credential, resource, formID)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	defer state.clear()
	preview, err := cpaMutationPreview(state, resource, formID, request)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if !preview.Changed {
		return ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: false}, nil
	}

	switch formID {
	case cpaConfigurationForm:
		return cpaExecuteConfigurationMutation(ctx, state, preview)
	case cpaClientKeyCreateForm:
		return cpaExecuteClientKeyCreate(ctx, state)
	case cpaClientKeyLifecycleForm:
		operation, err := cpaClientKeyLifecycleValues(request.Values)
		if err != nil {
			return ResourceMutationResponse{}, err
		}
		return cpaExecuteClientKeyLifecycle(ctx, state, operation)
	default:
		return ResourceMutationResponse{}, errors.New("CLIProxyAPI resource form is not supported")
	}
}

func cpaLoadMutationState(
	ctx context.Context,
	target Target,
	credential Credential,
	resource domain.ExternalResource,
	formID string,
) (*cpaMutationState, error) {
	if resource.DeletedAt != nil {
		return nil, errors.New("CLIProxyAPI resource form is unavailable for a retired resource")
	}
	if !cpaFormMatchesResource(resource, formID) {
		return nil, errors.New("CLIProxyAPI resource form is unavailable for this resource")
	}
	secret, err := requiredCredential(credential, "management_key", "management key")
	if err != nil {
		return nil, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return nil, err
	}
	state := &cpaMutationState{
		client:   client,
		headers:  managementHeaders(secret),
		secret:   secret,
		keyIndex: -1,
	}
	switch formID {
	case cpaConfigurationForm:
		snapshot, err := cpaReadConfiguration(ctx, client, state.headers, secret)
		if err != nil {
			state.clear()
			return nil, err
		}
		state.config = &snapshot
		state.form = cpaConfigurationManagementForm(snapshot)
	case cpaClientKeyCreateForm:
		snapshot, err := cpaReadClientKeys(ctx, client, state.headers, secret)
		if err != nil {
			state.clear()
			return nil, err
		}
		state.keys = &snapshot
		state.form = cpaClientKeyCreateManagementForm(snapshot)
	case cpaClientKeyLifecycleForm:
		snapshot, err := cpaReadClientKeys(ctx, client, state.headers, secret)
		if err != nil {
			state.clear()
			return nil, err
		}
		state.keys = &snapshot
		index, err := cpaResolveClientKeyIndex(snapshot.Keys, secret, resource.ExternalID)
		if err != nil {
			state.clear()
			return nil, err
		}
		state.keyIndex = index
		state.form = cpaClientKeyLifecycleManagementForm(snapshot)
	default:
		state.clear()
		return nil, errors.New("CLIProxyAPI resource form is not supported")
	}
	return state, nil
}

func cpaMutationPreview(
	state *cpaMutationState,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	if err := cpaCheckExpectedRevision(request.ExpectedRevision, state.form.Revision); err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	preview := domain.ManagementMutationPreview{
		FormID:      formID,
		ActionLabel: state.form.Label,
		Revision:    state.form.Revision,
		Before:      map[string]any{},
		After:       map[string]any{},
		Impact:      map[string]any{},
		Warnings:    append([]string(nil), state.form.Warnings...),
	}
	switch formID {
	case cpaConfigurationForm:
		desired, err := cpaConfigurationMutationValues(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.Before = cpaCloneValues(state.config.Values)
		preview.After = cpaCloneValues(desired)
		for _, field := range cpaSafeConfigFields {
			if !cpaManagementValueEqual(state.config.Values[field.Attribute], desired[field.Attribute]) {
				preview.ChangedFields = append(preview.ChangedFields, field.Attribute)
			}
		}
		preview.Changed = len(preview.ChangedFields) > 0
		preview.Impact["changedFieldCount"] = len(preview.ChangedFields)
		preview.Impact["restartRequired"] = false
	case cpaClientKeyCreateForm:
		if err := cpaClientKeyCreateValues(request.Values); err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.Changed = true
		preview.ChangedFields = []string{"clientKeyCount"}
		preview.Before = map[string]any{"clientKeyCount": len(state.keys.Keys)}
		preview.After = map[string]any{"clientKeyCount": len(state.keys.Keys) + 1}
		preview.Impact["operation"] = "create"
		preview.Impact["oneTimeSecret"] = true
	case cpaClientKeyLifecycleForm:
		operation, err := cpaClientKeyLifecycleValues(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.Changed = true
		preview.ChangedFields = []string{"clientKey"}
		preview.Before = map[string]any{"status": "active", "clientKeyCount": len(state.keys.Keys)}
		afterCount := len(state.keys.Keys)
		afterStatus := "rotated"
		if operation == "delete" {
			afterCount--
			afterStatus = "deleted"
		}
		preview.After = map[string]any{"status": afterStatus, "clientKeyCount": afterCount}
		preview.Impact["operation"] = operation
		preview.Impact["resource"] = strings.TrimSpace(resource.DisplayName)
		preview.Impact["oneTimeSecret"] = operation == "rotate"
	default:
		return domain.ManagementMutationPreview{}, errors.New("CLIProxyAPI resource form is not supported")
	}
	return preview, nil
}

func cpaReadConfiguration(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	secret string,
) (cpaConfigSnapshot, error) {
	values := make(map[string]any, len(cpaSafeConfigFields))
	parts := make([]string, 0, len(cpaSafeConfigFields)*2)
	for _, field := range cpaSafeConfigFields {
		response, err := client.getSensitiveResponse(ctx, field.Path, headers)
		if err != nil {
			return cpaConfigSnapshot{}, err
		}
		value, decodeErr := cpaDecodeConfigField(response.Body, field)
		clear(response.Body)
		if decodeErr != nil {
			return cpaConfigSnapshot{}, decodeErr
		}
		values[field.Attribute] = value
		encoded, _ := json.Marshal(value)
		parts = append(parts, field.Attribute, string(encoded))
		clear(encoded)
	}
	return cpaConfigSnapshot{
		Values:   values,
		Revision: cpaSecureRevision(secret, "cli-config", parts),
	}, nil
}

func cpaReadClientKeys(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	secret string,
) (cpaClientKeySnapshot, error) {
	response, err := client.getSensitiveResponse(ctx, "/v0/management/api-keys", headers)
	if err != nil {
		return cpaClientKeySnapshot{}, err
	}
	defer clear(response.Body)
	var payload cpaAPIKeysPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil || payload.APIKeys == nil {
		cpaClearClientKeys(payload.APIKeys)
		return cpaClientKeySnapshot{}, errors.New("decode CLIProxyAPI api-keys response")
	}
	if len(payload.APIKeys) > cpaMaxClientKeys {
		cpaClearClientKeys(payload.APIKeys)
		return cpaClientKeySnapshot{}, errors.New("CLIProxyAPI api-keys response contained too many entries")
	}
	for _, key := range payload.APIKeys {
		if strings.TrimSpace(key) == "" || len(key) > cpaMaxClientKeyBytes {
			cpaClearClientKeys(payload.APIKeys)
			return cpaClientKeySnapshot{}, errors.New("CLIProxyAPI api-keys response contained an invalid key")
		}
	}
	return cpaClientKeySnapshot{
		Keys:     payload.APIKeys,
		Revision: cpaSecureRevision(secret, "client-keys", payload.APIKeys),
	}, nil
}

func cpaConfigurationManagementForm(snapshot cpaConfigSnapshot) domain.ManagementForm {
	requestRetryMin, requestRetryMax := float64(cpaRequestRetryMin), float64(cpaRequestRetryMax)
	retryIntervalMin, retryIntervalMax := float64(cpaRetryIntervalMin), float64(cpaRetryIntervalMax)
	return domain.ManagementForm{
		ID:          cpaConfigurationForm,
		Label:       "固定配置",
		Description: "修改经过白名单限制的 CLIProxyAPI 运行参数",
		Revision:    snapshot.Revision,
		Fields: []domain.ManagementFormField{
			{ID: "usageStatisticsEnabled", Label: "用量统计", Type: "boolean", Required: true},
			{ID: "requestRetry", Label: "请求重试次数", Type: "integer", Required: true, Min: &requestRetryMin, Max: &requestRetryMax},
			{ID: "maxRetryIntervalSeconds", Label: "最大重试间隔（秒）", Type: "integer", Required: true, Min: &retryIntervalMin, Max: &retryIntervalMax},
			{ID: "forceModelPrefix", Label: "强制模型前缀", Type: "boolean", Required: true},
			{ID: "websocketAuth", Label: "WebSocket 鉴权", Type: "boolean", Required: true},
			{
				ID: "routingStrategy", Label: "路由策略", Type: "select", Required: true,
				Options: []domain.ManagementFormOption{{Value: "round-robin", Label: "轮询"}, {Value: "fill-first", Label: "优先填满"}},
			},
			{ID: "quotaSwitchProject", Label: "配额耗尽时切换项目", Type: "boolean", Required: true},
			{ID: "quotaSwitchPreviewModel", Label: "配额耗尽时切换预览模型", Type: "boolean", Required: true},
		},
		Values:   cpaCloneValues(snapshot.Values),
		Warnings: []string{},
	}
}

func cpaClientKeyCreateManagementForm(snapshot cpaClientKeySnapshot) domain.ManagementForm {
	return domain.ManagementForm{
		ID:          cpaClientKeyCreateForm,
		Label:       "创建客户端 API Key",
		Description: "由 RelayCtl 生成高强度随机密钥并添加到 CLIProxyAPI",
		Revision:    snapshot.Revision,
		Fields: []domain.ManagementFormField{{
			ID: "operation", Label: "操作", Type: "command", Required: true,
			Options: []domain.ManagementFormOption{{Value: "create", Label: "生成并添加"}},
		}},
		Values:   map[string]any{"operation": "create"},
		Warnings: []string{"新密钥只会在执行成功后显示一次"},
	}
}

func cpaClientKeyLifecycleManagementForm(snapshot cpaClientKeySnapshot) domain.ManagementForm {
	return domain.ManagementForm{
		ID:          cpaClientKeyLifecycleForm,
		Label:       "API Key 生命周期",
		Description: "轮换或删除当前客户端访问密钥",
		Revision:    snapshot.Revision,
		Fields: []domain.ManagementFormField{{
			ID: "operation", Label: "操作", Type: "command", Required: true,
			Options: []domain.ManagementFormOption{{Value: "rotate", Label: "轮换"}, {Value: "delete", Label: "删除"}},
		}},
		Values:   map[string]any{"operation": "rotate"},
		Warnings: []string{"轮换后的新密钥只会显示一次；删除操作不可撤销"},
	}
}

func cpaExecuteConfigurationMutation(
	ctx context.Context,
	state *cpaMutationState,
	preview domain.ManagementMutationPreview,
) (ResourceMutationResponse, error) {
	lastStatus := http.StatusOK
	written := 0
	changed := make(map[string]struct{}, len(preview.ChangedFields))
	for _, attribute := range preview.ChangedFields {
		changed[attribute] = struct{}{}
	}
	for _, field := range cpaSafeConfigFields {
		if _, ok := changed[field.Attribute]; !ok {
			continue
		}
		value := preview.After[field.Attribute]
		var payload cpaMutationStatus
		response, err := state.client.jsonDecodedResponse(
			ctx, http.MethodPut, field.Path, state.headers, map[string]any{"value": value}, &payload,
		)
		if err != nil {
			return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: written > 0}, err
		}
		lastStatus = response.StatusCode
		if strings.TrimSpace(payload.Status) != "ok" {
			return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: written > 0}, errors.New("CLIProxyAPI configuration write was rejected")
		}
		written++
		verified, err := state.client.getSensitiveResponse(ctx, field.Path, state.headers)
		if err != nil {
			return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: true}, err
		}
		actual, decodeErr := cpaDecodeConfigField(verified.Body, field)
		clear(verified.Body)
		if decodeErr != nil {
			return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: true}, decodeErr
		}
		if !cpaManagementValueEqual(actual, value) {
			return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: true}, errors.New("CLIProxyAPI configuration write verification failed")
		}
	}
	return ResourceMutationResponse{HTTPStatus: lastStatus, Changed: written > 0}, nil
}

func cpaExecuteClientKeyCreate(ctx context.Context, state *cpaMutationState) (ResourceMutationResponse, error) {
	newKey, err := cpaGenerateClientKey(state.keys.Keys)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	empty := ""
	body := struct {
		Old *string `json:"old"`
		New string  `json:"new"`
	}{Old: &empty, New: newKey}
	status, err := cpaExecuteKeyMutation(ctx, state.client, state.headers, http.MethodPatch, "/v0/management/api-keys", body)
	if err != nil {
		newKey = ""
		return ResourceMutationResponse{}, err
	}
	expected := append([]string(nil), state.keys.Keys...)
	expected = append(expected, newKey)
	defer cpaClearClientKeys(expected)
	if err := cpaVerifyClientKeys(ctx, state, expected); err != nil {
		newKey = ""
		return ResourceMutationResponse{HTTPStatus: status, Changed: true}, err
	}
	return ResourceMutationResponse{HTTPStatus: status, Changed: true, OneTimeSecret: newKey}, nil
}

func cpaExecuteClientKeyLifecycle(
	ctx context.Context,
	state *cpaMutationState,
	operation string,
) (ResourceMutationResponse, error) {
	index := state.keyIndex
	switch operation {
	case "rotate":
		newKey, err := cpaGenerateClientKey(state.keys.Keys)
		if err != nil {
			return ResourceMutationResponse{}, err
		}
		empty := ""
		createBody := struct {
			Old *string `json:"old"`
			New string  `json:"new"`
		}{Old: &empty, New: newKey}
		createStatus, err := cpaExecuteKeyMutation(ctx, state.client, state.headers, http.MethodPatch, "/v0/management/api-keys", createBody)
		if err != nil {
			newKey = ""
			return ResourceMutationResponse{}, err
		}
		expectedWithNew := append([]string(nil), state.keys.Keys...)
		expectedWithNew = append(expectedWithNew, newKey)
		defer cpaClearClientKeys(expectedWithNew)
		if err := cpaVerifyClientKeys(ctx, state, expectedWithNew); err != nil {
			newKey = ""
			return ResourceMutationResponse{HTTPStatus: createStatus, Changed: true}, err
		}
		query := url.Values{}
		query.Set("index", strconv.Itoa(index))
		deleteStatus, err := cpaExecuteKeyMutation(
			ctx, state.client, state.headers, http.MethodDelete,
			"/v0/management/api-keys?"+query.Encode(), nil,
		)
		if err != nil {
			newKey = ""
			return ResourceMutationResponse{HTTPStatus: createStatus, Changed: true}, err
		}
		return ResourceMutationResponse{HTTPStatus: deleteStatus, Changed: true, OneTimeSecret: newKey}, nil
	case "delete":
		query := url.Values{}
		query.Set("index", strconv.Itoa(index))
		path := "/v0/management/api-keys?" + query.Encode()
		status, err := cpaExecuteKeyMutation(ctx, state.client, state.headers, http.MethodDelete, path, nil)
		if err != nil {
			return ResourceMutationResponse{}, err
		}
		expected := make([]string, 0, len(state.keys.Keys)-1)
		expected = append(expected, state.keys.Keys[:index]...)
		expected = append(expected, state.keys.Keys[index+1:]...)
		defer cpaClearClientKeys(expected)
		if err := cpaVerifyClientKeys(ctx, state, expected); err != nil {
			return ResourceMutationResponse{HTTPStatus: status, Changed: true}, err
		}
		return ResourceMutationResponse{HTTPStatus: status, Changed: true}, nil
	default:
		return ResourceMutationResponse{}, errors.New("CLIProxyAPI client key operation must be rotate or delete")
	}
}

func cpaExecuteKeyMutation(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	method string,
	path string,
	body any,
) (int, error) {
	var payload cpaMutationStatus
	response, err := client.jsonDecodedResponse(ctx, method, path, headers, body, &payload)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(payload.Status) != "ok" {
		return response.StatusCode, errors.New("CLIProxyAPI client key mutation was rejected")
	}
	return response.StatusCode, nil
}

func cpaVerifyClientKeys(ctx context.Context, state *cpaMutationState, expected []string) error {
	actual, err := cpaReadClientKeys(ctx, state.client, state.headers, state.secret)
	if err != nil {
		return err
	}
	defer actual.clear()
	if !cpaClientKeySlicesEqual(actual.Keys, expected) {
		return errors.New("CLIProxyAPI client key write verification failed")
	}
	return nil
}

func cpaConfigurationMutationValues(values map[string]any) (map[string]any, error) {
	if len(values) != len(cpaSafeConfigFields) {
		return nil, errors.New("CLIProxyAPI configuration form requires exactly the eight supported fields")
	}
	result := make(map[string]any, len(cpaSafeConfigFields))
	for _, field := range cpaSafeConfigFields {
		raw, exists := values[field.Attribute]
		if !exists {
			return nil, fmt.Errorf("CLIProxyAPI configuration field %s is required", field.Attribute)
		}
		switch field.ValueKind {
		case cpaConfigBool:
			value, ok := raw.(bool)
			if !ok {
				return nil, fmt.Errorf("CLIProxyAPI configuration field %s must be boolean", field.Attribute)
			}
			result[field.Attribute] = value
		case cpaConfigInteger:
			minimum, maximum := cpaRequestRetryMin, cpaRequestRetryMax
			if field.Attribute == "maxRetryIntervalSeconds" {
				minimum, maximum = cpaRetryIntervalMin, cpaRetryIntervalMax
			}
			value, err := cpaStrictInteger(raw, minimum, maximum)
			if err != nil {
				return nil, fmt.Errorf("CLIProxyAPI configuration field %s must be an integer from %d to %d", field.Attribute, minimum, maximum)
			}
			result[field.Attribute] = value
		case cpaConfigString:
			value, ok := raw.(string)
			value = strings.TrimSpace(value)
			if !ok || (value != "round-robin" && value != "fill-first") {
				return nil, errors.New("CLIProxyAPI routingStrategy must be round-robin or fill-first")
			}
			result[field.Attribute] = value
		default:
			return nil, errors.New("CLIProxyAPI configuration form contained an unsupported field")
		}
	}
	return result, nil
}

func cpaClientKeyCreateValues(values map[string]any) error {
	if len(values) != 1 {
		return errors.New("CLIProxyAPI client key create command accepts only operation")
	}
	operation, ok := values["operation"].(string)
	if !ok || strings.TrimSpace(operation) != "create" {
		return errors.New("CLIProxyAPI client key create operation must be create")
	}
	return nil
}

func cpaClientKeyLifecycleValues(values map[string]any) (string, error) {
	if len(values) != 1 {
		return "", errors.New("CLIProxyAPI client key lifecycle command accepts only operation")
	}
	operation, ok := values["operation"].(string)
	operation = strings.TrimSpace(operation)
	if !ok || (operation != "rotate" && operation != "delete") {
		return "", errors.New("CLIProxyAPI client key operation must be rotate or delete")
	}
	return operation, nil
}

func cpaStrictInteger(raw any, minimum, maximum int64) (int64, error) {
	var value int64
	switch typed := raw.(type) {
	case int:
		value = int64(typed)
	case int32:
		value = int64(typed)
	case int64:
		value = typed
	case uint:
		if uint64(typed) > math.MaxInt64 {
			return 0, errors.New("integer is too large")
		}
		value = int64(typed)
	case uint64:
		if typed > math.MaxInt64 {
			return 0, errors.New("integer is too large")
		}
		value = int64(typed)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < math.MinInt64 || typed > math.MaxInt64 {
			return 0, errors.New("value is not an integer")
		}
		value = int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, errors.New("value is not an integer")
		}
		value = parsed
	default:
		return 0, errors.New("value is not an integer")
	}
	if value < minimum || value > maximum {
		return 0, errors.New("integer is outside the supported range")
	}
	return value, nil
}

func cpaGenerateClientKey(existing []string) (string, error) {
	for attempt := 0; attempt < cpaKeyGenerationTrials; attempt++ {
		randomBytes := make([]byte, cpaGeneratedKeyBytes)
		if _, err := rand.Read(randomBytes); err != nil {
			clear(randomBytes)
			return "", errors.New("generate CLIProxyAPI client key")
		}
		candidate := base64.RawURLEncoding.EncodeToString(randomBytes)
		clear(randomBytes)
		if !cpaClientKeyContains(existing, candidate) {
			return candidate, nil
		}
		candidate = ""
	}
	return "", errors.New("generate a unique CLIProxyAPI client key")
}

func cpaResolveClientKeyIndex(keys []string, secret string, fingerprint string) (int, error) {
	fingerprint = strings.TrimSpace(fingerprint)
	matched := -1
	for index, key := range keys {
		candidate := cpaFingerprintParts(secret, "client-key", key)
		if hmac.Equal([]byte(candidate), []byte(fingerprint)) {
			if matched >= 0 {
				return -1, errors.New("CLIProxyAPI client key fingerprint is ambiguous")
			}
			matched = index
		}
	}
	if matched < 0 {
		return -1, ErrResourceMissing
	}
	return matched, nil
}

func cpaCheckExpectedRevision(expected string, actual string) error {
	expected = strings.TrimSpace(expected)
	if expected == "" {
		return errors.New("CLIProxyAPI expected revision is required")
	}
	if !hmac.Equal([]byte(expected), []byte(actual)) {
		return fmt.Errorf("%w: CLIProxyAPI resource", ErrRevisionConflict)
	}
	return nil
}

func cpaSecureRevision(secret string, namespace string, parts []string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	writeRevisionPart := func(value string) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = mac.Write(size[:])
		_, _ = mac.Write([]byte(value))
	}
	writeRevisionPart("relayctl:cliproxyapi:management:v1")
	writeRevisionPart(namespace)
	for _, part := range parts {
		writeRevisionPart(part)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func cpaFormMatchesResource(resource domain.ExternalResource, formID string) bool {
	switch formID {
	case cpaConfigurationForm, cpaClientKeyCreateForm:
		return resource.Kind == "cli_config" && strings.TrimSpace(resource.ExternalID) == "configuration"
	case cpaClientKeyLifecycleForm:
		return resource.Kind == "client_key" && strings.TrimSpace(resource.ExternalID) != ""
	default:
		return false
	}
}

func cpaCloneValues(values map[string]any) map[string]any {
	result := make(map[string]any, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func cpaManagementValueEqual(left any, right any) bool {
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	equal := hmac.Equal(leftJSON, rightJSON)
	clear(leftJSON)
	clear(rightJSON)
	return equal
}

func cpaClientKeyContains(values []string, wanted string) bool {
	for _, value := range values {
		if hmac.Equal([]byte(value), []byte(wanted)) {
			return true
		}
	}
	return false
}

func cpaClientKeySlicesEqual(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if !hmac.Equal([]byte(left[index]), []byte(right[index])) {
			return false
		}
	}
	return true
}

func cpaClearClientKeys(values []string) {
	for index := range values {
		values[index] = ""
	}
}

func (snapshot *cpaClientKeySnapshot) clear() {
	if snapshot == nil {
		return
	}
	cpaClearClientKeys(snapshot.Keys)
	snapshot.Keys = nil
	snapshot.Revision = ""
}

func (state *cpaMutationState) clear() {
	if state == nil {
		return
	}
	if state.keys != nil {
		state.keys.clear()
	}
	state.secret = ""
	for key := range state.headers {
		state.headers[key] = ""
	}
}
