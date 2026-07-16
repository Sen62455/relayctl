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
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	newAPIChannelRoutingFormID    = "channel-routing"
	newAPIMaxRoutingWeight        = int64(1_000_000)
	newAPIMinRoutingPriority      = int64(-999)
	newAPIMaxRoutingPriority      = int64(1_000_000)
	newAPIMaxRoutingModelRunes    = 255
	newAPIMaxRoutingGroupCSVBytes = 64
	newAPIMaxRoutingValues        = 4096
)

type newAPIChannelRoutingState struct {
	ChannelID int64
	Weight    int64
	Priority  int64
	Models    []string
	Groups    []string
}

type newAPIChannelRoutingSnapshot struct {
	State        newAPIChannelRoutingState
	ModelOptions []string
	GroupOptions []string
}

type newAPIChannelRoutingRecord struct {
	ID       int64   `json:"id"`
	Weight   *uint64 `json:"weight"`
	Priority *int64  `json:"priority"`
	Models   string  `json:"models"`
	Group    string  `json:"group"`
}

var _ ResourceMutationManager = NewAPI{}

func (NewAPI) ResourceForms(actionContext ResourceActionContext, resource domain.ExternalResource) []domain.ResourceFormDefinition {
	if forms := newAPITenantResourceForms(actionContext, resource); len(forms) > 0 {
		return forms
	}
	if !newAPIChannelRoutingResource(resource) || !supportsCapability(actionContext, CapabilityNewAPIChannelRouting) {
		return []domain.ResourceFormDefinition{}
	}
	return []domain.ResourceFormDefinition{{
		ID:          newAPIChannelRoutingFormID,
		Label:       "渠道路由配置",
		Description: "调整渠道权重、优先级、模型和可用分组。",
		Tone:        "default",
	}}
}

func (NewAPI) GetResourceForm(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
) (domain.ManagementForm, error) {
	if isNewAPITenantForm(formID) {
		return newAPIGetTenantResourceForm(ctx, target, credential, resource, formID)
	}
	channelID, client, headers, err := newAPIChannelRoutingClient(target, credential, resource, formID)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	snapshot, err := newAPILoadChannelRoutingSnapshot(ctx, client, headers, channelID)
	if err != nil {
		return domain.ManagementForm{}, err
	}
	return newAPIChannelRoutingForm(snapshot), nil
}

