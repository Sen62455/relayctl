package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	cpampCollectorResourceKind      = "collector"
	cpampMaxTimelinePoints          = 10_000
	cpampDashboardTopModels         = 5
	cpampDashboardRecentFailures    = 1
	cpampMaxDashboardTimelinePoints = 1_000
	cpampMaxDashboardChannelRows    = 100
)

type cpampStatusPayload struct {
	Events      json.RawMessage    `json:"events"`
	DeadLetters json.RawMessage    `json:"deadLetters"`
	Collector   cpampCollectorInfo `json:"collector"`
}

type cpampCollectorInfo struct {
	State          json.RawMessage `json:"collector"`
	Upstream       json.RawMessage `json:"upstream"`
	Mode           json.RawMessage `json:"mode"`
	Transport      json.RawMessage `json:"transport"`
	LastConsumedAt json.RawMessage `json:"lastConsumedAt"`
	LastInsertedAt json.RawMessage `json:"lastInsertedAt"`
	TotalInserted  json.RawMessage `json:"totalInserted"`
	TotalSkipped   json.RawMessage `json:"totalSkipped"`
	DeadLetters    json.RawMessage `json:"deadLetters"`
	LastError      json.RawMessage `json:"lastError"`
}

type cpampAnalyticsRequest struct {
	FromMS   int64                  `json:"from_ms"`
	ToMS     int64                  `json:"to_ms"`
	TimeZone string                 `json:"time_zone"`
	Filters  cpampAnalyticsFilters  `json:"filters"`
	Include  cpampAnalyticsIncludes `json:"include"`
}

type cpampAnalyticsFilters struct {
	IncludeFailed bool `json:"include_failed"`
}

type cpampAnalyticsIncludes struct {
	Timeline    bool   `json:"timeline"`
	Granularity string `json:"granularity"`
}

type cpampAnalyticsResponse struct {
	Timeline []cpampTimelinePoint `json:"timeline"`
}

// RawMessage fields distinguish an unavailable metric from a reported zero.
type cpampTimelinePoint struct {
	BucketMS            json.RawMessage `json:"bucket_ms"`
	Calls               json.RawMessage `json:"calls"`
	Success             json.RawMessage `json:"success"`
	Failure             json.RawMessage `json:"failure"`
	Tokens              json.RawMessage `json:"tokens"`
	InputTokens         json.RawMessage `json:"input_tokens"`
	OutputTokens        json.RawMessage `json:"output_tokens"`
	CachedTokens        json.RawMessage `json:"cached_tokens"`
	CacheReadTokens     json.RawMessage `json:"cache_read_tokens"`
	CacheCreationTokens json.RawMessage `json:"cache_creation_tokens"`
	ReasoningTokens     json.RawMessage `json:"reasoning_tokens"`
	TotalTokens         json.RawMessage `json:"total_tokens"`
	Cost                json.RawMessage `json:"cost"`
}

type cpampDashboardSummaryPayload struct {
	Today         json.RawMessage `json:"today"`
	Rolling30M    json.RawMessage `json:"rolling_30m"`
	TopModels     json.RawMessage `json:"top_models_today"`
	Traffic       json.RawMessage `json:"traffic_timeline"`
	RequestHealth json.RawMessage `json:"today_request_health_timeline"`
	ChannelHealth json.RawMessage `json:"channel_health"`
}

type cpampDashboardTotals struct {
	Calls   json.RawMessage `json:"total_calls"`
	Success json.RawMessage `json:"success_calls"`
	Failure json.RawMessage `json:"failure_calls"`
	Tokens  json.RawMessage `json:"total_tokens"`
	Cost    json.RawMessage `json:"total_cost"`
}

type cpampDashboardRequestHealth struct {
	Points json.RawMessage `json:"points"`
}

type cpampDashboardChannelHealth struct {
	Calls    json.RawMessage `json:"calls"`
	Failures json.RawMessage `json:"failures"`
	Tokens   json.RawMessage `json:"tokens"`
	Cost     json.RawMessage `json:"cost"`
}

