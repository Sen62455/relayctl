package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	reliabilityMaximumRange = 30 * 24 * time.Hour
	correlationMaximumGap   = 30 * time.Second
	maximumCorrelations     = 100
	maximumTimelineEvents   = 100
)

type UpdateSLOPolicyInput struct {
	Name               *string  `json:"name,omitempty"`
	TargetPercent      *float64 `json:"targetPercent,omitempty"`
	LatencyObjectiveMS *int64   `json:"latencyObjectiveMs,omitempty"`
	WindowDays         *int     `json:"windowDays,omitempty"`
}

type reliabilityInput struct {
	filter       domain.ReliabilityFilter
	generatedAt  time.Time
	policy       domain.SLOPolicy
	observations []domain.RequestObservation
	rollups      []domain.RequestRollupHourly
	instances    []domain.Instance
	streams      []domain.CollectionStreamStatus
	resources    []domain.ExternalResource
	usage        []domain.UsageBucket
	relations    []domain.TopologyRelation
}

func (s *Service) ReliabilityReport(ctx context.Context, filter domain.ReliabilityFilter) (domain.ReliabilityReport, error) {
	if filter.From.IsZero() || filter.To.IsZero() || !filter.From.Before(filter.To) {
		return domain.ReliabilityReport{}, errors.New("reliability range is invalid")
	}
	if filter.To.Sub(filter.From) > reliabilityMaximumRange {
		return domain.ReliabilityReport{}, errors.New("reliability range must not exceed 30 days")
	}
	policy, err := s.store.GetSLOPolicy(ctx)
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	sloFrom := filter.To.AddDate(0, 0, -policy.WindowDays)
	queryFrom := filter.From
	if sloFrom.Before(queryFrom) {
		queryFrom = sloFrom
	}
	observations, err := s.store.ListRequestObservations(ctx, domain.RequestObservationFilter{
		InstanceID: filter.InstanceID, From: queryFrom, To: filter.To,
	})
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	rollups, err := s.store.ListRequestRollups(ctx, domain.RequestObservationFilter{
		InstanceID: filter.InstanceID, From: queryFrom, To: filter.To,
	})
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	instances, err := s.store.ListInstances(ctx)
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	streams, err := s.store.ListCollectionStreams(ctx, domain.CollectionStreamFilter{
		InstanceID: filter.InstanceID, Stream: domain.CollectionStreamRequests,
	})
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	resourcePage, err := s.store.ListResources(ctx, domain.ResourceFilter{
		InstanceID: filter.InstanceID, IncludeDeleted: false, Limit: 5000,
	})
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	usage, err := s.store.ListUsageBuckets(ctx, domain.UsageFilter{
		InstanceID: filter.InstanceID, From: filter.To.AddDate(0, 0, -7), To: filter.To,
	})
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	relations, err := s.store.ListTopologyRelations(ctx)
	if err != nil {
		return domain.ReliabilityReport{}, err
	}
	return buildReliabilityReport(reliabilityInput{
		filter: filter, generatedAt: s.now(), policy: policy, observations: observations, rollups: rollups,
		instances: instances, streams: streams, resources: resourcePage.Items, usage: usage, relations: relations,
	}), nil
}

func (s *Service) GetSLOPolicy(ctx context.Context) (domain.SLOPolicy, error) {
	return s.store.GetSLOPolicy(ctx)
}

func (s *Service) UpdateSLOPolicy(ctx context.Context, input UpdateSLOPolicyInput) (domain.SLOPolicy, error) {
	policy, err := s.store.GetSLOPolicy(ctx)
	if err != nil {
		return domain.SLOPolicy{}, err
	}
	if input.Name != nil {
		policy.Name = strings.TrimSpace(*input.Name)
	}
	if input.TargetPercent != nil {
		policy.TargetPercent = *input.TargetPercent
	}
	if input.LatencyObjectiveMS != nil {
		policy.LatencyObjectiveMS = *input.LatencyObjectiveMS
	}
	if input.WindowDays != nil {
		policy.WindowDays = *input.WindowDays
	}
	if policy.Name == "" || len([]rune(policy.Name)) > 120 {
		return domain.SLOPolicy{}, errors.New("SLO name must contain 1 to 120 characters")
	}
	if math.IsNaN(policy.TargetPercent) || math.IsInf(policy.TargetPercent, 0) || policy.TargetPercent < 90 || policy.TargetPercent >= 100 {
		return domain.SLOPolicy{}, errors.New("SLO target percent must be at least 90 and less than 100")
	}
	if policy.LatencyObjectiveMS < 50 || policy.LatencyObjectiveMS > 600000 {
		return domain.SLOPolicy{}, errors.New("SLO latency objective must be between 50 and 600000 milliseconds")
	}
	if policy.WindowDays < 1 || policy.WindowDays > 30 {
		return domain.SLOPolicy{}, errors.New("SLO window must be between 1 and 30 days")
	}
	policy.UpdatedAt = s.now()
	return s.store.UpdateSLOPolicy(ctx, policy)
}

