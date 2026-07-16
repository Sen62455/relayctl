package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const unchangedConfigSnapshotInterval = 6 * time.Hour

type configSnapshotTarget struct {
	ResourceID    string
	ResourceName  string
	ResourceKind  string
	FormID        string
	Values        map[string]any
	FieldCoverage []string
	MissingFields []string
}

func configTargetsForResource(instance domain.Instance, resource domain.ExternalResource) []configSnapshotTarget {
	if resource.DeletedAt != nil {
		return nil
	}
	var formID string
	var fields []string
	values := map[string]any{}
	switch {
	case instance.Kind == domain.PlatformNewAPI && resource.Kind == "channel":
		formID = "channel-routing"
		fields = []string{"groups", "models", "priority", "weight"}
		copyGovernanceFields(values, resource.Attributes, fields)
	case instance.Kind == domain.PlatformCLIProxyAPI && resource.Kind == "cli_config" && resource.ExternalID == "configuration":
		formID = "configuration"
		fields = []string{
			"forceModelPrefix", "maxRetryIntervalSeconds", "quotaSwitchPreviewModel",
			"quotaSwitchProject", "requestRetry", "routingStrategy",
			"usageStatisticsEnabled", "websocketAuth",
		}
		copyGovernanceFields(values, resource.Attributes, fields)
	case instance.Kind == domain.PlatformSub2API && resource.Kind == "account":
		formID = "account-groups"
		fields = []string{"groupIds"}
		if raw, exists := resource.Attributes["groupIds"]; exists {
			values["groupIds"] = normalizeIdentifierList(raw)
		}
	case instance.Kind == domain.PlatformSub2API && resource.Kind == "group":
		formID = "group-settings"
		fields = []string{"status"}
		if status := strings.TrimSpace(resource.Status); status != "" {
			values["status"] = status
		}
	default:
		return nil
	}
	coverage := make([]string, 0, len(fields))
	missing := make([]string, 0, len(fields))
	for _, field := range fields {
		if _, exists := values[field]; exists {
			coverage = append(coverage, field)
		} else {
			missing = append(missing, field)
		}
	}
	return []configSnapshotTarget{{
		ResourceID: resource.ID, ResourceName: resource.DisplayName,
		ResourceKind: resource.Kind, FormID: formID, Values: normalizeGovernanceMap(values),
		FieldCoverage: coverage, MissingFields: missing,
	}}
}

func copyGovernanceFields(target, source map[string]any, fields []string) {
	for _, field := range fields {
		if value, exists := source[field]; exists && value != nil {
			target[field] = value
		}
	}
}

func normalizeIdentifierList(value any) []string {
	result := make([]string, 0)
	switch values := value.(type) {
	case []string:
		result = append(result, values...)
	case []int64:
		for _, item := range values {
			result = append(result, fmt.Sprint(item))
		}
	case []any:
		for _, item := range values {
			result = append(result, fmt.Sprint(item))
		}
	default:
		return result
	}
	seen := map[string]struct{}{}
	clean := result[:0]
	for _, item := range result {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		clean = append(clean, item)
	}
	sort.Strings(clean)
	return clean
}

func normalizeGovernanceMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return cloneMap(value)
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil || normalized == nil {
		return cloneMap(value)
	}
	return normalized
}

func governanceChecksum(values map[string]any) string {
	encoded, _ := json.Marshal(normalizeGovernanceMap(values))
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func governanceValueEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr == nil && rightErr == nil {
		var normalizedLeft, normalizedRight any
		if json.Unmarshal(leftJSON, &normalizedLeft) == nil && json.Unmarshal(rightJSON, &normalizedRight) == nil {
			return reflect.DeepEqual(normalizedLeft, normalizedRight)
		}
	}
	return reflect.DeepEqual(left, right)
}

func buildConfigDiffs(current, previous domain.ConfigSnapshot) []domain.ConfigSnapshotDiff {
	keys := make(map[string]struct{}, len(current.Values)+len(previous.Values))
	for key := range current.Values {
		keys[key] = struct{}{}
	}
	for key := range previous.Values {
		keys[key] = struct{}{}
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	diffs := make([]domain.ConfigSnapshotDiff, 0, len(ordered))
	for _, key := range ordered {
		before, beforeExists := previous.Values[key]
		after, afterExists := current.Values[key]
		if beforeExists && afterExists && governanceValueEqual(before, after) {
			continue
		}
		changeType := "changed"
		if !beforeExists {
			changeType = "added"
			before = nil
		}
		if !afterExists {
			changeType = "removed"
			after = nil
		}
		diffs = append(diffs, domain.ConfigSnapshotDiff{
			SnapshotID: current.ID, PreviousSnapshotID: previous.ID, FieldPath: key,
			ChangeType: changeType, BeforeValue: before, AfterValue: after, DetectedAt: current.ObservedAt,
		})
	}
	return diffs
}

func governanceChangeIsActive(status string) bool {
	switch status {
	case domain.GovernanceChangePendingApproval,
		domain.GovernanceChangeApproved,
		domain.GovernanceChangeScheduled,
		domain.GovernanceChangeExecuting,
		domain.GovernanceChangeRollbackPending:
		return true
	default:
		return false
	}
}

func governanceChangeAllowsResuggestion(status string) bool {
	switch status {
	case domain.GovernanceChangeFailed,
		domain.GovernanceChangeRolledBack,
		domain.GovernanceChangeRollbackFailed:
		return true
	default:
		return false
	}
}

func governanceChangeIsTerminal(status string) bool {
	return status != "" && !governanceChangeIsActive(status)
}

func cloneConfigSnapshot(value domain.ConfigSnapshot) domain.ConfigSnapshot {
	value.Values = normalizeGovernanceMap(value.Values)
	value.FieldCoverage = append([]string(nil), value.FieldCoverage...)
	value.MissingFields = append([]string(nil), value.MissingFields...)
	return value
}

func cloneDesiredStateTemplate(value domain.DesiredStateTemplate) domain.DesiredStateTemplate {
	value.DesiredValues = normalizeGovernanceMap(value.DesiredValues)
	return value
}

func cloneAutomationSuggestion(value domain.AutomationSuggestion) domain.AutomationSuggestion {
	value.ProposedValues = normalizeGovernanceMap(value.ProposedValues)
	return value
}

func cloneGovernanceChange(value domain.GovernanceChange) domain.GovernanceChange {
	value.Values = normalizeGovernanceMap(value.Values)
	value.BeforeValues = normalizeGovernanceMap(value.BeforeValues)
	value.AfterValues = normalizeGovernanceMap(value.AfterValues)
	value.RollbackValues = normalizeGovernanceMap(value.RollbackValues)
	value.Result = normalizeGovernanceMap(value.Result)
	value.Timeline = append([]domain.GovernanceChangeEvent(nil), value.Timeline...)
	for index := range value.Timeline {
		value.Timeline[index].Details = normalizeGovernanceMap(value.Timeline[index].Details)
	}
	return value
}