func (CPAMP) CollectResources(
	ctx context.Context,
	target Target,
	credential Credential,
	_ string,
) (domain.ResourceCollection, error) {
	key, err := requiredCredential(credential, "admin_key", "CPAMP admin key")
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	headers := managementHeaders(key)
	response, err := client.getSensitiveResponse(ctx, "/status", headers)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	defer clear(response.Body)

	collectedAt := time.Now().UTC()
	if response.StatusCode == http.StatusNotModified {
		return domain.ResourceCollection{}, errors.New("CPAMP status unexpectedly returned not modified")
	}

	var payload cpampStatusPayload
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return domain.ResourceCollection{}, errors.New("decode CPAMP status response")
	}
	resource, err := cpampCollectorResource(payload, collectedAt)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	summaryAttributes, summarySupported, err := cpampDashboardSummary(
		ctx, client, managementHeaders(key), collectedAt,
	)
	if err != nil {
		return domain.ResourceCollection{}, err
	}
	if summarySupported {
		for name, value := range summaryAttributes {
			resource.Attributes[name] = value
		}
	}
	return domain.ResourceCollection{
		Kind:        cpampCollectorResourceKind,
		Resources:   []domain.ExternalResource{resource},
		CollectedAt: collectedAt,
	}, nil
}

func cpampDashboardSummary(
	ctx context.Context,
	client *remoteClient,
	headers map[string]string,
	now time.Time,
) (map[string]any, bool, error) {
	now = now.UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	query := url.Values{}
	query.Set("today_start_ms", fmt.Sprintf("%d", todayStart.UnixMilli()))
	query.Set("now_ms", fmt.Sprintf("%d", now.UnixMilli()))
	query.Set("top_models", fmt.Sprintf("%d", cpampDashboardTopModels))
	query.Set("recent_failures", fmt.Sprintf("%d", cpampDashboardRecentFailures))
	response, err := client.getSensitiveResponse(
		ctx,
		"/v0/management/dashboard/summary?"+query.Encode(),
		headers,
	)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
			return map[string]any{}, false, nil
		}
		return nil, false, err
	}
	defer clear(response.Body)
	if response.StatusCode == http.StatusNotModified {
		return nil, false, errors.New("CPAMP dashboard summary unexpectedly returned not modified")
	}
	attributes, err := cpampDashboardSummaryAttributes(response.Body)
	if err != nil {
		return nil, false, err
	}
	return attributes, true, nil
}

func cpampDashboardSummaryAttributes(body []byte) (map[string]any, error) {
	var payload cpampDashboardSummaryPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("decode CPAMP dashboard summary response")
	}
	defer clear(payload.Today)
	defer clear(payload.Rolling30M)
	defer clear(payload.TopModels)
	defer clear(payload.Traffic)
	defer clear(payload.RequestHealth)
	defer clear(payload.ChannelHealth)

	attributes := map[string]any{}
	if err := cpampDashboardTotalsAttributes(payload.Today, "today", "today", attributes, true); err != nil {
		return nil, err
	}
	if err := cpampDashboardTotalsAttributes(payload.Rolling30M, "rolling 30 minute", "rolling30m", attributes, false); err != nil {
		return nil, err
	}
	topModels, err := cpampDashboardObjectCount(payload.TopModels, "top models", cpampDashboardTopModels, true)
	if err != nil {
		return nil, err
	}
	attributes["topModelCount"] = int64(topModels)

	if count, reported, err := cpampDashboardOptionalObjectCount(payload.Traffic, "traffic timeline", cpampMaxDashboardTimelinePoints); err != nil {
		return nil, err
	} else if reported {
		attributes["trafficTimelinePointCount"] = int64(count)
	}
	if count, reported, err := cpampDashboardRequestHealthPointCount(payload.RequestHealth); err != nil {
		return nil, err
	} else if reported {
		attributes["requestHealthTimelinePointCount"] = int64(count)
	}
	if err := cpampDashboardChannelHealthAttributes(payload.ChannelHealth, attributes); err != nil {
		return nil, err
	}
	return attributes, nil
}