func buildReliabilityReport(input reliabilityInput) domain.ReliabilityReport {
	reportObservations := observationsBetween(input.observations, input.filter.From, input.filter.To)
	reportRollups := rollupsBetween(input.rollups, input.filter.From, input.filter.To)
	primaryLayer := choosePrimaryLayerWithRollups(input.observations, input.rollups)
	primary := observationsForLayer(reportObservations, primaryLayer)
	primaryRollups := rollupsForLayer(reportRollups, primaryLayer)
	sloFrom := input.filter.To.AddDate(0, 0, -input.policy.WindowDays)
	sloObservations := observationsForLayer(observationsBetween(input.observations, sloFrom, input.filter.To), primaryLayer)
	sloRollups := rollupsForLayer(rollupsBetween(input.rollups, sloFrom, input.filter.To), primaryLayer)

	report := domain.ReliabilityReport{
		GeneratedAt: input.generatedAt, From: input.filter.From, To: input.filter.To, PrimaryLayer: primaryLayer,
		Metrics:           reliabilityMetricsWithRollups(primary, primaryRollups, input.filter.From, input.filter.To),
		SLO:               reliabilitySLOWithRollups(sloObservations, sloRollups, input.policy, sloFrom, input.filter.To),
		Points:            reliabilityPointsWithRollups(primary, primaryRollups, input.filter.From, input.filter.To),
		Errors:            reliabilityErrorsWithRollups(primary, primaryRollups),
		Sources:           reliabilitySourcesWithRollups(reportObservations, reportRollups, input.instances, input.streams, input.filter, input.generatedAt),
		Correlations:      correlateRequests(reportObservations, input.relations),
		Anomalies:         detectReliabilityAnomaliesWithRollups(primary, primaryRollups, input.filter.To, "", ""),
		CapacityForecasts: reliabilityCapacityForecasts(input.resources, input.instances, reportObservations, input.usage, input.filter.To),
		Notes:             []string{},
	}
	primaryByInstance := make(map[string][]domain.RequestObservation)
	primaryRollupsByInstance := make(map[string][]domain.RequestRollupHourly)
	instanceNames := make(map[string]string, len(input.instances))
	for _, instance := range input.instances {
		instanceNames[instance.ID] = instance.Name
	}
	for _, observation := range primary {
		primaryByInstance[observation.InstanceID] = append(primaryByInstance[observation.InstanceID], observation)
	}
	for _, rollup := range primaryRollups {
		primaryRollupsByInstance[rollup.InstanceID] = append(primaryRollupsByInstance[rollup.InstanceID], rollup)
	}
	primaryInstanceIDs := make(map[string]struct{}, len(primaryByInstance)+len(primaryRollupsByInstance))
	for instanceID := range primaryByInstance {
		primaryInstanceIDs[instanceID] = struct{}{}
	}
	for instanceID := range primaryRollupsByInstance {
		primaryInstanceIDs[instanceID] = struct{}{}
	}
	if len(primaryInstanceIDs) == 1 {
		for instanceID := range primaryInstanceIDs {
			report.Anomalies = detectReliabilityAnomaliesWithRollups(primaryByInstance[instanceID], primaryRollupsByInstance[instanceID], input.filter.To, instanceID, instanceNames[instanceID])
		}
	} else {
		for instanceID := range primaryInstanceIDs {
			report.Anomalies = append(report.Anomalies, detectReliabilityAnomaliesWithRollups(primaryByInstance[instanceID], primaryRollupsByInstance[instanceID], input.filter.To, instanceID, instanceNames[instanceID])...)
		}
	}
	sort.Slice(report.Anomalies, func(i, j int) bool {
		left, right := severityOrder(report.Anomalies[i].Severity), severityOrder(report.Anomalies[j].Severity)
		if left == right {
			return report.Anomalies[i].StartedAt.After(report.Anomalies[j].StartedAt)
		}
		return left < right
	})
	if primaryLayer == domain.MeasurementEdge {
		report.Notes = append(report.Notes, "整体指标与 SLO 以 NewAPI 边缘请求为主口径，避免跨层重复计数。")
	} else {
		report.Notes = append(report.Notes, "当前没有边缘请求观测，整体指标退化为上游观测汇总；多跳链路可能包含重复请求。")
	}
	report.Notes = append(report.Notes,
		"未知结果不计入成功率分母，缺失延迟不计入百分位。",
		"exact 以脱敏请求标识指纹匹配；high、medium、low 均为时间、模型、渠道与错误特征的估算关联。",
	)
	if len(reportRollups) > 0 {
		report.Notes = append(report.Notes, "超过原始保留窗口的指标来自完整小时汇总；计数不会与已汇总原始行重复，延迟百分位与延迟 SLO 为固定直方图估算。")
	}
	for _, observation := range reportObservations {
		if truncated, _ := observation.Dimensions["initialLookbackTruncated"].(bool); truncated {
			report.Notes = append(report.Notes, "Sub2API 初次回溯因请求量过大而自适应缩短窗口；后续增量采集不受影响。")
			break
		}
	}

	if len(input.resources) >= 5000 {
		report.Notes = append(report.Notes, "容量分析只读取前 5000 条资源，结果可能不完整。")
	}
	report.Timeline = reliabilityTimeline(report, input.streams, primary, input.filter.From, input.filter.To)
	return report
}

func observationsBetween(values []domain.RequestObservation, from, to time.Time) []domain.RequestObservation {
	result := make([]domain.RequestObservation, 0, len(values))
	for _, value := range values {
		if !value.OccurredAt.Before(from) && value.OccurredAt.Before(to) {
			result = append(result, value)
		}
	}
	return result
}

func rollupsBetween(values []domain.RequestRollupHourly, from, to time.Time) []domain.RequestRollupHourly {
	start := from.UTC().Truncate(time.Hour)
	if from.UTC().After(start) {
		start = start.Add(time.Hour)
	}
	result := make([]domain.RequestRollupHourly, 0, len(values))
	for _, value := range values {
		if !value.BucketStart.Before(start) && !value.BucketStart.Add(time.Hour).After(to) {
			result = append(result, value)
		}
	}
	return result
}

func choosePrimaryLayer(values []domain.RequestObservation) domain.MeasurementLayer {
	return choosePrimaryLayerWithRollups(values, nil)
}

func choosePrimaryLayerWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly) domain.MeasurementLayer {
	for _, value := range values {
		if value.MeasurementLayer == domain.MeasurementEdge {
			return domain.MeasurementEdge
		}
	}
	for _, value := range rollups {
		if value.MeasurementLayer == domain.MeasurementEdge {
			return domain.MeasurementEdge
		}
	}
	return domain.MeasurementUpstream
}

func observationsForLayer(values []domain.RequestObservation, layer domain.MeasurementLayer) []domain.RequestObservation {
	result := make([]domain.RequestObservation, 0, len(values))
	for _, value := range values {
		if value.MeasurementLayer == layer {
			result = append(result, value)
		}
	}
	return result
}

func rollupsForLayer(values []domain.RequestRollupHourly, layer domain.MeasurementLayer) []domain.RequestRollupHourly {
	result := make([]domain.RequestRollupHourly, 0, len(values))
	for _, value := range values {
		if value.MeasurementLayer == layer {
			result = append(result, value)
		}
	}
	return result
}

var reliabilityLatencyUpperBounds = [...]int64{
	9, 24, 49, 99, 199, 299, 499, 749,
	999, 1499, 1999, 2999, 4999, 7499, 9999, 14999,
	29999, 59999, 119999, 299999, 599999, 1199999, 3599999, 3600000,
}

var reliabilityRollupErrorClasses = [...]string{
	domain.ErrorClassClient, domain.ErrorClassChannel, domain.ErrorClassAccount, domain.ErrorClassRateLimit,
	domain.ErrorClassQuota, domain.ErrorClassModel, domain.ErrorClassUpstream, domain.ErrorClassUnknown,
}

type reliabilityMetricAccumulator struct {
	requests      int64
	successes     int64
	errors        int64
	latencies     []int64
	rollupLatency []int64
	hasRollups    bool
}

