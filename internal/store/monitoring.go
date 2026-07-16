package store

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type resourceRecord struct {
	resource domain.ExternalResource
	instance domain.Instance
	stream   *domain.CollectionStreamStatus
}

func buildResourcePage(records []resourceRecord, filter domain.ResourceFilter, now time.Time) domain.ResourcePage {
	baseFiltered := make([]resourceRecord, 0, len(records))
	for index := range records {
		if !resourceMatchesBase(records[index], filter) {
			continue
		}
		records[index].resource.Assessment = assessResource(records[index].resource, records[index].stream, now)
		baseFiltered = append(baseFiltered, records[index])
	}
	records = baseFiltered

	summary := domain.ResourceSummary{}
	for _, record := range records {
		if record.resource.DeletedAt != nil {
			summary.Retired++
			continue
		}
		summary.Total++
		switch record.resource.Assessment.Availability {
		case "available":
			summary.Available++
		case "unavailable":
			summary.Unavailable++
		default:
			summary.Unknown++
		}
		if record.resource.Assessment.NeedsAttention {
			summary.Attention++
		}
		if record.resource.Assessment.Stale {
			summary.Stale++
		}
	}

	filtered := make([]resourceRecord, 0, len(records))
	for _, record := range records {
		if !resourceMatchesHealth(record.resource, filter) {
			continue
		}
		filtered = append(filtered, record)
	}
	sortResourceRecords(filtered, filter.Sort, filter.Direction)

	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	total := len(filtered)
	start := min(offset, total)
	end := min(start+limit, total)
	items := make([]domain.ExternalResource, 0, end-start)
	for _, record := range filtered[start:end] {
		items = append(items, cloneResource(record.resource))
	}
	return domain.ResourcePage{
		Items:   items,
		Total:   total,
		Summary: summary,
		Pagination: domain.Pagination{
			Offset:  offset,
			Limit:   limit,
			Total:   total,
			HasMore: end < total,
		},
	}
}

func resourceMatchesBase(record resourceRecord, filter domain.ResourceFilter) bool {
	resource := record.resource
	if filter.InstanceID != "" && resource.InstanceID != filter.InstanceID {
		return false
	}
	if filter.Kind != "" && resource.Kind != filter.Kind {
		return false
	}
	if filter.Status != "" && resource.Status != filter.Status {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(resource.DisplayName), query) ||
		strings.Contains(strings.ToLower(resource.ExternalID), query) ||
		strings.Contains(strings.ToLower(record.instance.Name), query)
}

func resourceMatchesHealth(resource domain.ExternalResource, filter domain.ResourceFilter) bool {
	health := strings.TrimSpace(strings.ToLower(filter.Health))
	if health == "retired" {
		return resource.DeletedAt != nil
	}
	if resource.DeletedAt != nil && !filter.IncludeDeleted {
		return false
	}
	switch health {
	case "":
		return true
	case "available", "unavailable", "unknown":
		return resource.DeletedAt == nil && resource.Assessment.Availability == health
	case "attention":
		return resource.DeletedAt == nil && resource.Assessment.NeedsAttention
	case "stale":
		return resource.DeletedAt == nil && resource.Assessment.Stale
	default:
		return false
	}
}

func assessResource(resource domain.ExternalResource, stream *domain.CollectionStreamStatus, now time.Time) domain.ResourceAssessment {
	assessment := domain.ResourceAssessment{Availability: "unknown", Reasons: []string{}}
	if resource.DeletedAt != nil {
		assessment.Reasons = append(assessment.Reasons, "retired")
		return assessment
	}

	status := strings.ToLower(strings.TrimSpace(resource.Status))
	unavailable := false
	available := false
	switch resource.Kind {
	case "channel":
		available = status == "enabled" && !attributeFalse(resource.Attributes, "enabled")
		unavailable = status == "disabled" || status == "auto_disabled" || attributeFalse(resource.Attributes, "enabled")
	case "account":
		available = status == "active" && !attributeFalse(resource.Attributes, "schedulable")
		unavailable = status != "" && status != "active"
		unavailable = unavailable || attributeFalse(resource.Attributes, "schedulable")
	case "auth_file":
		available = (status == "active" || status == "refreshing") && !attributeFalse(resource.Attributes, "available")
		unavailable = status != "" && status != "active" && status != "refreshing"
		unavailable = unavailable || attributeFalse(resource.Attributes, "available") || attributeTrue(resource.Attributes, "disabled") || attributeTrue(resource.Attributes, "unavailable")
	default:
		available = status == "active" || status == "enabled" || status == "healthy" || status == "available"
		unavailable = status == "disabled" || status == "inactive" || status == "stopped" || status == "auto_disabled" || status == "down" || status == "failed" || status == "error" || status == "unavailable" || status == "expired"
	}
	if unavailable {
		assessment.Availability = "unavailable"
	} else if available {
		assessment.Availability = "available"
	}

	if status == "disabled" || status == "inactive" || status == "stopped" || attributeTrue(resource.Attributes, "disabled") || attributeFalse(resource.Attributes, "enabled") {
		assessment.Reasons = appendReason(assessment.Reasons, "disabled")
	}
	if status == "degraded" {
		assessment.Reasons = appendReason(assessment.Reasons, "status_degraded")
	}
	if status == "auto_disabled" {
		assessment.Reasons = appendReason(assessment.Reasons, "auto_disabled")
	}
	if status == "unavailable" || attributeTrue(resource.Attributes, "unavailable") || attributeFalse(resource.Attributes, "available") {
		assessment.Reasons = appendReason(assessment.Reasons, "unavailable")
	}
	if attributeFalse(resource.Attributes, "schedulable") {
		assessment.Reasons = appendReason(assessment.Reasons, "not_schedulable")
	}
	if attributePositive(resource.Attributes, "recentFailed") {
		assessment.Reasons = appendReason(assessment.Reasons, "recent_failures")
	}
	if unavailable && len(assessment.Reasons) == 0 {
		assessment.Reasons = append(assessment.Reasons, "status_unavailable")
	}

	if stream == nil {
		assessment.Stale = true
		assessment.Reasons = appendReason(assessment.Reasons, "collection_never_succeeded")
	} else {
		deriveCollectionStreamState(stream, now)
		switch stream.State {
		case "never":
			assessment.Stale = true
			assessment.Reasons = appendReason(assessment.Reasons, "collection_never_succeeded")
		case "stale":
			assessment.Stale = true
			assessment.Reasons = appendReason(assessment.Reasons, "collection_stale")
		case "retrying":
			assessment.Reasons = appendReason(assessment.Reasons, "collection_retrying")
		case "disabled":
			assessment.Reasons = appendReason(assessment.Reasons, "collection_disabled")
		}
	}
	assessment.NeedsAttention = assessment.Availability == "unavailable" || assessment.Stale || len(assessment.Reasons) > 0
	return assessment
}