func cpampDashboardTotalsAttributes(
	raw json.RawMessage,
	label string,
	prefix string,
	attributes map[string]any,
	requireOutcomeMetrics bool,
) error {
	var totals cpampDashboardTotals
	if err := cpampDashboardRequiredObject(raw, label, &totals); err != nil {
		return err
	}
	calls, callsReported, err := cpampOptionalCounter(totals.Calls, label+" calls")
	if err != nil || !callsReported {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s calls", label)
	}
	tokens, tokensReported, err := cpampOptionalCounter(totals.Tokens, label+" tokens")
	if err != nil || !tokensReported {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s tokens", label)
	}
	attributes[prefix+"Calls"] = calls
	attributes[prefix+"Tokens"] = tokens

	success, successReported, err := cpampOptionalCounter(totals.Success, label+" success")
	if err != nil || (requireOutcomeMetrics && !successReported) {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s success", label)
	}
	failure, failureReported, err := cpampOptionalCounter(totals.Failure, label+" failure")
	if err != nil || (requireOutcomeMetrics && !failureReported) {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s failure", label)
	}
	if successReported {
		attributes[prefix+"Success"] = success
	}
	if failureReported {
		attributes[prefix+"Failure"] = failure
	}
	if successReported && failureReported && (success > math.MaxInt64-failure || success+failure > calls) {
		return fmt.Errorf("CPAMP dashboard summary response contained inconsistent %s counters", label)
	}

	cost, costReported, err := cpampDashboardOptionalCostMicrounits(totals.Cost, label+" cost")
	if err != nil || (requireOutcomeMetrics && !costReported) {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s cost", label)
	}
	if costReported {
		attributes[prefix+"CostMicrounits"] = cost
	}
	return nil
}

func cpampDashboardRequiredObject(raw json.RawMessage, label string, target any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s", label)
	}
	if err := json.Unmarshal(trimmed, target); err != nil {
		return fmt.Errorf("CPAMP dashboard summary response contained invalid %s", label)
	}
	return nil
}

func cpampDashboardObjectCount(raw json.RawMessage, label string, maximum int, required bool) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if required {
			return 0, fmt.Errorf("CPAMP dashboard summary response omitted %s", label)
		}
		return 0, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("CPAMP dashboard summary response contained invalid %s", label)
	}
	var values []struct{}
	if err := json.Unmarshal(trimmed, &values); err != nil || len(values) > maximum {
		return 0, fmt.Errorf("CPAMP dashboard summary response contained invalid %s", label)
	}
	return len(values), nil
}

func cpampDashboardOptionalObjectCount(raw json.RawMessage, label string, maximum int) (int, bool, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, false, nil
	}
	count, err := cpampDashboardObjectCount(raw, label, maximum, false)
	return count, true, err
}

func cpampDashboardRequestHealthPointCount(raw json.RawMessage) (int, bool, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, false, nil
	}
	var health cpampDashboardRequestHealth
	if err := cpampDashboardRequiredObject(raw, "request health timeline", &health); err != nil {
		return 0, false, err
	}
	defer clear(health.Points)
	count, err := cpampDashboardObjectCount(health.Points, "request health timeline points", cpampMaxDashboardTimelinePoints, true)
	return count, true, err
}

func cpampDashboardChannelHealthAttributes(raw json.RawMessage, attributes map[string]any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var rows []cpampDashboardChannelHealth
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) > cpampMaxDashboardChannelRows {
		return errors.New("CPAMP dashboard summary response contained invalid channel health")
	}
	var calls, failures, tokens, cost int64
	for _, row := range rows {
		rowCalls, reported, err := cpampOptionalCounter(row.Calls, "channel health calls")
		if err != nil || !reported {
			return errors.New("CPAMP dashboard summary response contained invalid channel health calls")
		}
		rowFailures, reported, err := cpampOptionalCounter(row.Failures, "channel health failures")
		if err != nil || !reported || rowFailures > rowCalls {
			return errors.New("CPAMP dashboard summary response contained invalid channel health failures")
		}
		rowTokens, reported, err := cpampOptionalCounter(row.Tokens, "channel health tokens")
		if err != nil || !reported {
			return errors.New("CPAMP dashboard summary response contained invalid channel health tokens")
		}
		rowCost, reported, err := cpampDashboardOptionalCostMicrounits(row.Cost, "channel health cost")
		if err != nil || !reported {
			return errors.New("CPAMP dashboard summary response contained invalid channel health cost")
		}
		if calls > math.MaxInt64-rowCalls || failures > math.MaxInt64-rowFailures || tokens > math.MaxInt64-rowTokens || cost > math.MaxInt64-rowCost {
			return errors.New("CPAMP dashboard summary response channel health totals overflowed")
		}
		calls += rowCalls
		failures += rowFailures
		tokens += rowTokens
		cost += rowCost
	}
	attributes["channelHealthCount"] = int64(len(rows))
	attributes["channelHealthCalls"] = calls
	attributes["channelHealthSuccess"] = calls - failures
	attributes["channelHealthFailure"] = failures
	attributes["channelHealthTokens"] = tokens
	attributes["channelHealthCostMicrounits"] = cost
	return nil
}

