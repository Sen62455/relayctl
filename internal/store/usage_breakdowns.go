package store

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"

	"github.com/Sen62455/relayctl/internal/domain"
)

var newAPIUsageBreakdownMetrics = []string{"requests", "total_tokens", "cost_microunits"}
var cpaUsageBreakdownMetrics = []string{"attempts", "successes", "errors"}

func finalizeUsageBreakdown(report *domain.UsageBreakdownReport, filter domain.UsageBreakdownFilter) {
	report.CurrentTotal = domain.UsageMetricSet{}
	report.PreviousTotal = domain.UsageMetricSet{}
	report.TotalItems = len(report.Items)
	for index := range report.Items {
		item := &report.Items[index]
		addUsageBreakdownTotals(&report.CurrentTotal, item.Current)
		addUsageBreakdownTotals(&report.PreviousTotal, item.Previous)
		item.Key = usageBreakdownItemKey(filter.Dimension, item.InstanceID, item.DimensionValue)
		item.Label = usageBreakdownLabel(filter.Dimension, item.DimensionValue, item.Label)
		allowed := make([]string, 0, len(item.AvailableMetrics))
		for _, metric := range item.AvailableMetrics {
			if isSafeUsageBreakdownMetric(filter.Dimension, metric) {
				allowed = append(allowed, metric)
			}
		}
		item.AvailableMetrics = uniqueSortedStrings(allowed)
	}
	sort.SliceStable(report.Items, func(i, j int) bool {
		left := usageBreakdownMetricValue(report.Items[i].Current, filter.Metric)
		right := usageBreakdownMetricValue(report.Items[j].Current, filter.Metric)
		if left != right {
			return left > right
		}
		if report.Items[i].Current.Requests != report.Items[j].Current.Requests {
			return report.Items[i].Current.Requests > report.Items[j].Current.Requests
		}
		if report.Items[i].Label != report.Items[j].Label {
			return report.Items[i].Label < report.Items[j].Label
		}
		return report.Items[i].InstanceID < report.Items[j].InstanceID
	})
	limit := filter.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if len(report.Items) > limit {
		report.Items = report.Items[:limit]
	}
	if report.Items == nil {
		report.Items = []domain.UsageBreakdownItem{}
	}
}

func addUsageBreakdownTotals(target *domain.UsageMetricSet, value domain.UsageMetricSet) {
	target.Requests += value.Requests
	target.Attempts += value.Attempts
	target.Successes += value.Successes
	target.Errors += value.Errors
	target.TotalTokens += value.TotalTokens
	target.CostMicrounits += value.CostMicrounits
}

func isSafeUsageBreakdownMetric(dimension, metric string) bool {
	for _, candidate := range usageBreakdownMetrics(dimension) {
		if metric == candidate {
			return true
		}
	}
	return false
}

func usageBreakdownMetricValue(values domain.UsageMetricSet, metric string) int64 {
	switch metric {
	case "attempts":
		return values.Attempts
	case "successes":
		return values.Successes
	case "errors":
		return values.Errors
	case "total_tokens":
		return values.TotalTokens
	case "cost_microunits":
		return values.CostMicrounits
	default:
		return values.Requests
	}
}

func usageBreakdownItemKey(dimension, instanceID, value string) string {
	digest := sha256.New()
	for index, part := range []string{"relayctl-usage-breakdown-v1", dimension, instanceID, value} {
		if index > 0 {
			_, _ = digest.Write([]byte{0})
		}
		_, _ = digest.Write([]byte(part))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func usageBreakdownLabel(dimension, value, preferred string) string {
	if preferred = strings.TrimSpace(preferred); preferred != "" {
		return preferred
	}
	if value = strings.TrimSpace(value); value != "" {
		if dimension == "channel" {
			return "Channel " + value
		}
		if dimension == "api_key" {
			return "Key " + value
		}
		return value
	}
	switch dimension {
	case "model":
		return "Unspecified model"
	case "group":
		return "Unspecified group"
	case "provider":
		return "Unknown provider"
	case "upstream_host":
		return "Unknown upstream host"
	case "api_key":
		return "Unknown key"
	default:
		return "Unknown channel"
	}
}

func usageBreakdownDimension(bucket domain.UsageBucket, dimension string) string {
	switch dimension {
	case "model":
		return strings.TrimSpace(bucket.Model)
	case "group":
		return stringMapValue(bucket.Dimensions, "group")
	case "provider":
		return stringMapValue(bucket.Dimensions, "provider")
	case "upstream_host":
		return stringMapValue(bucket.Dimensions, "upstreamHost")
	case "api_key":
		return stringMapValue(bucket.Dimensions, "apiKeyFingerprint")
	default:
		return stringMapValue(bucket.Dimensions, "channelExternalId")
	}
}

func hasUsageBreakdownDimension(dimension, value string) bool {
	value = strings.TrimSpace(value)
	switch dimension {
	case "channel":
		return value != "" && value != "0"
	case "model", "group":
		return value != ""
	default:
		return true
	}
}

func usageBreakdownMetrics(dimension string) []string {
	if isCPABreakdownDimension(dimension) {
		return cpaUsageBreakdownMetrics
	}
	return newAPIUsageBreakdownMetrics
}

func usageBreakdownSource(dimension string) string {
	if isCPABreakdownDimension(dimension) {
		return "cliproxyapi_api_key_usage"
	}
	return "usage_dimensions"
}

func usageBreakdownKind(dimension string) domain.PlatformKind {
	if isCPABreakdownDimension(dimension) {
		return domain.PlatformCLIProxyAPI
	}
	return domain.PlatformNewAPI
}

func isCPABreakdownDimension(dimension string) bool {
	return dimension == "provider" || dimension == "upstream_host" || dimension == "api_key"
}

func stringMapValue(values map[string]any, key string) string {
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}