func (NewAPI) PreviewResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (domain.ManagementMutationPreview, error) {
	if isNewAPITenantForm(formID) {
		return newAPIPreviewTenantResourceMutation(ctx, target, credential, resource, formID, request)
	}
	channelID, client, headers, err := newAPIChannelRoutingClient(target, credential, resource, formID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	snapshot, err := newAPILoadChannelRoutingSnapshot(ctx, client, headers, channelID)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	revision := newAPIChannelRoutingRevision(snapshot.State)
	if err := newAPIRequireRoutingRevision(request.ExpectedRevision, revision); err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	after, err := newAPIChannelRoutingRequest(snapshot, request.Values)
	if err != nil {
		return domain.ManagementMutationPreview{}, err
	}
	changedFields := newAPIChannelRoutingChangedFields(snapshot.State, after)
	return domain.ManagementMutationPreview{
		FormID:        newAPIChannelRoutingFormID,
		ActionLabel:   "更新渠道路由",
		Revision:      revision,
		Changed:       len(changedFields) > 0,
		ChangedFields: changedFields,
		Before:        newAPIChannelRoutingValues(snapshot.State),
		After:         newAPIChannelRoutingValues(after),
		Impact:        newAPIChannelRoutingImpact(snapshot.State, after),
		Warnings:      []string{},
	}, nil
}

func (NewAPI) ExecuteResourceMutation(
	ctx context.Context,
	target Target,
	credential Credential,
	_ ResourceActionContext,
	resource domain.ExternalResource,
	formID string,
	request domain.ResourceMutationRequest,
) (ResourceMutationResponse, error) {
	if isNewAPITenantForm(formID) {
		return newAPIExecuteTenantResourceMutation(ctx, target, credential, resource, formID, request)
	}
	channelID, client, headers, err := newAPIChannelRoutingClient(target, credential, resource, formID)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	snapshot, err := newAPILoadChannelRoutingSnapshot(ctx, client, headers, channelID)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if err := newAPIRequireRoutingRevision(request.ExpectedRevision, newAPIChannelRoutingRevision(snapshot.State)); err != nil {
		return ResourceMutationResponse{}, err
	}
	after, err := newAPIChannelRoutingRequest(snapshot, request.Values)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if newAPIChannelRoutingEqual(snapshot.State, after) {
		return ResourceMutationResponse{HTTPStatus: http.StatusOK, Changed: false}, nil
	}

	updateRequest := map[string]any{
		"id":       channelID,
		"weight":   after.Weight,
		"priority": after.Priority,
		"models":   strings.Join(after.Models, ","),
		"group":    strings.Join(after.Groups, ","),
	}
	var updateResponse struct {
		Success bool `json:"success"`
	}
	response, err := client.jsonDecodedResponse(
		ctx,
		http.MethodPut,
		"/api/channel/",
		headers,
		updateRequest,
		&updateResponse,
	)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if !updateResponse.Success {
		return ResourceMutationResponse{}, errors.New("NewAPI channel update API reported failure")
	}
	readBack, err := newAPIReadChannelRoutingState(ctx, client, headers, channelID)
	if err != nil {
		return ResourceMutationResponse{}, err
	}
	if !newAPIChannelRoutingEqual(readBack, after) {
		return ResourceMutationResponse{}, errors.New("NewAPI channel routing read-back did not match requested values")
	}
	return ResourceMutationResponse{HTTPStatus: response.StatusCode, Changed: true}, nil
}

func newAPIChannelRoutingClient(
	target Target,
	credential Credential,
	resource domain.ExternalResource,
	formID string,
) (int64, *remoteClient, map[string]string, error) {
	if formID != newAPIChannelRoutingFormID || !newAPIChannelRoutingResource(resource) {
		return 0, nil, nil, errors.New("management form is not available for this resource")
	}
	channelID, err := positiveExternalID(resource, "NewAPI channel")
	if err != nil {
		return 0, nil, nil, err
	}
	headers, err := newAPIManagementHeaders(credential)
	if err != nil {
		return 0, nil, nil, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return 0, nil, nil, err
	}
	return channelID, client, headers, nil
}

func newAPIChannelRoutingResource(resource domain.ExternalResource) bool {
	if resource.Kind != "channel" || resource.DeletedAt != nil {
		return false
	}
	channelID, err := strconv.ParseInt(strings.TrimSpace(resource.ExternalID), 10, 64)
	return err == nil && channelID > 0
}

func newAPILoadChannelRoutingSnapshot(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	channelID int64,
) (newAPIChannelRoutingSnapshot, error) {
	state, err := newAPIReadChannelRoutingState(ctx, client, headers, channelID)
	if err != nil {
		return newAPIChannelRoutingSnapshot{}, err
	}
	groups, err := newAPIReadChannelRoutingOptions(ctx, client, headers, "/api/group/", "group")
	if err != nil {
		return newAPIChannelRoutingSnapshot{}, err
	}
	models, err := newAPIReadChannelRoutingOptions(ctx, client, headers, "/api/channel/models_enabled", "model")
	if err != nil {
		return newAPIChannelRoutingSnapshot{}, err
	}
	models, err = newAPINormalizeRoutingItems(append(models, state.Models...), "model", false, false)
	if err != nil {
		return newAPIChannelRoutingSnapshot{}, err
	}
	groups, err = newAPINormalizeRoutingItems(append(groups, state.Groups...), "group", false, false)
	if err != nil {
		return newAPIChannelRoutingSnapshot{}, err
	}
	return newAPIChannelRoutingSnapshot{State: state, ModelOptions: models, GroupOptions: groups}, nil
}

func newAPIReadChannelRoutingState(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	channelID int64,
) (newAPIChannelRoutingState, error) {
	var payload newAPIEnvelope[*newAPIChannelRoutingRecord]
	_, err := client.jsonDecodedResponse(
		ctx,
		http.MethodGet,
		"/api/channel/"+strconv.FormatInt(channelID, 10),
		headers,
		nil,
		&payload,
	)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) {
			return newAPIChannelRoutingState{}, fmt.Errorf("%w: NewAPI channel", ErrResourceMissing)
		}
		return newAPIChannelRoutingState{}, err
	}
	if !payload.Success || payload.Data == nil {
		return newAPIChannelRoutingState{}, errors.New("NewAPI channel API reported failure")
	}
	channel := payload.Data
	if channel.ID != channelID {
		return newAPIChannelRoutingState{}, errors.New("NewAPI channel response identifier did not match the requested resource")
	}
	weight := int64(0)
	if channel.Weight != nil {
		if *channel.Weight > uint64(newAPIMaxRoutingWeight) {
			return newAPIChannelRoutingState{}, errors.New("NewAPI channel response contained an unsupported routing weight")
		}
		weight = int64(*channel.Weight)
	}
	priority := int64(0)
	if channel.Priority != nil {
		priority = *channel.Priority
		if priority < newAPIMinRoutingPriority || priority > newAPIMaxRoutingPriority {
			return newAPIChannelRoutingState{}, errors.New("NewAPI channel response contained an unsupported routing priority")
		}
	}
	models, err := newAPIParseRoutingCSV(channel.Models, "model")
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	groups, err := newAPIParseRoutingCSV(channel.Group, "group")
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	return newAPIChannelRoutingState{
		ChannelID: channelID,
		Weight:    weight,
		Priority:  priority,
		Models:    models,
		Groups:    groups,
	}, nil
}