func cpampDashboardOptionalCostMicrounits(raw json.RawMessage, field string) (int64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, false, fmt.Errorf("invalid %s", field)
	}
	var value float64
	if err := json.Unmarshal(trimmed, &value); err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false, fmt.Errorf("invalid %s", field)
	}
	microunits := math.Round(value * 1_000_000)
	if math.IsNaN(microunits) || math.IsInf(microunits, 0) || microunits < 0 || microunits >= float64(math.MaxInt64) {
		return 0, false, fmt.Errorf("invalid %s", field)
	}
	return int64(microunits), true, nil
}

func (CPAMP) CollectUsage(
	ctx context.Context,
	target Target,
	credential Credential,
	from time.Time,
	to time.Time,
	previousETag string,
) (domain.UsageCollection, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return domain.UsageCollection{}, errors.New("CPAMP usage range is invalid")
	}
	from = from.UTC()
	to = to.UTC()
	fromMS := from.UnixMilli()
	toMS := to.UnixMilli()
	if fromMS <= 0 || toMS <= 0 || fromMS >= toMS {
		return domain.UsageCollection{}, errors.New("CPAMP usage range is invalid")
	}
	key, err := requiredCredential(credential, "admin_key", "CPAMP admin key")
	if err != nil {
		return domain.UsageCollection{}, err
	}
	client, err := newRemoteClient(target)
	if err != nil {
		return domain.UsageCollection{}, err
	}
	headers := managementHeaders(key)
	if strings.TrimSpace(previousETag) != "" {
		headers["If-None-Match"] = previousETag
	}
	request := cpampAnalyticsRequest{
		FromMS:   fromMS,
		ToMS:     toMS,
		TimeZone: "UTC",
		Filters:  cpampAnalyticsFilters{IncludeFailed: true},
		Include: cpampAnalyticsIncludes{
			Timeline:    true,
			Granularity: "day",
		},
	}
	response, err := cpampSensitiveJSONResponse(
		ctx,
		client,
		"/v0/management/monitoring/analytics",
		headers,
		request,
	)
	if err != nil {
		if IsStatus(err, http.StatusNotFound) || IsStatus(err, http.StatusMethodNotAllowed) {
			return domain.UsageCollection{}, errors.New("CPAMP analytics is unsupported by this instance")
		}
		return domain.UsageCollection{}, err
	}
	defer clear(response.Body)

	collectedAt := time.Now().UTC()
	if response.StatusCode == http.StatusNotModified {
		return domain.UsageCollection{
			CollectedAt: collectedAt,
			ETag:        previousETag,
			NotModified: true,
		}, nil
	}

	var payload cpampAnalyticsResponse
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return domain.UsageCollection{}, errors.New("decode CPAMP analytics response")
	}
	if len(payload.Timeline) > cpampMaxTimelinePoints {
		return domain.UsageCollection{}, errors.New("CPAMP analytics response contained too many timeline points")
	}
	buckets := make([]domain.UsageBucket, 0, len(payload.Timeline))
	seenDays := make(map[string]struct{}, len(payload.Timeline))
	for _, point := range payload.Timeline {
		bucket, err := cpampUsageBucket(point, from, to, collectedAt)
		if err != nil {
			return domain.UsageCollection{}, err
		}
		if _, exists := seenDays[bucket.SourceKey]; exists {
			return domain.UsageCollection{}, errors.New("CPAMP analytics response contained a duplicate daily bucket")
		}
		seenDays[bucket.SourceKey] = struct{}{}
		buckets = append(buckets, bucket)
	}
	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].BucketStart.Before(buckets[j].BucketStart)
	})
	return domain.UsageCollection{
		Buckets: buckets,
		SnapshotRanges: []domain.UsageSnapshotRange{{
			SourceStream: domain.CollectionStreamUsage,
			From:         from,
			To:           to,
		}},
		CollectedAt: collectedAt,
		ETag:        strings.TrimSpace(response.Header.Get("ETag")),
	}, nil
}

