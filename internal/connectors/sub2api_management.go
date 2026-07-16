package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	sub2APIGroupSettingsForm = "group-settings"
	sub2APIAccountGroupsForm = "account-groups"
)

func (Sub2API) ResourceForms(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if forms := sub2APITenantResourceForms(actionContext, resource); len(forms) > 0 {
		return forms
	}
	switch resource.Kind {
	case sub2APIGroupResourceKind:
		if !supportsCapability(actionContext, CapabilitySub2APIGroupSettings) {
			return []domain.ResourceFormDefinition{}
		}
		return []domain.ResourceFormDefinition{{
			ID: sub2APIGroupSettingsForm, Label: "分组状态", Description: "启用或停用这个调度分组", Tone: "warning",
		}}
	case sub2APIAccountResourceKind:
		if !supportsCapability(actionContext, CapabilitySub2APIAccountGroups) {
			return []domain.ResourceFormDefinition{}
		}
		return []domain.ResourceFormDefinition{{
			ID: sub2APIAccountGroupsForm, Label: "账号分组", Description: "替换账号所属的调度分组", Tone: "warning",
		}}
	default:
		return []domain.ResourceFormDefinition{}
	}
}

func (Sub2API) GetResourceForm(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
) (domain.ManagementForm, error) {
	if isSub2APITenantForm(formID) {
		return sub2APIGetTenantResourceForm(ctx, target, credential, resource, formID)
	}
	client, headers, err := sub2APIManagementClient(target, credential)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	switch formID {
	case sub2APIGroupSettingsForm:
		if resource.Kind != sub2APIGroupResourceKind {
			return domain.ManagementForm{}, errors.New("Sub2API group form is unavailable for this resource")
		}
		group, err := getSub2APIGroup(ctx, client, headers, resource.ExternalID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		values := map[string]any{"status": strings.TrimSpace(group.Status)}
		return domain.ManagementForm{
			ID: sub2APIGroupSettingsForm, Label: "分组状态",
			Revision: sub2APIFormRevision(values), Values: values, Warnings: []string{},
			Fields: []domain.ManagementFormField{{
				ID: "status", Label: "状态", Type: "select", Required: true,
				Options: []domain.ManagementFormOption{{Value: "active", Label: "启用"}, {Value: "inactive", Label: "停用"}},
			}},
		}, nil
	case sub2APIAccountGroupsForm:
		if resource.Kind != sub2APIAccountResourceKind {
			return domain.ManagementForm{}, errors.New("Sub2API account form is unavailable for this resource")
		}
		account, err := getSub2APIAccount(ctx, client, headers, resource.ExternalID)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		groups, err := getSub2APIGroups(ctx, client, headers)
		if err != nil {
			return domain.ManagementForm{}, err
		}
		groupIDs := normalizedSub2APIGroupIDs(account.GroupIDs)
		values := map[string]any{"groupIds": sub2APIGroupIDStrings(groupIDs)}
		options := make([]domain.ManagementFormOption, 0, len(groups))
		for _, group := range groups {
			if group.ID <= 0 || strings.TrimSpace(group.Status) != "active" {
				continue
			}
			label := strings.TrimSpace(group.Name)
			if label == "" {
				label = "Group " + strconv.FormatInt(group.ID, 10)
			}
			options = append(options, domain.ManagementFormOption{Value: strconv.FormatInt(group.ID, 10), Label: label})
		}
		sort.Slice(options, func(i, j int) bool { return options[i].Label < options[j].Label })
		return domain.ManagementForm{
			ID: sub2APIAccountGroupsForm, Label: "账号分组",
			Revision: sub2APIFormRevision(map[string]any{
				"accountId": account.ID, "platform": strings.TrimSpace(account.Platform), "groupIds": values["groupIds"],
			}),
			Values: values, Warnings: []string{"分组替换会立即影响这个账号的调度范围"},
			Fields: []domain.ManagementFormField{{
				ID: "groupIds", Label: "所属分组", Type: "multiselect", Required: true, Multiple: true, Options: options,
			}},
		}, nil
	default:
		return domain.ManagementForm{}, errors.New("Sub2API resource form is not supported")
	}
}

func (connector Sub2API) PreviewResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	actionContext ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	if isSub2APITenantForm(formID) {
		return sub2APIPreviewTenantResourceMutation(ctx, target, credential, resource, formID, request)
	}
	form, err := connector.GetResourceForm(ctx, target, credential, actionContext, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	if request.ExpectedRevision != form.Revision {
		return domain.ManagementMutationPreview{}, fmt.Errorf("%w: Sub2API resource", ErrRevisionConflict)
	}
	preview := domain.ManagementMutationPreview{
		FormID: formID, ActionLabel: form.Label, Revision: form.Revision,
		Before: cloneAnyMap(form.Values), After: cloneAnyMap(form.Values), Impact: map[string]any{}, Warnings: append([]string(nil), form.Warnings...),
	}
	switch formID {
	case sub2APIGroupSettingsForm:
		status, err := sub2APIStatusMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		preview.After["status"] = status
		preview.Changed = form.Values["status"] != status
		preview.Impact["affectedAccounts"] = safeInt64Attribute(resource.Attributes, "accountCount")
		if preview.Changed {
			preview.ChangedFields = []string{"status"}
		}
	case sub2APIAccountGroupsForm:
		groupIDs, err := sub2APIGroupIDsMutation(request.Values)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		client, headers, err := sub2APIManagementClient(target, credential)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		account, err := getSub2APIAccount(ctx, client, headers, resource.ExternalID)
		if err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		if err := checkSub2APIMixedChannel(ctx, client, headers, account, groupIDs); err != nil {
			return domain.ManagementMutationPreview{}, err
		}
		after := sub2APIGroupIDStrings(groupIDs)
		preview.After["groupIds"] = after
		before, _ := form.Values["groupIds"].([]string)
		preview.Changed = !stringSlicesEqual(before, after)
		preview.Impact["groupsBefore"] = len(before)
		preview.Impact["groupsAfter"] = len(after)
		preview.Impact["mixedChannelCheck"] = "passed"
		if preview.Changed {
			preview.ChangedFields = []string{"groupIds"}
		}
	default:
		return domain.ManagementMutationPreview{}, errors.New("Sub2API resource form is not supported")
	}
	return preview, nil
}

func (connector Sub2API) ExecuteResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	actionContext ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (ResourceMutationResponse, error) {
	if isSub2APITenantForm(formID) {
		return sub2APIExecuteTenantResourceMutation(ctx, target, credential, resource, formID, request)
	}
	preview, err := connector.PreviewResourceMutation(ctx, target, credential, actionContext, resource, formID, request)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if !preview.Changed {
		return ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: false}, nil
	}
	client, headers, err := sub2APIManagementClient(target, credential)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	path := ""
	var body any
	switch formID {
	case sub2APIGroupSettingsForm:
		status, _ := preview.After["status"].(string)
		path = "/api/v1/admin/groups/" + url.PathEscape(resource.ExternalID)
		body = map[string]any{"status": status}
	case sub2APIAccountGroupsForm:
		groupIDs, parseErr := sub2APIGroupIDsMutation(request.Values)
		if parseErr != nil {
			return ResourceMutationResponse{}, parseErr
		}
		path = "/api/v1/admin/accounts/" + url.PathEscape(resource.ExternalID)
		body = map[string]any{"group_ids": groupIDs}
	default:
		return ResourceMutationResponse{}, errors.New("Sub2API resource form is not supported")
	}
	var responsePayload sub2APIEnvelope[json.RawMessage]
	response, err := client.jsonDecodedResponse(ctx, http.MethodPut, path, headers, body, &responsePayload)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if responsePayload.Code != 0 {
		return ResourceMutationResponse{HTTPStatus: response.StatusCode}, errors.New("Sub2API management API reported failure")
	}
	updated, err := connector.GetResourceForm(ctx, target, credential, actionContext, resource, formID)
	if err != nil {
		return ResourceMutationResponse{HTTPStatus: response.StatusCode}, err
	}
	for _, field := range preview.ChangedFields {
		if !managementValuesEqual(updated.Values[field], preview.After[field]) {
			return ResourceMutationResponse{HTTPStatus: response.StatusCode}, errors.New("Sub2API management write verification failed")
		}
	}
	return ResourceMutationResponse{HTTPStatus: response.StatusCode, Changed: true}, nil
}