func newAPIReadChannelRoutingOptions(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	path string,
	kind string,
) ([]string, error) {
	var payload newAPIEnvelope[[]string]
	_, err := client.jsonDecodedResponse(ctx, http.MethodGet, path, headers, nil, &payload)
	if err != nil {
		return nil, err
	}
	if !payload.Success || payload.Data == nil {
		return nil, errors.New("NewAPI channel routing options API reported failure")
	}
	values, err := newAPINormalizeRoutingItems(payload.Data, kind, false, false)
	if err != nil {
		return nil, errors.New("NewAPI channel routing options response was invalid")
	}
	return values, nil
}

func newAPIChannelRoutingForm(snapshot newAPIChannelRoutingSnapshot) domain.ManagementForm {
	weightMin := float64(0)
	weightMax := float64(newAPIMaxRoutingWeight)
	priorityMin := float64(newAPIMinRoutingPriority)
	priorityMax := float64(newAPIMaxRoutingPriority)
	return domain.ManagementForm{
		ID:          newAPIChannelRoutingFormID,
		Label:       "渠道路由配置",
		Description: "调整渠道权重、优先级、模型和可用分组。",
		Revision:    newAPIChannelRoutingRevision(snapshot.State),
		Fields: []domain.ManagementFormField{
			{ID: "weight", Label: "权重", Type: "integer", Required: true, Min: &weightMin, Max: &weightMax},
			{ID: "priority", Label: "优先级", Type: "integer", Required: true, Min: &priorityMin, Max: &priorityMax},
			{ID: "models", Label: "模型", Type: "select", Required: true, Multiple: true, Options: newAPIChannelRoutingFormOptions(snapshot.ModelOptions)},
			{ID: "groups", Label: "分组", Type: "select", Required: true, Multiple: true, Options: newAPIChannelRoutingFormOptions(snapshot.GroupOptions)},
		},
		Values:   newAPIChannelRoutingValues(snapshot.State),
		Warnings: []string{},
	}
}

func newAPIChannelRoutingFormOptions(values []string) []domain.ManagementFormOption {
	options := make([]domain.ManagementFormOption, 0, len(values))
	for _, value := range values {
		options = append(options, domain.ManagementFormOption{Value: value, Label: value})
	}
	return options
}

func newAPIChannelRoutingRequest(
	snapshot newAPIChannelRoutingSnapshot,
	values map[string]any,
) (newAPIChannelRoutingState, error) {
	if len(values) != 4 {
		return newAPIChannelRoutingState{}, errors.New("NewAPI channel routing form requires exactly four fields")
	}
	for key := range values {
		switch key {
		case "weight", "priority", "models", "groups":
		default:
			return newAPIChannelRoutingState{}, errors.New("NewAPI channel routing form contained an unsupported field")
		}
	}
	weight, err := newAPIRoutingInteger(values["weight"], 0, newAPIMaxRoutingWeight, "weight")
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	priority, err := newAPIRoutingInteger(values["priority"], newAPIMinRoutingPriority, newAPIMaxRoutingPriority, "priority")
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	models, err := newAPIRoutingRequestItems(values["models"], "model", snapshot.ModelOptions)
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	groups, err := newAPIRoutingRequestItems(values["groups"], "group", snapshot.GroupOptions)
	if err != nil {
		return newAPIChannelRoutingState{}, err
	}
	return newAPIChannelRoutingState{
		ChannelID: snapshot.State.ChannelID,
		Weight:    weight,
		Priority:  priority,
		Models:    models,
		Groups:    groups,
	}, nil
}