func cpampCollectorResource(payload cpampStatusPayload, collectedAt time.Time) (domain.ExternalResource, error) {
	state, _, err := cpampOptionalText(payload.Collector.State, "collector state", 64)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if state == "" {
		state = "unknown"
	}
	mode, _, err := cpampOptionalText(payload.Collector.Mode, "collector mode", 64)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	transport, _, err := cpampOptionalText(payload.Collector.Transport, "collector transport", 64)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	upstream, upstreamReported, err := cpampOptionalText(payload.Collector.Upstream, "collector upstream", 4096)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	lastError, lastErrorReported, err := cpampOptionalText(payload.Collector.LastError, "collector last error", 4096)
	if err != nil {
		return domain.ExternalResource{}, err
	}
	errorPresent := lastErrorReported && strings.TrimSpace(lastError) != ""
	attributes := map[string]any{
		"collectorState": state,
		"errorPresent":   errorPresent,
	}
	if upstreamReported {
		attributes["upstreamConfigured"] = strings.TrimSpace(upstream) != ""
	}
	if value := strings.ToLower(strings.TrimSpace(mode)); value != "" {
		attributes["mode"] = value
	}
	if value := strings.ToLower(strings.TrimSpace(transport)); value != "" {
		attributes["transport"] = value
	}

	if err := cpampSetCounterAttribute(attributes, "events", payload.Events, "events"); err != nil {
		return domain.ExternalResource{}, err
	}
	topDeadLetters, topDeadLettersReported, err := cpampOptionalCounter(payload.DeadLetters, "dead letters")
	if err != nil {
		return domain.ExternalResource{}, err
	}
	collectorDeadLetters, collectorDeadLettersReported, err := cpampOptionalCounter(payload.Collector.DeadLetters, "collector dead letters")
	if err != nil {
		return domain.ExternalResource{}, err
	}
	if topDeadLettersReported {
		attributes["deadLetters"] = topDeadLetters
	} else if collectorDeadLettersReported {
		attributes["deadLetters"] = collectorDeadLetters
	}
	if err := cpampSetCounterAttribute(attributes, "totalInserted", payload.Collector.TotalInserted, "total inserted"); err != nil {
		return domain.ExternalResource{}, err
	}
	if err := cpampSetCounterAttribute(attributes, "totalSkipped", payload.Collector.TotalSkipped, "total skipped"); err != nil {
		return domain.ExternalResource{}, err
	}
	if err := cpampSetMillisAttribute(attributes, "lastConsumedAt", payload.Collector.LastConsumedAt, "last consumed timestamp"); err != nil {
		return domain.ExternalResource{}, err
	}
	if err := cpampSetMillisAttribute(attributes, "lastInsertedAt", payload.Collector.LastInsertedAt, "last inserted timestamp"); err != nil {
		return domain.ExternalResource{}, err
	}

	return domain.ExternalResource{
		Kind:        cpampCollectorResourceKind,
		ExternalID:  cpampCollectorResourceKind,
		DisplayName: "CPAMP Collector",
		Status:      cpampCollectorStatus(state, errorPresent),
		Attributes:  attributes,
		LastSeenAt:  collectedAt,
	}, nil
}

