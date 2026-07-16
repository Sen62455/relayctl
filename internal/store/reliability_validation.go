package store

import (
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

func validateRequestObservations(observations []domain.RequestObservation) error {
	for _, observation := range observations {
		if observation.OccurredAt.IsZero() || !validSHA256(observation.SourceKey) {
			return conflict("validate request observation identity")
		}
		if !oneOf(observation.Source,
			domain.RequestSourceSub2APIOps, domain.RequestSourceNewAPILogs, domain.RequestSourceCPALogs,
		) {
			return conflict("validate request observation source")
		}
		if (observation.Source == domain.RequestSourceNewAPILogs && observation.MeasurementLayer != domain.MeasurementEdge) ||
			(observation.Source != domain.RequestSourceNewAPILogs && observation.MeasurementLayer != domain.MeasurementUpstream) {
			return conflict("validate request observation layer")
		}
		if !oneOf(observation.Outcome, domain.RequestOutcomeSuccess, domain.RequestOutcomeError, domain.RequestOutcomeUnknown) {
			return conflict("validate request observation outcome")
		}
		if observation.StatusCode != 0 && (observation.StatusCode < 100 || observation.StatusCode > 599) {
			return conflict("validate request observation status")
		}
		if !oneOf(observation.ErrorClass,
			domain.ErrorClassNone, domain.ErrorClassClient, domain.ErrorClassChannel,
			domain.ErrorClassAccount, domain.ErrorClassRateLimit, domain.ErrorClassQuota,
			domain.ErrorClassModel, domain.ErrorClassUpstream, domain.ErrorClassUnknown,
		) {
			return conflict("validate request observation error class")
		}
		if !oneOf(observation.ClassificationConfidence,
			domain.ConfidenceExact, domain.ConfidenceHigh, domain.ConfidenceMedium, domain.ConfidenceLow,
		) {
			return conflict("validate request observation confidence")
		}
		if (observation.LatencyMS != nil && *observation.LatencyMS < 0) ||
			(observation.TTFTMS != nil && *observation.TTFTMS < 0) ||
			(observation.ChargeMicrounits != nil && *observation.ChargeMicrounits < 0) ||
			(observation.CostMicrounits != nil && *observation.CostMicrounits < 0) ||
			observation.InputTokens < 0 || observation.OutputTokens < 0 {
			return conflict("validate request observation metrics")
		}
		if (observation.RequestFingerprint != "" && !validSHA256(observation.RequestFingerprint)) ||
			(observation.UpstreamFingerprint != "" && !validSHA256(observation.UpstreamFingerprint)) {
			return conflict("validate request observation fingerprint")
		}
		if !validStoredText(observation.Model, 160) || !validStoredText(observation.Channel, 128) ||
			!validStoredText(observation.Account, 128) || !validStoredText(observation.Group, 128) ||
			!validTenantKey(observation.TenantKey) || !validTenantKey(observation.CredentialKey) ||
			!validCurrencyCode(observation.Currency, 16) ||
			!validStoredEnum(observation.ErrorCode, 96) {
			return conflict("validate request observation text")
		}
		if observation.Outcome == domain.RequestOutcomeSuccess && observation.ErrorClass != domain.ErrorClassNone {
			return conflict("validate successful request classification")
		}
		if observation.Outcome == domain.RequestOutcomeError && observation.ErrorClass == domain.ErrorClassNone {
			return conflict("validate failed request classification")
		}
		if err := validateRequestObservationContract(observation); err != nil {
			return conflict("validate request observation dimensions")
		}
		if (observation.ChargeMicrounits != nil || observation.CostMicrounits != nil) && observation.Currency == "" {
			return conflict("validate request observation currency")
		}
	}
	return nil
}

func validTenantKey(value string) bool {
	return value == "" || validPositiveDecimal(value)
}

func validateRequestObservationContract(observation domain.RequestObservation) error {
	dimensions := nonNilMap(observation.Dimensions)
	switch observation.Source {
	case domain.RequestSourceSub2APIOps:
		if !onlyDimensionKeys(dimensions, "platform", "stream", "requestIdAvailable", "sourceContract", "initialLookbackTruncated") ||
			!dimensionString(dimensions, "platform", 80, "") ||
			!dimensionBool(dimensions, "stream", nil) ||
			!dimensionBool(dimensions, "requestIdAvailable", boolPointer(observation.RequestFingerprint != "")) ||
			!dimensionExactString(dimensions, "sourceContract", "sub2api_ops_requests_v1") ||
			!optionalDimensionBool(dimensions, "initialLookbackTruncated") ||
			observation.Channel != "" || observation.UpstreamFingerprint != "" || observation.TTFTMS != nil ||
			observation.InputTokens != 0 || observation.OutputTokens != 0 ||
			!validPositiveDecimal(observation.Account) || !validPositiveDecimal(observation.Group) {
			return conflict("validate Sub2API request observation")
		}
	case domain.RequestSourceNewAPILogs:
		if !onlyDimensionKeys(dimensions, "stream", "requestIdAvailable", "upstreamRequestIdAvailable", "sourceContract") ||
			!dimensionBool(dimensions, "stream", nil) ||
			!dimensionBool(dimensions, "requestIdAvailable", boolPointer(observation.RequestFingerprint != "")) ||
			!dimensionBool(dimensions, "upstreamRequestIdAvailable", boolPointer(observation.UpstreamFingerprint != "")) ||
			!dimensionExactString(dimensions, "sourceContract", "newapi_log_v1") ||
			observation.Account != "" || !validPositiveDecimal(observation.Channel) {
			return conflict("validate NewAPI request observation")
		}
	case domain.RequestSourceCPALogs:
		if !onlyDimensionKeys(dimensions, "safeSummary", "rawLogStored", "pathStored", "modelAvailable", "channelAvailable", "timestampTimezone", "sourceContract") ||
			!dimensionBool(dimensions, "safeSummary", boolPointer(true)) ||
			!dimensionBool(dimensions, "rawLogStored", boolPointer(false)) ||
			!dimensionBool(dimensions, "pathStored", boolPointer(false)) ||
			!dimensionBool(dimensions, "modelAvailable", boolPointer(false)) ||
			!dimensionBool(dimensions, "channelAvailable", boolPointer(false)) ||
			!dimensionExactString(dimensions, "timestampTimezone", "relayctl_local") ||
			!dimensionExactString(dimensions, "sourceContract", "cliproxyapi_gin_summary_v1") ||
			observation.Model != "" || observation.Channel != "" || observation.Account != "" || observation.Group != "" ||
			observation.ErrorCode != "" || observation.RequestFingerprint == "" || observation.UpstreamFingerprint != "" ||
			observation.TTFTMS != nil || observation.InputTokens != 0 || observation.OutputTokens != 0 {
			return conflict("validate CLIProxyAPI request observation")
		}
	default:
		return conflict("validate request observation source contract")
	}
	return nil
}

func onlyDimensionKeys(dimensions map[string]any, allowed ...string) bool {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = struct{}{}
	}
	for key := range dimensions {
		if _, ok := allowedSet[key]; !ok {
			return false
		}
	}
	return true
}