func newAPIRoutingInteger(value any, minimum, maximum int64, field string) (int64, error) {
	var result int64
	valid := true
	switch typed := value.(type) {
	case int:
		result = int64(typed)
	case int8:
		result = int64(typed)
	case int16:
		result = int64(typed)
	case int32:
		result = int64(typed)
	case int64:
		result = typed
	case uint:
		if uint64(typed) > math.MaxInt64 {
			valid = false
		} else {
			result = int64(typed)
		}
	case uint8:
		result = int64(typed)
	case uint16:
		result = int64(typed)
	case uint32:
		result = int64(typed)
	case uint64:
		if typed > math.MaxInt64 {
			valid = false
		} else {
			result = int64(typed)
		}
	case float32:
		floatValue := float64(typed)
		if math.IsNaN(floatValue) || math.IsInf(floatValue, 0) || math.Trunc(floatValue) != floatValue || floatValue < math.MinInt64 || floatValue > math.MaxInt64 {
			valid = false
		} else {
			result = int64(floatValue)
		}
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < math.MinInt64 || typed > math.MaxInt64 {
			valid = false
		} else {
			result = int64(typed)
		}
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			valid = false
		} else {
			result = parsed
		}
	default:
		valid = false
	}
	if !valid || result < minimum || result > maximum {
		return 0, fmt.Errorf("NewAPI channel routing %s must be an integer between %d and %d", field, minimum, maximum)
	}
	return result, nil
}

func newAPIRoutingRequestItems(value any, kind string, options []string) ([]string, error) {
	var raw []string
	switch typed := value.(type) {
	case []string:
		raw = append([]string(nil), typed...)
	case []any:
		raw = make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("NewAPI channel routing %ss must be a string array", kind)
			}
			raw = append(raw, text)
		}
	default:
		return nil, fmt.Errorf("NewAPI channel routing %ss must be a string array", kind)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("NewAPI channel routing requires at least one %s", kind)
	}
	values, err := newAPINormalizeRoutingItems(raw, kind, true, true)
	if err != nil {
		return nil, err
	}
	if kind == "group" && len(strings.Join(values, ",")) > newAPIMaxRoutingGroupCSVBytes {
		return nil, errors.New("NewAPI channel routing group CSV exceeded 64 bytes")
	}
	allowed := make(map[string]struct{}, len(options))
	for _, option := range options {
		allowed[option] = struct{}{}
	}
	for _, item := range values {
		if _, exists := allowed[item]; !exists {
			return nil, fmt.Errorf("NewAPI channel routing selected an unavailable %s", kind)
		}
	}
	return values, nil
}

func newAPIParseRoutingCSV(value string, kind string) ([]string, error) {
	if value == "" {
		return []string{}, nil
	}
	values, err := newAPINormalizeRoutingItems(strings.Split(value, ","), kind, false, false)
	if err != nil {
		return nil, fmt.Errorf("NewAPI channel response contained invalid %s CSV", kind)
	}
	if kind == "group" && len(strings.Join(values, ",")) > newAPIMaxRoutingGroupCSVBytes {
		return nil, errors.New("NewAPI channel response contained invalid group CSV")
	}
	return values, nil
}