func cpampUsageBucket(
	point cpampTimelinePoint,
	from time.Time,
	to time.Time,
	collectedAt time.Time,
) (domain.UsageBucket, error) {
	bucketMS, bucketReported, err := cpampOptionalCounter(point.BucketMS, "bucket timestamp")
	if err != nil || !bucketReported || bucketMS == 0 {
		return domain.UsageBucket{}, errors.New("CPAMP analytics response contained an invalid bucket timestamp")
	}
	naturalStart := time.UnixMilli(bucketMS).UTC()
	alignedStart := time.Date(naturalStart.Year(), naturalStart.Month(), naturalStart.Day(), 0, 0, 0, 0, time.UTC)
	if naturalStart.Year() < 1 || naturalStart.Year() > 9999 || !naturalStart.Equal(alignedStart) {
		return domain.UsageBucket{}, errors.New("CPAMP analytics response contained an invalid daily bucket")
	}
	naturalEnd := naturalStart.AddDate(0, 0, 1)
	if !naturalEnd.After(from) || !naturalStart.Before(to) {
		return domain.UsageBucket{}, errors.New("CPAMP analytics response contained a bucket outside the requested range")
	}
	bucketStart := naturalStart
	if bucketStart.Before(from) {
		bucketStart = from
	}
	bucketEnd := naturalEnd
	if bucketEnd.After(to) {
		bucketEnd = to
	}

	bucket := domain.UsageBucket{
		MeasurementLayer:  domain.MeasurementUpstream,
		SourceStream:      domain.CollectionStreamUsage,
		SourceKey:         naturalStart.Format("2006-01-02"),
		BucketStart:       bucketStart,
		BucketEnd:         bucketEnd,
		SourceNativeUnits: map[string]any{},
		AvailableMetrics:  []string{},
		QualityFlags:      map[string]any{},
		Dimensions: map[string]any{
			"granularity": "day",
			"provider":    "cpamp",
		},
	}

	calls, callsReported, err := cpampOptionalCounter(point.Calls, "calls")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if callsReported {
		bucket.Requests = calls
		bucket.Attempts = calls
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "requests", "attempts")
	} else {
		bucket.QualityFlags["requestsUnavailable"] = true
	}
	success, successReported, err := cpampOptionalCounter(point.Success, "success")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if successReported {
		bucket.Successes = success
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "successes")
	} else {
		bucket.QualityFlags["successesUnavailable"] = true
	}
	failure, failureReported, err := cpampOptionalCounter(point.Failure, "failure")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if failureReported {
		bucket.Errors = failure
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "errors")
	} else {
		bucket.QualityFlags["errorsUnavailable"] = true
	}
	if successReported && failureReported {
		if success > math.MaxInt64-failure || (callsReported && success+failure > calls) {
			return domain.UsageBucket{}, errors.New("CPAMP analytics response contained inconsistent request counters")
		}
	}

	input, inputReported, err := cpampOptionalCounter(point.InputTokens, "input tokens")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if inputReported {
		bucket.InputTokens = input
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "input_tokens")
	}
	output, outputReported, err := cpampOptionalCounter(point.OutputTokens, "output tokens")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if outputReported {
		bucket.OutputTokens = output
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "output_tokens")
	}
	cached, cachedReported, err := cpampOptionalCounter(point.CachedTokens, "cached tokens")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if cachedReported {
		bucket.CachedTokens = cached
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "cached_tokens")
	}
	if !inputReported || !outputReported || !cachedReported {
		bucket.QualityFlags["tokenBreakdownUnavailable"] = true
	}

	total, totalReported, err := cpampOptionalCounter(point.TotalTokens, "total tokens")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	legacyTokens, legacyReported, err := cpampOptionalCounter(point.Tokens, "legacy tokens")
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if !totalReported && legacyReported {
		total = legacyTokens
		totalReported = true
		bucket.QualityFlags["legacyTokensField"] = true
	}
	if totalReported {
		bucket.TotalTokens = total
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "total_tokens")
	} else {
		bucket.QualityFlags["totalTokensUnavailable"] = true
	}

	if err := cpampSetNativeCounter(bucket.SourceNativeUnits, "cacheReadTokens", point.CacheReadTokens, "cache read tokens"); err != nil {
		return domain.UsageBucket{}, err
	}
	if err := cpampSetNativeCounter(bucket.SourceNativeUnits, "cacheCreationTokens", point.CacheCreationTokens, "cache creation tokens"); err != nil {
		return domain.UsageBucket{}, err
	}
	if err := cpampSetNativeCounter(bucket.SourceNativeUnits, "reasoningTokens", point.ReasoningTokens, "reasoning tokens"); err != nil {
		return domain.UsageBucket{}, err
	}

	costMicrounits, costReported, err := cpampOptionalCostMicrounits(point.Cost)
	if err != nil {
		return domain.UsageBucket{}, err
	}
	if costReported {
		bucket.CostMicrounits = costMicrounits
		bucket.Currency = "USD"
		bucket.AvailableMetrics = append(bucket.AvailableMetrics, "cost_microunits")
		bucket.QualityFlags["estimatedCost"] = true
	} else {
		bucket.QualityFlags["costUnavailable"] = true
	}
	if naturalStart.Before(from) || naturalEnd.After(to) || naturalEnd.After(collectedAt) {
		bucket.QualityFlags["partialBucket"] = true
	}
	return bucket, nil
}