func sub2APIManagementClient(target Target, credential Credential) (*remoteClient, map[string]string, error) {
	key, err := requiredCredential(credential, "api_key", "admin API key")
	if err != nil {
		return nil, nil, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return nil, nil, err
	}
	return client, map[string]string{"x-api-key": key}, nil
}

func getSub2APIGroups(ctx context.Context, client *remoteClient, headers map[string]string) ([]sub2APIGroup, error) {
	var payload sub2APIEnvelope[[]sub2APIGroup]
	_, err := client.jsonDecodedResponse(ctx, http.MethodGet, "/api/v1/admin/groups/all?include_inactive=true", headers, nil, &payload)
	if err != nil {
		return nil, err
	}
	if payload.Code != 0 {
		return nil, errors.New("Sub2API groups API reported failure")
	}
	return payload.Data, nil
}

func getSub2APIGroup(ctx context.Context, client *remoteClient, headers map[string]string, externalID string) (sub2APIGroup, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(externalID), 10, 64)
	if err != nil || id <= 0 {
		return sub2APIGroup{}, ErrResourceMissing
	}
	groups, err := getSub2APIGroups(ctx, client, headers)
	if err != nil {
		return sub2APIGroup{}, err
	}
	for _, group := range groups {
		if group.ID == id {
			return group, nil
		}
	}
	return sub2APIGroup{}, ErrResourceMissing
}

