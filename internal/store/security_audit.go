package store

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

var securityAuditActionPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{2,99}$`)

func validateSecurityAudit(event *domain.SecurityAuditEvent) error {
	if event == nil {
		return nil
	}
	_, err := encodeSecurityAudit(*event)
	return err
}

func securityAuditWithDetails(event *domain.SecurityAuditEvent, details map[string]any) *domain.SecurityAuditEvent {
	if event == nil {
		return nil
	}
	value := *event
	value.Details = cloneMap(event.Details)
	for key, item := range details {
		value.Details[key] = item
	}
	return &value
}

func encodeSecurityAudit(event domain.SecurityAuditEvent) ([]byte, error) {
	if !oneOfAuditValue(event.ActorType, "user", "api_client", "system", "anonymous") ||
		!boundedAuditText(event.ActorName, 1, 128, true) ||
		(event.ActorID != "" && !boundedAuditText(event.ActorID, 1, 128, false)) ||
		!securityAuditActionPattern.MatchString(event.Action) ||
		(event.TargetType != "" && !boundedAuditText(event.TargetType, 1, 80, false)) ||
		(event.TargetID != "" && !boundedAuditText(event.TargetID, 1, 160, false)) ||
		!oneOfAuditValue(event.Outcome, "succeeded", "failed", "denied") {
		return nil, conflict("invalid security audit")
	}
	details, err := json.Marshal(nonNilMap(event.Details))
	if err != nil {
		return nil, conflict("encode audit details")
	}
	return details, nil
}

func boundedAuditText(value string, minimum, maximum int, trim bool) bool {
	if trim {
		value = strings.TrimSpace(value)
	}
	length := utf8.RuneCountInString(value)
	return length >= minimum && length <= maximum
}

func oneOfAuditValue(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}