func sortResourceRecords(records []resourceRecord, field, direction string) {
	field = strings.TrimSpace(field)
	if field == "" {
		field = "name"
	}
	descending := strings.EqualFold(strings.TrimSpace(direction), "desc")
	sort.SliceStable(records, func(i, j int) bool {
		left := records[i].resource
		right := records[j].resource
		comparison := 0
		switch field {
		case "status":
			comparison = strings.Compare(strings.ToLower(left.Status), strings.ToLower(right.Status))
		case "firstSeen", "firstSeenAt":
			comparison = left.FirstSeenAt.Compare(right.FirstSeenAt)
		case "lastSeen", "lastSeenAt":
			comparison = left.LastSeenAt.Compare(right.LastSeenAt)
		case "attention":
			comparison = compareBool(left.Assessment.NeedsAttention, right.Assessment.NeedsAttention)
		default:
			comparison = strings.Compare(strings.ToLower(left.DisplayName), strings.ToLower(right.DisplayName))
		}
		if comparison == 0 {
			comparison = strings.Compare(strings.ToLower(left.DisplayName), strings.ToLower(right.DisplayName))
		}
		if comparison == 0 {
			comparison = strings.Compare(left.ExternalID, right.ExternalID)
		}
		if comparison == 0 {
			comparison = strings.Compare(left.ID, right.ID)
		}
		if descending {
			return comparison > 0
		}
		return comparison < 0
	})
}

func deriveCollectionStreamState(stream *domain.CollectionStreamStatus, now time.Time) {
	if stream == nil {
		return
	}
	if !stream.InstanceEnabled || !stream.Enabled {
		stream.State = "disabled"
		return
	}
	if stream.LeaseActive {
		stream.State = "running"
		return
	}
	if stream.FailureCount > 0 {
		stream.State = "retrying"
		return
	}
	if stream.LastSuccessAt == nil {
		stream.State = "never"
		return
	}
	interval := time.Duration(stream.CollectionIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = time.Minute
	}
	switch stream.Stream {
	case domain.CollectionStreamResources:
		interval = max(interval, 5*time.Minute)
	case domain.CollectionStreamUsage:
		interval = max(interval, time.Minute)
	}
	if stream.LastSuccessAt.Before(now.Add(-3 * interval)) {
		stream.State = "stale"
		return
	}
	stream.State = "fresh"
}

func appendReason(reasons []string, value string) []string {
	for _, reason := range reasons {
		if reason == value {
			return reasons
		}
	}
	return append(reasons, value)
}

func attributeTrue(attributes map[string]any, key string) bool {
	value, ok := attributes[key].(bool)
	return ok && value
}

func attributeFalse(attributes map[string]any, key string) bool {
	value, ok := attributes[key].(bool)
	return ok && !value
}

func attributePositive(attributes map[string]any, key string) bool {
	switch value := attributes[key].(type) {
	case int:
		return value > 0
	case int64:
		return value > 0
	case float64:
		return value > 0
	case json.Number:
		parsed, err := strconv.ParseFloat(value.String(), 64)
		return err == nil && parsed > 0
	default:
		return false
	}
}

func compareBool(left, right bool) int {
	if left == right {
		return 0
	}
	if left {
		return 1
	}
	return -1
}