func getSub2APIAccount(ctx context.Context, client *remoteClient, headers map[string]string, externalID string) (sub2APIAccount, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(externalID), 10, 64)
	if err != nil || id <= 0 {
		return sub2APIAccount{}, ErrResourceMissing
	}
	var payload sub2APIEnvelope[sub2APIAccount]
	_, err = client.jsonDecodedResponse(ctx, http.MethodGet, "/api/v1/admin/accounts/"+strconv.FormatInt(id, 10), headers, nil, &payload)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) {
			return sub2APIAccount{}, ErrResourceMissing
		}
		return sub2APIAccount{}, err
	}
	if payload.Code != 0 || payload.Data.ID != id {
		return sub2APIAccount{}, ErrResourceMissing
	}
	return payload.Data, nil
}

func checkSub2APIMixedChannel(ctx context.Context, client *remoteClient, headers map[string]string, account sub2APIAccount, groupIDs []int64) error {
	type mixedChannelResult struct {
		HasRisk *bool `json:"has_risk"`
	}
	var payload sub2APIEnvelope[mixedChannelResult]
	_, err := client.jsonDecodedResponse(ctx, http.MethodPost, "/api/v1/admin/accounts/check-mixed-channel", headers, map[string]any{
		"platform": strings.TrimSpace(account.Platform), "group_ids": groupIDs, "account_id": account.ID,
	}, &payload)
	if err != nil {
		return err
	}
	if payload.Code != 0 {
		return errors.New("Sub2API mixed-channel check rejected the selected groups")
	}
	if payload.Data.HasRisk == nil {
		return errors.New("Sub2API mixed-channel check returned an invalid risk result")
	}
	if *payload.Data.HasRisk {
		return errors.New("Sub2API mixed-channel check found incompatible channel groups")
	}
	return nil
}

func sub2APIStatusMutation(values map[string]any) (string, error) {
	if len(values) != 1 {
		return "", errors.New("Sub2API group form accepts only status")
	}
	status, ok := values["status"].(string)
	status = strings.TrimSpace(status)
	if !ok || (status != "active" && status != "inactive") {
		return "", errors.New("Sub2API group status must be active or inactive")
	}
	return status, nil
}

func sub2APIGroupIDsMutation(values map[string]any) ([]int64, error) {
	if len(values) != 1 {
		return nil, errors.New("Sub2API account form accepts only groupIds")
	}
	raw, exists := values["groupIds"]
	if !exists {
		return nil, errors.New("Sub2API account groupIds are required")
	}
	stringsValues := make([]string, 0)
	switch values := raw.(type) {
	case []string:
		stringsValues = append(stringsValues, values...)
	case []any:
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return nil, errors.New("Sub2API account groupIds must be strings")
			}
			stringsValues = append(stringsValues, text)
		}
	default:
		return nil, errors.New("Sub2API account groupIds must be an array")
	}
	if len(stringsValues) < 1 || len(stringsValues) > 100 {
		return nil, errors.New("Sub2API account groupIds must contain between 1 and 100 groups")
	}
	result := make([]int64, 0, len(stringsValues))
	seen := make(map[int64]struct{}, len(stringsValues))
	for _, value := range stringsValues {
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("Sub2API account groupIds contained an invalid group")
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result, nil
}

func sub2APIGroupIDStrings(values []int64) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = strconv.FormatInt(value, 10)
	}
	sort.Strings(result)
	return result
}

func sub2APIFormRevision(values map[string]any) string {
	encoded, _ := json.Marshal(values)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func safeInt64Attribute(values map[string]any, key string) int64 {
	switch value := values[key].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case float64:
		return int64(value)
	default:
		return 0
	}
}

func cloneAnyMap(values map[string]any) map[string]any {
	result := make(map[string]any, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func managementValuesEqual(left, right any) bool {
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return string(leftJSON) == string(rightJSON)
}

func stringSlicesEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