func cpampSensitiveJSONResponse(
	ctx context.Context,
	client *remoteClient,
	path string,
	headers map[string]string,
	payload any,
) (remoteResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return remoteResponse{}, fmt.Errorf("encode CPAMP management API request: %w", err)
	}
	defer clear(body)
	return client.requestResponseWithPayload(ctx, http.MethodPost, path, headers, body, false)
}

func cpampOptionalCounter(raw json.RawMessage, field string) (int64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, false, fmt.Errorf("CPAMP response contained an invalid %s", field)
	}
	var value int64
	if err := json.Unmarshal(trimmed, &value); err != nil || value < 0 {
		return 0, false, fmt.Errorf("CPAMP response contained an invalid %s", field)
	}
	return value, true, nil
}

func cpampOptionalText(raw json.RawMessage, field string, maxRunes int) (string, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return "", false, fmt.Errorf("CPAMP status response contained an invalid %s", field)
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false, fmt.Errorf("CPAMP status response contained an invalid %s", field)
	}
	count := 0
	for _, current := range value {
		if unicode.IsControl(current) {
			return "", false, fmt.Errorf("CPAMP status response contained an invalid %s", field)
		}
		count++
		if count > maxRunes {
			return "", false, fmt.Errorf("CPAMP status response contained an oversized %s", field)
		}
	}
	return value, true, nil
}

func cpampOptionalCostMicrounits(raw json.RawMessage) (int64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, false, errors.New("CPAMP analytics response contained an invalid cost")
	}
	var value float64
	if err := json.Unmarshal(trimmed, &value); err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false, errors.New("CPAMP analytics response contained an invalid cost")
	}
	microunits := math.Round(value * 1_000_000)
	if math.IsNaN(microunits) || math.IsInf(microunits, 0) || microunits < 0 || microunits >= float64(math.MaxInt64) {
		return 0, false, errors.New("CPAMP analytics response contained an invalid cost")
	}
	return int64(microunits), true, nil
}

func cpampSetCounterAttribute(attributes map[string]any, key string, raw json.RawMessage, field string) error {
	value, reported, err := cpampOptionalCounter(raw, field)
	if err != nil {
		return err
	}
	if reported {
		attributes[key] = value
	}
	return nil
}

func cpampSetMillisAttribute(attributes map[string]any, key string, raw json.RawMessage, field string) error {
	value, reported, err := cpampOptionalCounter(raw, field)
	if err != nil {
		return err
	}
	if !reported || value == 0 {
		return nil
	}
	timestamp := time.UnixMilli(value).UTC()
	if timestamp.Year() < 1 || timestamp.Year() > 9999 {
		return fmt.Errorf("CPAMP status response contained an invalid %s", field)
	}
	attributes[key] = timestamp
	return nil
}

func cpampSetNativeCounter(target map[string]any, key string, raw json.RawMessage, field string) error {
	value, reported, err := cpampOptionalCounter(raw, field)
	if err != nil {
		return err
	}
	if reported {
		target[key] = value
	}
	return nil
}

func cpampCollectorStatus(state string, errorPresent bool) string {
	if errorPresent {
		return "failed"
	}
	switch state {
	case "running":
		return "healthy"
	case "starting":
		return "degraded"
	case "stopped":
		return "down"
	case "error", "failed":
		return "failed"
	default:
		return "unknown"
	}
}