func newReliabilityMetricAccumulator() reliabilityMetricAccumulator {
	return reliabilityMetricAccumulator{rollupLatency: make([]int64, len(reliabilityLatencyUpperBounds))}
}

func (accumulator *reliabilityMetricAccumulator) addObservation(value domain.RequestObservation) {
	accumulator.requests++
	switch value.Outcome {
	case domain.RequestOutcomeSuccess:
		accumulator.successes++
	case domain.RequestOutcomeError:
		accumulator.errors++
	}
	if value.LatencyMS != nil {
		accumulator.latencies = append(accumulator.latencies, *value.LatencyMS)
	}
}

func (accumulator *reliabilityMetricAccumulator) addRollup(value domain.RequestRollupHourly) {
	accumulator.hasRollups = true
	accumulator.requests += value.Requests
	accumulator.successes += value.Successes
	accumulator.errors += value.Errors
	for index, count := range value.LatencyHistogram {
		if index >= len(accumulator.rollupLatency) {
			break
		}
		accumulator.rollupLatency[index] += count
	}
}

func (accumulator reliabilityMetricAccumulator) combinedHistogram() []int64 {
	result := append([]int64(nil), accumulator.rollupLatency...)
	for _, latency := range accumulator.latencies {
		result[latencyHistogramBucket(latency)]++
	}
	return result
}

func (accumulator reliabilityMetricAccumulator) metrics(from, to time.Time) domain.ReliabilityMetricSummary {
	result := domain.ReliabilityMetricSummary{
		Requests: accumulator.requests, Successes: accumulator.successes, Errors: accumulator.errors,
		KnownOutcomes: accumulator.successes + accumulator.errors,
	}
	minutes := to.Sub(from).Minutes()
	if minutes > 0 {
		throughput := float64(result.Requests) / minutes
		result.ThroughputPerMinute = &throughput
	}
	if result.KnownOutcomes > 0 {
		errorRate := float64(result.Errors) / float64(result.KnownOutcomes) * 100
		result.ErrorRatePercent = &errorRate
	}
	result.LatencySamples = int64(len(accumulator.latencies))
	for _, count := range accumulator.rollupLatency {
		result.LatencySamples += count
	}
	if result.Requests > 0 {
		result.OutcomeCoverage = float64(result.KnownOutcomes) / float64(result.Requests) * 100
		result.LatencyCoverage = float64(result.LatencySamples) / float64(result.Requests) * 100
	}
	if result.LatencySamples > 0 {
		var p50, p95, p99 int64
		if accumulator.hasRollups {
			histogram := accumulator.combinedHistogram()
			p50, p95, p99 = histogramPercentile(histogram, 0.50), histogramPercentile(histogram, 0.95), histogramPercentile(histogram, 0.99)
		} else {
			latencies := append([]int64(nil), accumulator.latencies...)
			sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
			p50, p95, p99 = percentile(latencies, 0.50), percentile(latencies, 0.95), percentile(latencies, 0.99)
		}
		result.P50LatencyMS, result.P95LatencyMS, result.P99LatencyMS = &p50, &p95, &p99
	}
	return result
}

func reliabilityMetrics(values []domain.RequestObservation, from, to time.Time) domain.ReliabilityMetricSummary {
	return reliabilityMetricsWithRollups(values, nil, from, to)
}

func reliabilityMetricsWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly, from, to time.Time) domain.ReliabilityMetricSummary {
	accumulator := newReliabilityMetricAccumulator()
	for _, value := range values {
		accumulator.addObservation(value)
	}
	for _, value := range rollups {
		accumulator.addRollup(value)
	}
	return accumulator.metrics(from, to)
}

func latencyHistogramBucket(latency int64) int {
	index := sort.Search(len(reliabilityLatencyUpperBounds), func(index int) bool {
		return latency <= reliabilityLatencyUpperBounds[index]
	})
	if index >= len(reliabilityLatencyUpperBounds) {
		return len(reliabilityLatencyUpperBounds) - 1
	}
	return index
}

func histogramPercentile(histogram []int64, quantile float64) int64 {
	total := int64(0)
	for _, count := range histogram {
		total += count
	}
	if total <= 0 {
		return 0
	}
	target := int64(math.Ceil(float64(total) * quantile))
	cumulative := int64(0)
	for index, count := range histogram {
		cumulative += count
		if cumulative >= target {
			if index >= len(reliabilityLatencyUpperBounds) {
				return reliabilityLatencyUpperBounds[len(reliabilityLatencyUpperBounds)-1]
			}
			return reliabilityLatencyUpperBounds[index]
		}
	}
	return reliabilityLatencyUpperBounds[len(reliabilityLatencyUpperBounds)-1]
}

func percentile(sorted []int64, quantile float64) int64 {
	index := int(math.Ceil(quantile*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func reliabilityPoints(values []domain.RequestObservation, from, to time.Time) []domain.ReliabilityPoint {
	return reliabilityPointsWithRollups(values, nil, from, to)
}

func reliabilityPointsWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly, from, to time.Time) []domain.ReliabilityPoint {
	bucket := reliabilityBucketSize(to.Sub(from))
	if len(rollups) > 0 && bucket < time.Hour {
		bucket = time.Hour
	}
	buckets := make(map[time.Time]*reliabilityMetricAccumulator)
	for _, value := range values {
		key := value.OccurredAt.UTC().Truncate(bucket)
		current := buckets[key]
		if current == nil {
			created := newReliabilityMetricAccumulator()
			current = &created
			buckets[key] = current
		}
		current.addObservation(value)
	}
	for _, value := range rollups {
		key := value.BucketStart.UTC().Truncate(bucket)
		current := buckets[key]
		if current == nil {
			created := newReliabilityMetricAccumulator()
			current = &created
			buckets[key] = current
		}
		current.addRollup(value)
	}
	keys := make([]time.Time, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Before(keys[j]) })
	points := make([]domain.ReliabilityPoint, 0, len(keys))
	for _, key := range keys {
		current := buckets[key]
		metrics := current.metrics(key, key.Add(bucket))
		point := domain.ReliabilityPoint{
			Timestamp: key, Requests: metrics.Requests, Errors: metrics.Errors,
			ThroughputPerMinute: float64(metrics.Requests) / bucket.Minutes(),
		}
		point.ErrorRatePercent = metrics.ErrorRatePercent
		point.P95LatencyMS = metrics.P95LatencyMS
		points = append(points, point)
	}
	return points
}

func reliabilityBucketSize(duration time.Duration) time.Duration {
	switch {
	case duration <= 6*time.Hour:
		return 5 * time.Minute
	case duration <= 48*time.Hour:
		return time.Hour
	case duration <= 7*24*time.Hour:
		return 6 * time.Hour
	default:
		return 24 * time.Hour
	}
}

func reliabilityErrors(values []domain.RequestObservation) []domain.ErrorClassSummary {
	return reliabilityErrorsWithRollups(values, nil)
}

func reliabilityErrorsWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly) []domain.ErrorClassSummary {
	counts := map[string]int64{}
	total := int64(0)
	for _, value := range values {
		if value.Outcome != domain.RequestOutcomeError {
			continue
		}
		counts[value.ErrorClass]++
		total++
	}
	for _, rollup := range rollups {
		for index, count := range rollup.ErrorClassCounts {
			if index >= len(reliabilityRollupErrorClasses) {
				break
			}
			counts[reliabilityRollupErrorClasses[index]] += count
			total += count
		}
	}
	result := make([]domain.ErrorClassSummary, 0, len(counts))
	for class, count := range counts {
		if count == 0 || total == 0 {
			continue
		}
		result = append(result, domain.ErrorClassSummary{Class: class, Count: count, Percent: float64(count) / float64(total) * 100})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Count == result[j].Count {
			return result[i].Class < result[j].Class
		}
		return result[i].Count > result[j].Count
	})
	return result
}