func newAPINormalizeRoutingItems(
	values []string,
	kind string,
	strictWhitespace bool,
	rejectDuplicates bool,
) ([]string, error) {
	if len(values) > newAPIMaxRoutingValues {
		return nil, fmt.Errorf("NewAPI channel routing contained too many %ss", kind)
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, raw := range values {
		if !utf8.ValidString(raw) {
			return nil, fmt.Errorf("NewAPI channel routing contained an invalid %s", kind)
		}
		for _, character := range raw {
			if unicode.IsControl(character) {
				return nil, fmt.Errorf("NewAPI channel routing %s contained a control character", kind)
			}
		}
		value := strings.TrimSpace(raw)
		if value == "" || (strictWhitespace && value != raw) || strings.Contains(value, ",") {
			return nil, fmt.Errorf("NewAPI channel routing contained an invalid %s", kind)
		}
		switch kind {
		case "model":
			if utf8.RuneCountInString(value) > newAPIMaxRoutingModelRunes {
				return nil, errors.New("NewAPI channel routing model exceeded 255 characters")
			}
		case "group":
			if len(value) > newAPIMaxRoutingGroupCSVBytes {
				return nil, errors.New("NewAPI channel routing group exceeded 64 bytes")
			}
		default:
			return nil, errors.New("NewAPI channel routing item kind is unsupported")
		}
		if _, exists := seen[value]; exists {
			if rejectDuplicates {
				return nil, fmt.Errorf("NewAPI channel routing contained a duplicate %s", kind)
			}
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Strings(result)
	return result, nil
}

func newAPIChannelRoutingRevision(state newAPIChannelRoutingState) string {
	models := append([]string(nil), state.Models...)
	groups := append([]string(nil), state.Groups...)
	sort.Strings(models)
	sort.Strings(groups)
	canonical := struct {
		Domain    string   `json:"domain"`
		ChannelID int64    `json:"channelId"`
		Weight    int64    `json:"weight"`
		Priority  int64    `json:"priority"`
		Models    []string `json:"models"`
		Groups    []string `json:"groups"`
	}{
		Domain:    "relayctl:newapi:channel-routing:v1",
		ChannelID: state.ChannelID,
		Weight:    state.Weight,
		Priority:  state.Priority,
		Models:    models,
		Groups:    groups,
	}
	encoded, _ := json.Marshal(canonical)
	digest := sha256.Sum256(encoded)
	clear(encoded)
	return hex.EncodeToString(digest[:])
}

func newAPIRequireRoutingRevision(expected, current string) error {
	if strings.TrimSpace(expected) == "" || expected != current {
		return fmt.Errorf("%w: reload the NewAPI channel routing form", ErrRevisionConflict)
	}
	return nil
}

func newAPIChannelRoutingValues(state newAPIChannelRoutingState) map[string]any {
	return map[string]any{
		"weight":   state.Weight,
		"priority": state.Priority,
		"models":   append([]string(nil), state.Models...),
		"groups":   append([]string(nil), state.Groups...),
	}
}

func newAPIChannelRoutingChangedFields(before, after newAPIChannelRoutingState) []string {
	changed := make([]string, 0, 4)
	if before.Weight != after.Weight {
		changed = append(changed, "weight")
	}
	if before.Priority != after.Priority {
		changed = append(changed, "priority")
	}
	if !slices.Equal(before.Models, after.Models) {
		changed = append(changed, "models")
	}
	if !slices.Equal(before.Groups, after.Groups) {
		changed = append(changed, "groups")
	}
	return changed
}

func newAPIChannelRoutingImpact(before, after newAPIChannelRoutingState) map[string]any {
	beforeCombinations := int64(len(before.Models)) * int64(len(before.Groups))
	afterCombinations := int64(len(after.Models)) * int64(len(after.Groups))
	sharedCombinations := int64(newAPIStringIntersectionCount(before.Models, after.Models)) *
		int64(newAPIStringIntersectionCount(before.Groups, after.Groups))
	return map[string]any{
		"abilityCombinationsBefore":  beforeCombinations,
		"abilityCombinationsAfter":   afterCombinations,
		"abilityCombinationsAdded":   afterCombinations - sharedCombinations,
		"abilityCombinationsRemoved": beforeCombinations - sharedCombinations,
	}
}

func newAPIStringIntersectionCount(left, right []string) int {
	count := 0
	leftIndex := 0
	rightIndex := 0
	for leftIndex < len(left) && rightIndex < len(right) {
		switch strings.Compare(left[leftIndex], right[rightIndex]) {
		case -1:
			leftIndex++
		case 1:
			rightIndex++
		default:
			count++
			leftIndex++
			rightIndex++
		}
	}
	return count
}

func newAPIChannelRoutingEqual(left, right newAPIChannelRoutingState) bool {
	return left.ChannelID == right.ChannelID &&
		left.Weight == right.Weight &&
		left.Priority == right.Priority &&
		slices.Equal(left.Models, right.Models) &&
		slices.Equal(left.Groups, right.Groups)
}