func dimensionString(dimensions map[string]any, key string, limit int, exact string) bool {
	value, ok := dimensions[key].(string)
	return ok && validStoredText(value, limit) && (exact == "" || value == exact)
}

func dimensionExactString(dimensions map[string]any, key, exact string) bool {
	return dimensionString(dimensions, key, utf8.RuneCountInString(exact), exact)
}

func dimensionBool(dimensions map[string]any, key string, expected *bool) bool {
	value, ok := dimensions[key].(bool)
	return ok && (expected == nil || value == *expected)
}

func optionalDimensionBool(dimensions map[string]any, key string) bool {
	value, exists := dimensions[key]
	if !exists {
		return true
	}
	_, ok := value.(bool)
	return ok
}

func boolPointer(value bool) *bool { return &value }

func validStoredText(value string, limit int) bool {
	if utf8.RuneCountInString(value) > limit {
		return false
	}
	for _, current := range value {
		if unicode.IsControl(current) {
			return false
		}
	}
	return true
}

func validStoredEnum(value string, limit int) bool {
	if value == "" {
		return true
	}
	if utf8.RuneCountInString(value) > limit || value != strings.ToLower(strings.TrimSpace(value)) {
		return false
	}
	for _, current := range value {
		if !((current >= 'a' && current <= 'z') || (current >= '0' && current <= '9') || current == '_' || current == '-' || current == '.' || current == ':') {
			return false
		}
	}
	return true
}

func validCurrencyCode(value string, limit int) bool {
	if value == "" {
		return true
	}
	if utf8.RuneCountInString(value) > limit || value != strings.ToUpper(strings.TrimSpace(value)) {
		return false
	}
	for _, current := range value {
		if !((current >= 'A' && current <= 'Z') || (current >= '0' && current <= '9') || current == '_' || current == '-' || current == '.' || current == ':') {
			return false
		}
	}
	return true
}

func validPositiveDecimal(value string) bool {
	if value == "" {
		return true
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	return err == nil && parsed > 0 && strconv.FormatInt(parsed, 10) == value
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}