func reliabilitySLO(values []domain.RequestObservation, policy domain.SLOPolicy, from, to time.Time) domain.SLOStatus {
	return reliabilitySLOWithRollups(values, nil, policy, from, to)
}

func reliabilitySLOWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly, policy domain.SLOPolicy, from, to time.Time) domain.SLOStatus {
	status := domain.SLOStatus{Policy: policy, State: "insufficient_data", WindowFrom: from, WindowTo: to, Windows: []domain.SLOBurnWindow{}}
	metrics := reliabilityMetricsWithRollups(values, rollups, from, to)
	status.KnownOutcomes = metrics.KnownOutcomes
	status.LatencySamples = metrics.LatencySamples
	if metrics.KnownOutcomes > 0 {
		successRate := float64(metrics.Successes) / float64(metrics.KnownOutcomes) * 100
		status.SuccessRatePercent = &successRate
		allowedRate := 1 - policy.TargetPercent/100
		remaining := (allowedRate - float64(metrics.Errors)/float64(metrics.KnownOutcomes)) / allowedRate * 100
		status.ErrorBudgetRemainingPercent = &remaining
		if metrics.KnownOutcomes >= 20 {
			switch {
			case remaining < 0:
				status.State = "breached"
			case remaining < 25:
				status.State = "at_risk"
			default:
				status.State = "healthy"
			}
		}
	}
	if metrics.LatencySamples > 0 {
		compliant := int64(0)
		for _, value := range values {
			if value.LatencyMS != nil && *value.LatencyMS <= policy.LatencyObjectiveMS {
				compliant++
			}
		}
		for _, rollup := range rollups {
			compliant += histogramCountAtOrBelow(rollup.LatencyHistogram, policy.LatencyObjectiveMS)
		}
		value := float64(compliant) / float64(metrics.LatencySamples) * 100
		status.LatencyCompliancePercent = &value
	}
	for _, window := range []struct {
		label    string
		duration time.Duration
	}{{"1h", time.Hour}, {"6h", 6 * time.Hour}, {"24h", 24 * time.Hour}} {
		windowFrom := to.Add(-window.duration)
		windowMetrics := reliabilityMetricsWithRollups(
			observationsBetween(values, windowFrom, to), rollupsBetween(rollups, windowFrom, to), windowFrom, to,
		)
		item := domain.SLOBurnWindow{
			Label: window.label, WindowSeconds: int64(window.duration.Seconds()), KnownOutcomes: windowMetrics.KnownOutcomes,
			Errors: windowMetrics.Errors, State: "insufficient_data",
		}
		if windowMetrics.KnownOutcomes > 0 {
			success := float64(windowMetrics.Successes) / float64(windowMetrics.KnownOutcomes) * 100
			burn := (float64(windowMetrics.Errors) / float64(windowMetrics.KnownOutcomes)) / (1 - policy.TargetPercent/100)
			item.SuccessRatePercent, item.BurnRate = &success, &burn
			if windowMetrics.KnownOutcomes >= 20 {
				switch {
				case burn >= 2:
					item.State = "critical"
				case burn >= 1:
					item.State = "warning"
				default:
					item.State = "healthy"
				}
			}
		}
		status.Windows = append(status.Windows, item)
	}
	return status
}

func histogramCountAtOrBelow(histogram []int64, objective int64) int64 {
	result := int64(0)
	for index, count := range histogram {
		if index >= len(reliabilityLatencyUpperBounds) || count <= 0 {
			continue
		}
		lower := int64(0)
		if index > 0 {
			lower = reliabilityLatencyUpperBounds[index-1] + 1
		}
		upper := reliabilityLatencyUpperBounds[index]
		switch {
		case objective >= upper:
			result += count
		case objective < lower:
			continue
		case upper > lower:
			fraction := float64(objective-lower+1) / float64(upper-lower+1)
			result += int64(math.Round(float64(count) * fraction))
		default:
			result += count
		}
	}
	return result
}

func reliabilitySources(values []domain.RequestObservation, instances []domain.Instance, streams []domain.CollectionStreamStatus, filter domain.ReliabilityFilter, now time.Time) []domain.ReliabilitySource {
	return reliabilitySourcesWithRollups(values, nil, instances, streams, filter, now)
}

func reliabilitySourcesWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly, instances []domain.Instance, streams []domain.CollectionStreamStatus, filter domain.ReliabilityFilter, now time.Time) []domain.ReliabilitySource {
	observationsByInstance := make(map[string][]domain.RequestObservation)
	for _, value := range values {
		observationsByInstance[value.InstanceID] = append(observationsByInstance[value.InstanceID], value)
	}
	rollupsByInstance := make(map[string][]domain.RequestRollupHourly)
	for _, value := range rollups {
		rollupsByInstance[value.InstanceID] = append(rollupsByInstance[value.InstanceID], value)
	}
	streamByInstance := make(map[string]domain.CollectionStreamStatus, len(streams))
	for _, stream := range streams {
		streamByInstance[stream.InstanceID] = stream
	}
	result := make([]domain.ReliabilitySource, 0)
	for _, instance := range instances {
		if filter.InstanceID != "" && instance.ID != filter.InstanceID {
			continue
		}
		if instance.Kind == domain.PlatformCPAMP {
			continue
		}
		observations := observationsByInstance[instance.ID]
		instanceRollups := rollupsByInstance[instance.ID]
		metrics := reliabilityMetricsWithRollups(observations, instanceRollups, filter.From, filter.To)
		source := domain.ReliabilitySource{
			InstanceID: instance.ID, InstanceName: instance.Name, Kind: instance.Kind,
			MeasurementLayer: instance.MeasurementLayer, Requests: metrics.Requests,
			KnownOutcomes: metrics.KnownOutcomes, LatencySamples: metrics.LatencySamples,
			OutcomeCoverage: metrics.OutcomeCoverage, LatencyCoverage: metrics.LatencyCoverage, Metrics: metrics,
			Freshness: "no_data", CollectionStreamState: "unknown",
		}
		var latest time.Time
		if len(observations) > 0 {
			latest = observations[0].OccurredAt
			for _, observation := range observations[1:] {
				if observation.OccurredAt.After(latest) {
					latest = observation.OccurredAt
				}
			}
		}
		for _, rollup := range instanceRollups {
			bucketEnd := rollup.BucketStart.Add(time.Hour)
			if bucketEnd.After(latest) {
				latest = bucketEnd
			}
		}
		if !latest.IsZero() {
			source.LastObservedAt = &latest
			freshFor := max(time.Duration(instance.CollectionIntervalS)*2*time.Second, 5*time.Minute)
			if now.Sub(latest) <= freshFor {
				source.Freshness = "fresh"
			} else {
				source.Freshness = "stale"
			}
		}
		if stream, exists := streamByInstance[instance.ID]; exists {
			source.CollectionStreamState = stream.State
			if stream.FailureCount > 0 {
				source.Freshness = "collector_error"
			}
		}
		source.Source = requestSourceForKind(instance.Kind)
		result = append(result, source)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests == result[j].Requests {
			return result[i].InstanceName < result[j].InstanceName
		}
		return result[i].Requests > result[j].Requests
	})
	return result
}

func requestSourceForKind(kind domain.PlatformKind) string {
	switch kind {
	case domain.PlatformNewAPI:
		return domain.RequestSourceNewAPILogs
	case domain.PlatformSub2API:
		return domain.RequestSourceSub2APIOps
	case domain.PlatformCLIProxyAPI:
		return domain.RequestSourceCPALogs
	default:
		return ""
	}
}

type correlationCandidate struct {
	edgeIndex     int
	upstreamIndex int
	score         float64
	basis         []string
}

func correlateRequests(values []domain.RequestObservation, relations []domain.TopologyRelation) []domain.RequestCorrelation {
	edges, upstreams := make([]domain.RequestObservation, 0), make([]domain.RequestObservation, 0)
	for _, value := range values {
		if value.MeasurementLayer == domain.MeasurementEdge {
			edges = append(edges, value)
		} else {
			upstreams = append(upstreams, value)
		}
	}
	usedEdge, usedUpstream := map[int]bool{}, map[int]bool{}
	result := make([]domain.RequestCorrelation, 0)
	for edgeIndex, edge := range edges {
		for upstreamIndex, upstream := range upstreams {
			if usedUpstream[upstreamIndex] || !exactRequestMatch(edge, upstream) {
				continue
			}
			result = append(result, requestCorrelation(edge, upstream, domain.ConfidenceExact, 1, false, []string{"shared request identifier fingerprint"}))
			usedEdge[edgeIndex], usedUpstream[upstreamIndex] = true, true
			break
		}
	}
	candidates := make([]correlationCandidate, 0)
	for edgeIndex, edge := range edges {
		if usedEdge[edgeIndex] {
			continue
		}
		for upstreamIndex, upstream := range upstreams {
			if usedUpstream[upstreamIndex] {
				continue
			}
			score, basis := estimatedCorrelationScore(edge, upstream, relations)
			if score >= 0.35 {
				candidates = append(candidates, correlationCandidate{edgeIndex: edgeIndex, upstreamIndex: upstreamIndex, score: score, basis: basis})
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	for _, candidate := range candidates {
		if usedEdge[candidate.edgeIndex] || usedUpstream[candidate.upstreamIndex] {
			continue
		}
		confidence := domain.ConfidenceLow
		if candidate.score >= 0.80 {
			confidence = domain.ConfidenceHigh
		} else if candidate.score >= 0.55 {
			confidence = domain.ConfidenceMedium
		}
		result = append(result, requestCorrelation(edges[candidate.edgeIndex], upstreams[candidate.upstreamIndex], confidence, candidate.score, true, candidate.basis))
		usedEdge[candidate.edgeIndex], usedUpstream[candidate.upstreamIndex] = true, true
		if len(result) >= maximumCorrelations {
			break
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].OccurredAt.After(result[j].OccurredAt) })
	if len(result) > maximumCorrelations {
		result = result[:maximumCorrelations]
	}
	return result
}

func exactRequestMatch(edge, upstream domain.RequestObservation) bool {
	edgeIDs := []string{edge.RequestFingerprint, edge.UpstreamFingerprint}
	upstreamIDs := []string{upstream.RequestFingerprint, upstream.UpstreamFingerprint}
	for _, left := range edgeIDs {
		if left == "" {
			continue
		}
		for _, right := range upstreamIDs {
			if left == right {
				return true
			}
		}
	}
	return false
}

func estimatedCorrelationScore(edge, upstream domain.RequestObservation, relations []domain.TopologyRelation) (float64, []string) {
	delta := upstream.OccurredAt.Sub(edge.OccurredAt)
	absoluteDelta := delta.Abs()
	if absoluteDelta > correlationMaximumGap {
		return 0, nil
	}
	score := 0.0
	basis := []string{fmt.Sprintf("time offset %dms", delta.Milliseconds())}
	switch {
	case absoluteDelta <= time.Second:
		score += 0.45
	case absoluteDelta <= 3*time.Second:
		score += 0.35
	case absoluteDelta <= 10*time.Second:
		score += 0.22
	default:
		score += 0.10
	}
	if edge.Model != "" && upstream.Model != "" {
		if strings.EqualFold(edge.Model, upstream.Model) {
			score += 0.25
			basis = append(basis, "same model")
		} else {
			score -= 0.15
			basis = append(basis, "model mismatch")
		}
	}
	if edge.Channel != "" && upstream.Channel != "" && edge.Channel == upstream.Channel {
		score += 0.10
		basis = append(basis, "same channel")
	}
	if edge.Outcome == upstream.Outcome && edge.Outcome != domain.RequestOutcomeUnknown {
		score += 0.08
		basis = append(basis, "same outcome")
	}
	if edge.Outcome == domain.RequestOutcomeError && upstream.Outcome == domain.RequestOutcomeError && edge.ErrorClass == upstream.ErrorClass {
		score += 0.12
		basis = append(basis, "same error class")
	}
	for _, relation := range relations {
		if relation.Enabled && relation.Type == domain.TopologyRelationRoutesTo && relation.SourceInstanceID == edge.InstanceID && relation.TargetInstanceID == upstream.InstanceID {
			score += 0.10
			basis = append(basis, "configured route")
			break
		}
	}
	return math.Min(math.Max(score, 0), 0.99), basis
}

func requestCorrelation(edge, upstream domain.RequestObservation, confidence string, score float64, estimated bool, basis []string) domain.RequestCorrelation {
	occurredAt := edge.OccurredAt
	return domain.RequestCorrelation{
		ID: correlationID(edge, upstream), OccurredAt: occurredAt, Confidence: confidence, Score: score, Estimated: estimated,
		Basis:   basis,
		Members: []domain.CorrelationMember{correlationMember(edge, 0), correlationMember(upstream, upstream.OccurredAt.Sub(edge.OccurredAt).Milliseconds())},
	}
}

func correlationMember(value domain.RequestObservation, offset int64) domain.CorrelationMember {
	return domain.CorrelationMember{
		InstanceID: value.InstanceID, InstanceName: value.InstanceName, Kind: value.Kind,
		MeasurementLayer: value.MeasurementLayer, Source: value.Source, OccurredAt: value.OccurredAt,
		OffsetMS: offset, Outcome: value.Outcome, ErrorClass: value.ErrorClass, Model: value.Model, Channel: value.Channel,
	}
}

func correlationID(left, right domain.RequestObservation) string {
	sum := sha256.Sum256([]byte("relayctl:correlation:v1\x00" + left.InstanceID + "\x00" + left.SourceKey + "\x00" + right.InstanceID + "\x00" + right.SourceKey))
	return "corr-" + hex.EncodeToString(sum[:8])
}

func detectReliabilityAnomalies(values []domain.RequestObservation, to time.Time, instanceID, instanceName string) []domain.ReliabilityAnomaly {
	return detectReliabilityAnomaliesWithRollups(values, nil, to, instanceID, instanceName)
}

func detectReliabilityAnomaliesWithRollups(values []domain.RequestObservation, rollups []domain.RequestRollupHourly, to time.Time, instanceID, instanceName string) []domain.ReliabilityAnomaly {
	currentFrom, baselineFrom := to.Add(-time.Hour), to.Add(-7*time.Hour)
	current := observationsBetween(values, currentFrom, to)
	baseline := observationsBetween(values, baselineFrom, currentFrom)
	currentRollups := rollupsBetween(rollups, currentFrom, to)
	baselineRollups := rollupsBetween(rollups, baselineFrom, currentFrom)
	result := make([]domain.ReliabilityAnomaly, 0, 3)
	currentMetrics := reliabilityMetricsWithRollups(current, currentRollups, currentFrom, to)
	baselineMetrics := reliabilityMetricsWithRollups(baseline, baselineRollups, baselineFrom, currentFrom)
	confidence := anomalyConfidence(currentMetrics.KnownOutcomes, baselineMetrics.KnownOutcomes)
	if currentMetrics.KnownOutcomes >= 20 && baselineMetrics.KnownOutcomes >= 50 && currentMetrics.ErrorRatePercent != nil && baselineMetrics.ErrorRatePercent != nil {
		threshold := math.Max(*baselineMetrics.ErrorRatePercent*2, *baselineMetrics.ErrorRatePercent+5)
		if *currentMetrics.ErrorRatePercent >= threshold {
			severity := "warning"
			if *currentMetrics.ErrorRatePercent >= 20 || *currentMetrics.ErrorRatePercent >= *baselineMetrics.ErrorRatePercent*4 {
				severity = "critical"
			}
			result = append(result, reliabilityAnomaly("error_rate_spike", severity, currentFrom, instanceID, instanceName,
				"错误率显著升高", fmt.Sprintf("最近 1 小时 %.2f%%，此前 6 小时 %.2f%%。", *currentMetrics.ErrorRatePercent, *baselineMetrics.ErrorRatePercent),
				confidence, currentMetrics.KnownOutcomes, baselineMetrics.KnownOutcomes, *currentMetrics.ErrorRatePercent, *baselineMetrics.ErrorRatePercent, "%"))
		}
	}
	if currentMetrics.LatencySamples >= 20 && baselineMetrics.LatencySamples >= 50 && currentMetrics.P95LatencyMS != nil && baselineMetrics.P95LatencyMS != nil {
		threshold := math.Max(float64(*baselineMetrics.P95LatencyMS)*1.5, float64(*baselineMetrics.P95LatencyMS)+500)
		if float64(*currentMetrics.P95LatencyMS) >= threshold {
			severity := "warning"
			if float64(*currentMetrics.P95LatencyMS) >= float64(*baselineMetrics.P95LatencyMS)*2.5 {
				severity = "critical"
			}
			result = append(result, reliabilityAnomaly("p95_latency_spike", severity, currentFrom, instanceID, instanceName,
				"P95 延迟显著升高", fmt.Sprintf("最近 1 小时 %dms，此前 6 小时 %dms。", *currentMetrics.P95LatencyMS, *baselineMetrics.P95LatencyMS),
				anomalyConfidence(currentMetrics.LatencySamples, baselineMetrics.LatencySamples), currentMetrics.LatencySamples, baselineMetrics.LatencySamples,
				float64(*currentMetrics.P95LatencyMS), float64(*baselineMetrics.P95LatencyMS), "ms"))
		}
	}
	if baselineMetrics.KnownOutcomes >= 60 && currentMetrics.ThroughputPerMinute != nil && baselineMetrics.ThroughputPerMinute != nil && *baselineMetrics.ThroughputPerMinute >= 0.2 && *currentMetrics.ThroughputPerMinute < *baselineMetrics.ThroughputPerMinute*0.5 {
		result = append(result, reliabilityAnomaly("throughput_drop", "warning", currentFrom, instanceID, instanceName,
			"请求吞吐明显下降", fmt.Sprintf("最近 1 小时 %.2f 次/分钟，此前 6 小时 %.2f 次/分钟。", *currentMetrics.ThroughputPerMinute, *baselineMetrics.ThroughputPerMinute),
			confidence, currentMetrics.KnownOutcomes, baselineMetrics.KnownOutcomes, *currentMetrics.ThroughputPerMinute, *baselineMetrics.ThroughputPerMinute, "req/min"))
	}
	return result
}

func reliabilityAnomaly(kind, severity string, startedAt time.Time, instanceID, instanceName, title, detail, confidence string, samples, baselineSamples int64, current, baseline float64, unit string) domain.ReliabilityAnomaly {
	currentCopy, baselineCopy := current, baseline
	return domain.ReliabilityAnomaly{
		ID: stableReliabilityID("anomaly", kind, instanceID, startedAt), Type: kind, Severity: severity,
		StartedAt: startedAt, InstanceID: instanceID, InstanceName: instanceName, Title: title, Detail: detail,
		Confidence: confidence, SampleCount: samples, BaselineSampleCount: baselineSamples,
		CurrentValue: &currentCopy, BaselineValue: &baselineCopy, Unit: unit, BaselineWindow: "previous_6h",
	}
}

func anomalyConfidence(samples, baselineSamples int64) string {
	if samples >= 100 && baselineSamples >= 300 {
		return domain.ConfidenceHigh
	}
	if samples >= 20 && baselineSamples >= 50 {
		return domain.ConfidenceMedium
	}
	return domain.ConfidenceLow
}

func reliabilityCapacityForecasts(resources []domain.ExternalResource, instances []domain.Instance, observations []domain.RequestObservation, usage []domain.UsageBucket, to time.Time) []domain.CapacityForecast {
	result := make([]domain.CapacityForecast, 0)
	instanceNames := make(map[string]string, len(instances))
	for _, instance := range instances {
		instanceNames[instance.ID] = instance.Name
	}
	for _, resource := range resources {
		if resource.DeletedAt != nil {
			continue
		}
		switch resource.Kind {
		case "group":
			used, usedOK := numericAttribute(resource.Attributes, "rpmUsed")
			limit, limitOK := numericAttribute(resource.Attributes, "rpmMax")
			if !usedOK || !limitOK || limit <= 0 {
				continue
			}
			remaining := math.Max(limit-used, 0)
			utilization := used / limit * 100
			trend, samples := groupRPMTrend(observations, resource.InstanceID, resource.ExternalID, to)
			forecast := domain.CapacityForecast{
				InstanceID: resource.InstanceID, InstanceName: instanceNames[resource.InstanceID], ResourceID: resource.ID, ResourceName: resource.DisplayName,
				Metric: "rpm", Unit: "req/min", Current: used, Limit: limit, Remaining: remaining,
				Utilization: utilization, State: capacityState(utilization, nil), Confidence: domain.ConfidenceLow,
				Basis: "Sub2API 分组容量快照；没有足够请求样本计算增长趋势。",
			}
			if trend != nil {
				forecast.TrendPerHour = trend
				forecast.Basis = fmt.Sprintf("Sub2API 分组容量快照与最近 2 小时 %d 条分组请求的 15 分钟线性趋势。", samples)
				if samples >= 20 {
					forecast.Confidence = domain.ConfidenceMedium
				}
				if *trend > 0 && remaining > 0 {
					hours := remaining / *trend
					forecast.HoursRemaining = &hours
					exhaust := to.Add(time.Duration(hours * float64(time.Hour)))
					forecast.EstimatedExhaust = &exhaust
					forecast.State = capacityState(utilization, &hours)
				}
			}
			result = append(result, forecast)
		case "channel":
			balance, balanceOK := numericAttribute(resource.Attributes, "balanceUsd")
			if !balanceOK {
				continue
			}
			burn, days := newAPIChannelBurn(usage, resource.InstanceID, resource.ExternalID, to)
			if balance <= 0 && burn <= 0 {
				continue
			}
			forecast := domain.CapacityForecast{
				InstanceID: resource.InstanceID, InstanceName: instanceNames[resource.InstanceID], ResourceID: resource.ID, ResourceName: resource.DisplayName,
				Metric: "balance_usd", Unit: "USD", Current: balance, Remaining: math.Max(balance, 0),
				State: "unavailable", Confidence: domain.ConfidenceLow,
				Basis: "NewAPI 渠道余额为 USD，但最近 7 天没有可用的渠道成本消耗样本。",
			}
			if burn > 0 {
				trend := -burn
				hours := math.Max(balance, 0) / burn
				forecast.TrendPerHour, forecast.HoursRemaining = &trend, &hours
				exhaust := to.Add(time.Duration(hours * float64(time.Hour)))
				forecast.EstimatedExhaust = &exhaust
				forecast.Utilization = math.Min(burn*24/math.Max(balance, 0.000001)*100, 999)
				forecast.State = balanceCapacityState(balance, hours)
				forecast.Basis = fmt.Sprintf("NewAPI USD 渠道余额 / 最近 7 天渠道成本，覆盖 %d 个自然日。", days)
				if days >= 3 {
					forecast.Confidence = domain.ConfidenceMedium
				}
			}
			result = append(result, forecast)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := capacityStateOrder(result[i].State), capacityStateOrder(result[j].State)
		if left == right {
			return result[i].ResourceName < result[j].ResourceName
		}
		return left < right
	})
	return result
}

func numericAttribute(attributes map[string]any, key string) (float64, bool) {
	value, exists := attributes[key]
	if !exists {
		return 0, false
	}
	switch typed := value.(type) {
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	case jsonNumber:
		parsed, err := strconv.ParseFloat(string(typed), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

type jsonNumber string

func groupRPMTrend(values []domain.RequestObservation, instanceID, groupID string, to time.Time) (*float64, int) {
	const bucket = 15 * time.Minute
	counts := make([]float64, 8)
	samples := 0
	from := to.Add(-2 * time.Hour)
	for _, value := range values {
		if value.InstanceID != instanceID || value.Group != groupID || value.OccurredAt.Before(from) || !value.OccurredAt.Before(to) {
			continue
		}
		index := int(value.OccurredAt.Sub(from) / bucket)
		if index >= 0 && index < len(counts) {
			counts[index]++
			samples++
		}
	}
	if samples < 4 {
		return nil, samples
	}
	for index := range counts {
		counts[index] /= bucket.Minutes()
	}
	trend := linearSlope(counts, bucket.Hours())
	return &trend, samples
}

func linearSlope(values []float64, stepHours float64) float64 {
	count := float64(len(values))
	var sumX, sumY, sumXY, sumXX float64
	for index, value := range values {
		x := float64(index) * stepHours
		sumX += x
		sumY += value
		sumXY += x * value
		sumXX += x * x
	}
	denominator := count*sumXX - sumX*sumX
	if denominator == 0 {
		return 0
	}
	return (count*sumXY - sumX*sumY) / denominator
}

func newAPIChannelBurn(values []domain.UsageBucket, instanceID, externalID string, to time.Time) (float64, int) {
	from := to.AddDate(0, 0, -7)
	total := int64(0)
	days := map[string]struct{}{}
	for _, value := range values {
		if value.InstanceID != instanceID || value.SourceStream != "usage_dimensions" || value.BucketStart.Before(from) || !value.BucketStart.Before(to) {
			continue
		}
		channel, _ := value.Dimensions["channelExternalId"].(string)
		if channel != externalID || !containsString(value.AvailableMetrics, "cost_microunits") || value.Currency != "USD" {
			continue
		}
		total += value.CostMicrounits
		days[value.BucketStart.UTC().Format("2006-01-02")] = struct{}{}
	}
	if len(days) == 0 || total <= 0 {
		return 0, len(days)
	}
	return float64(total) / 1_000_000 / (float64(len(days)) * 24), len(days)
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func capacityState(utilization float64, hours *float64) string {
	if utilization >= 90 || (hours != nil && *hours <= 6) {
		return "critical"
	}
	if utilization >= 75 || (hours != nil && *hours <= 24) {
		return "warning"
	}
	return "healthy"
}

func balanceCapacityState(balance, hours float64) string {
	if balance <= 0 || hours <= 24 {
		return "critical"
	}
	if hours <= 72 {
		return "warning"
	}
	return "healthy"
}

func capacityStateOrder(state string) int {
	switch state {
	case "critical":
		return 0
	case "warning":
		return 1
	case "healthy":
		return 2
	default:
		return 3
	}
}

func severityOrder(severity string) int {
	switch severity {
	case "critical":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func reliabilityTimeline(report domain.ReliabilityReport, streams []domain.CollectionStreamStatus, primary []domain.RequestObservation, from, to time.Time) []domain.ReliabilityTimelineEvent {
	events := make([]domain.ReliabilityTimelineEvent, 0)
	for _, anomaly := range report.Anomalies {
		events = append(events, domain.ReliabilityTimelineEvent{
			ID: anomaly.ID, OccurredAt: anomaly.StartedAt, EndedAt: anomaly.EndedAt, Type: "anomaly", Severity: anomaly.Severity,
			InstanceID: anomaly.InstanceID, InstanceName: anomaly.InstanceName, Title: anomaly.Title, Detail: anomaly.Detail, Confidence: anomaly.Confidence,
		})
	}
	for _, stream := range streams {
		if stream.Stream != domain.CollectionStreamRequests || (stream.State == "fresh" && stream.FailureCount == 0) {
			continue
		}
		occurredAt := to
		if stream.LastSuccessAt != nil {
			occurredAt = *stream.LastSuccessAt
		}
		severity := "warning"
		if stream.FailureCount >= 3 {
			severity = "critical"
		}
		events = append(events, domain.ReliabilityTimelineEvent{
			ID: stableReliabilityID("collector", stream.InstanceID, stream.State, occurredAt), OccurredAt: occurredAt,
			Type: "collector", Severity: severity, InstanceID: stream.InstanceID, InstanceName: stream.InstanceName,
			Title: "请求采集流 " + stream.State, Detail: fmt.Sprintf("连续失败 %d 次，最近成功时间用于标记事件起点。", stream.FailureCount), Confidence: domain.ConfidenceExact,
		})
	}
	for _, forecast := range report.CapacityForecasts {
		if forecast.State != "critical" && forecast.State != "warning" {
			continue
		}
		events = append(events, domain.ReliabilityTimelineEvent{
			ID: stableReliabilityID("capacity", forecast.InstanceID, forecast.ResourceID, to), OccurredAt: to,
			Type: "capacity", Severity: forecast.State, InstanceID: forecast.InstanceID, InstanceName: forecast.InstanceName,
			Title: forecast.ResourceName + " 容量风险", Detail: forecast.Basis, Confidence: forecast.Confidence,
		})
	}
	for _, correlation := range report.Correlations {
		failed := false
		for _, member := range correlation.Members {
			failed = failed || member.Outcome == domain.RequestOutcomeError
		}
		if !failed {
			continue
		}
		events = append(events, domain.ReliabilityTimelineEvent{
			ID: "failure-" + correlation.ID, OccurredAt: correlation.OccurredAt, Type: "correlated_failure", Severity: "warning",
			Title: "跨平台请求失败链", Detail: strings.Join(correlation.Basis, "、"), Confidence: correlation.Confidence,
		})
	}
	events = append(events, errorBurstEvents(primary, from, to)...)
	sort.Slice(events, func(i, j int) bool {
		if events[i].OccurredAt.Equal(events[j].OccurredAt) {
			return events[i].ID < events[j].ID
		}
		return events[i].OccurredAt.After(events[j].OccurredAt)
	})
	if len(events) > maximumTimelineEvents {
		events = events[:maximumTimelineEvents]
	}
	return events
}

func errorBurstEvents(values []domain.RequestObservation, from, to time.Time) []domain.ReliabilityTimelineEvent {
	const bucket = 15 * time.Minute
	type counter struct{ known, errors int64 }
	counts := map[time.Time]*counter{}
	for _, value := range values {
		if value.OccurredAt.Before(from) || !value.OccurredAt.Before(to) || value.Outcome == domain.RequestOutcomeUnknown {
			continue
		}
		key := value.OccurredAt.UTC().Truncate(bucket)
		current := counts[key]
		if current == nil {
			current = &counter{}
			counts[key] = current
		}
		current.known++
		if value.Outcome == domain.RequestOutcomeError {
			current.errors++
		}
	}
	result := make([]domain.ReliabilityTimelineEvent, 0)
	for occurredAt, current := range counts {
		if current.known < 10 || current.errors < 3 {
			continue
		}
		rate := float64(current.errors) / float64(current.known) * 100
		if rate < 10 {
			continue
		}
		severity := "warning"
		if rate >= 30 {
			severity = "critical"
		}
		result = append(result, domain.ReliabilityTimelineEvent{
			ID:         stableReliabilityID("burst", strconv.FormatInt(current.known, 10), strconv.FormatInt(current.errors, 10), occurredAt),
			OccurredAt: occurredAt, Type: "error_burst", Severity: severity, Title: "15 分钟错误突发",
			Detail: fmt.Sprintf("%d/%d 个已知结果失败（%.2f%%）。", current.errors, current.known, rate), Confidence: anomalyConfidence(current.known, current.known),
		})
	}
	return result
}

func stableReliabilityID(kind, left, right string, occurredAt time.Time) string {
	sum := sha256.Sum256([]byte("relayctl:reliability:v1\x00" + kind + "\x00" + left + "\x00" + right + "\x00" + occurredAt.UTC().Format(time.RFC3339Nano)))
	return kind + "-" + hex.EncodeToString(sum[:8])
}
