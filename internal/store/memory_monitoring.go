package store

import (
	"context"
	"sort"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) GetResourceDetail(_ context.Context, id string) (domain.ResourceDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, resource := range m.resources {
		if resource.ID != id {
			continue
		}
		instance, exists := m.instances[resource.InstanceID]
		if !exists {
			return domain.ResourceDetail{}, ErrNotFound
		}
		var stream *domain.CollectionStreamStatus
		if state, ok := m.collectors[collectorKey(resource.InstanceID, domain.CollectionStreamResources)]; ok {
			value := memoryCollectionStreamStatus(instance, domain.CollectionStreamResources, state, time.Now().UTC())
			stream = &value
		}
		resource = cloneResource(resource)
		resource.Assessment = assessResource(resource, stream, time.Now().UTC())
		return domain.ResourceDetail{
			Resource:         resource,
			Instance:         cloneInstance(instance),
			CollectionStream: stream,
			Actions:          []domain.ResourceAction{},
			Operations:       []domain.ManagementOperation{},
		}, nil
	}
	return domain.ResourceDetail{}, ErrNotFound
}

func (m *Memory) ListCollectionStreams(_ context.Context, filter domain.CollectionStreamFilter) ([]domain.CollectionStreamStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now().UTC()
	result := make([]domain.CollectionStreamStatus, 0, len(m.collectors))
	for key, state := range m.collectors {
		instanceID, stream := splitCollectorKey(key)
		if filter.InstanceID != "" && instanceID != filter.InstanceID {
			continue
		}
		if filter.Stream != "" && stream != filter.Stream {
			continue
		}
		instance, exists := m.instances[instanceID]
		if !exists {
			continue
		}
		result = append(result, memoryCollectionStreamStatus(instance, stream, state, now))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].InstanceName == result[j].InstanceName {
			return result[i].Stream < result[j].Stream
		}
		return result[i].InstanceName < result[j].InstanceName
	})
	return result, nil
}

func memoryCollectionStreamStatus(instance domain.Instance, stream string, state memoryCollectorState, now time.Time) domain.CollectionStreamStatus {
	status := domain.CollectionStreamStatus{
		InstanceID:                instance.ID,
		InstanceName:              instance.Name,
		Kind:                      instance.Kind,
		Stream:                    stream,
		Enabled:                   state.enabled,
		LastSuccessAt:             cloneTimePointer(state.lastSuccess),
		NextRunAt:                 state.nextRun,
		FailureCount:              state.failureCount,
		LastErrorCode:             state.lastErrorCode,
		LatestRun:                 cloneRunSummary(state.latestRun),
		InstanceEnabled:           instance.Enabled,
		LeaseActive:               state.leaseOwner != "" && state.leaseUntil.After(now),
		CollectionIntervalSeconds: instance.CollectionIntervalS,
	}
	deriveCollectionStreamState(&status, now)
	return status
}

func (m *Memory) AggregateUsage(_ context.Context, filter domain.UsageFilter) (domain.UsageReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	current := map[domain.MeasurementLayer]*domain.UsageLayerSummary{
		domain.MeasurementEdge:     {Layer: domain.MeasurementEdge, Currency: "USD"},
		domain.MeasurementUpstream: {Layer: domain.MeasurementUpstream, Currency: "USD"},
	}
	previous := map[domain.MeasurementLayer]*domain.UsageLayerSummary{
		domain.MeasurementEdge:     {Layer: domain.MeasurementEdge, Currency: "USD"},
		domain.MeasurementUpstream: {Layer: domain.MeasurementUpstream, Currency: "USD"},
	}
	points := map[time.Time]*domain.UsagePoint{}
	sources := map[string]*domain.UsageSourceSummary{}
	for key := range m.collectors {
		instanceID, stream := splitCollectorKey(key)
		if stream != domain.CollectionStreamUsage || (filter.InstanceID != "" && filter.InstanceID != instanceID) {
			continue
		}
		if filter.InstanceID == "" && m.managedUsageTargetLocked(instanceID) {
			continue
		}
		instance, exists := m.instances[instanceID]
		if !exists || (filter.Layer != "" && filter.Layer != instance.MeasurementLayer) {
			continue
		}
		state := m.collectors[key]
		sources[instanceID] = &domain.UsageSourceSummary{
			InstanceID:       instance.ID,
			InstanceName:     instance.Name,
			Kind:             instance.Kind,
			Layer:            instance.MeasurementLayer,
			AvailableMetrics: []string{},
			QualityFlags:     map[string]any{},
			MetricBuckets:    map[string]int{},
			LastSuccessAt:    cloneTimePointer(state.lastSuccess),
			FailureCount:     state.failureCount,
		}
	}

	for _, bucket := range m.usage {
		if bucket.TenantKey != "" || bucket.SourceStream == "usage_dimensions" || bucket.Model != "" || bucket.ResourceID != "" || (filter.InstanceID != "" && bucket.InstanceID != filter.InstanceID) || (filter.Layer != "" && bucket.MeasurementLayer != filter.Layer) {
			continue
		}
		source := sources[bucket.InstanceID]
		if source == nil {
			continue
		}
		if source.LastBucketAt == nil || bucket.BucketEnd.After(*source.LastBucketAt) {
			value := bucket.BucketEnd
			source.LastBucketAt = &value
		}
		inCurrent := bucket.BucketEnd.After(filter.From) && bucket.BucketStart.Before(filter.To)
		inPrevious := bucket.BucketEnd.After(filter.PreviousFrom) && bucket.BucketStart.Before(filter.PreviousTo)
		if inCurrent {
			source.CurrentBuckets++
			addUsageMetricSet(&source.Current, bucket)
			addUsageLayerSummary(current[bucket.MeasurementLayer], bucket)
			for _, metric := range bucket.AvailableMetrics {
				source.MetricBuckets[metric]++
			}
			source.AvailableMetrics = append(source.AvailableMetrics, bucket.AvailableMetrics...)
			for key, value := range bucket.QualityFlags {
				source.QualityFlags[key] = value
			}
			bucketUTC := bucket.BucketStart.UTC()
			day := time.Date(bucketUTC.Year(), bucketUTC.Month(), bucketUTC.Day(), 0, 0, 0, 0, time.UTC)
			point := points[day]
			if point == nil {
				point = &domain.UsagePoint{Timestamp: day}
				points[day] = point
			}
			addUsagePoint(point, bucket)
		}
		if inPrevious {
			source.PreviousBuckets++
			addUsageMetricSet(&source.Previous, bucket)
			addUsageLayerSummary(previous[bucket.MeasurementLayer], bucket)
		}
	}

	seriesTimes := make([]time.Time, 0, len(points))
	for timestamp := range points {
		seriesTimes = append(seriesTimes, timestamp)
	}
	sort.Slice(seriesTimes, func(i, j int) bool { return seriesTimes[i].Before(seriesTimes[j]) })
	series := make([]domain.UsagePoint, 0, len(seriesTimes))
	for _, timestamp := range seriesTimes {
		series = append(series, *points[timestamp])
	}
	sourceItems := make([]domain.UsageSourceSummary, 0, len(sources))
	for _, source := range sources {
		source.AvailableMetrics = uniqueSortedStrings(source.AvailableMetrics)
		sourceItems = append(sourceItems, *source)
	}
	sort.Slice(sourceItems, func(i, j int) bool { return sourceItems[i].InstanceName < sourceItems[j].InstanceName })
	return domain.UsageReport{
		From:              filter.From,
		To:                filter.To,
		PreviousFrom:      filter.PreviousFrom,
		PreviousTo:        filter.PreviousTo,
		Summaries:         []domain.UsageLayerSummary{*current[domain.MeasurementEdge], *current[domain.MeasurementUpstream]},
		PreviousSummaries: []domain.UsageLayerSummary{*previous[domain.MeasurementEdge], *previous[domain.MeasurementUpstream]},
		Points:            series,
		Sources:           sourceItems,
		MetricCoverage:    []domain.UsageMetricCoverage{},
	}, nil
}

func (m *Memory) AggregateUsageBreakdown(_ context.Context, filter domain.UsageBreakdownFilter) (domain.UsageBreakdownReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	report := domain.UsageBreakdownReport{
		From:         filter.From,
		To:           filter.To,
		PreviousFrom: filter.PreviousFrom,
		PreviousTo:   filter.PreviousTo,
		Dimension:    filter.Dimension,
		Metric:       filter.Metric,
		State:        "unavailable",
		Items:        []domain.UsageBreakdownItem{},
	}
	eligible := make(map[string]domain.Instance)
	hasSuccessfulCollection := false
	expectedKind := usageBreakdownKind(filter.Dimension)
	expectedSource := usageBreakdownSource(filter.Dimension)
	for key, state := range m.collectors {
		instanceID, stream := splitCollectorKey(key)
		if stream != domain.CollectionStreamUsage || (filter.InstanceID != "" && filter.InstanceID != instanceID) {
			continue
		}
		if filter.InstanceID == "" && m.managedUsageTargetLocked(instanceID) {
			continue
		}
		instance, exists := m.instances[instanceID]
		if !exists || instance.Kind != expectedKind || (filter.Layer != "" && filter.Layer != instance.MeasurementLayer) {
			continue
		}
		eligible[instanceID] = instance
		if state.lastSuccess != nil {
			hasSuccessfulCollection = true
		}
	}
	if len(eligible) > 0 {
		report.AvailableMetrics = append([]string(nil), usageBreakdownMetrics(filter.Dimension)...)
	}
	items := make(map[string]*domain.UsageBreakdownItem)
	hasCurrentData := false
	for _, bucket := range m.usage {
		instance, exists := eligible[bucket.InstanceID]
		if !exists || bucket.TenantKey != "" || bucket.SourceStream != expectedSource {
			continue
		}
		inCurrent := bucket.BucketEnd.After(filter.From) && bucket.BucketStart.Before(filter.To)
		inPrevious := bucket.BucketEnd.After(filter.PreviousFrom) && bucket.BucketStart.Before(filter.PreviousTo)
		if !inCurrent && !inPrevious {
			continue
		}
		value := usageBreakdownDimension(bucket, filter.Dimension)
		if !hasUsageBreakdownDimension(filter.Dimension, value) {
			continue
		}
		key := bucket.InstanceID + "\x00" + value
		item := items[key]
		if item == nil {
			item = &domain.UsageBreakdownItem{
				InstanceID:       instance.ID,
				InstanceName:     instance.Name,
				Kind:             instance.Kind,
				DimensionValue:   value,
				AvailableMetrics: []string{},
			}
			if filter.Dimension == "channel" {
				if resource, ok := m.resources[memoryResourceKey(instance.ID, "channel", value)]; ok {
					item.Label = resource.DisplayName
				}
			}
			items[key] = item
		}
		for _, metric := range bucket.AvailableMetrics {
			if isSafeUsageBreakdownMetric(filter.Dimension, metric) {
				item.AvailableMetrics = append(item.AvailableMetrics, metric)
			}
		}
		if inCurrent {
			hasCurrentData = true
			item.CurrentBuckets++
			addBreakdownMetricSet(&item.Current, bucket)
		}
		if inPrevious {
			item.PreviousBuckets++
			addBreakdownMetricSet(&item.Previous, bucket)
		}
	}
	for _, item := range items {
		report.Items = append(report.Items, *item)
	}
	switch {
	case hasCurrentData:
		report.State = "available"
	case hasSuccessfulCollection:
		report.State = "supported_no_data"
	}
	finalizeUsageBreakdown(&report, filter)
	return report, nil
}

// managedUsageTargetLocked reports whether an enabled management relationship
// assigns this instance's usage authority to its CPAMP source.
func (m *Memory) managedUsageTargetLocked(instanceID string) bool {
	for _, relation := range m.topologyRelations {
		if relation.Enabled && relation.Type == domain.TopologyRelationManages && relation.TargetInstanceID == instanceID {
			return true
		}
	}
	return false
}

func addBreakdownMetricSet(target *domain.UsageMetricSet, bucket domain.UsageBucket) {
	target.Requests += bucket.Requests
	target.Attempts += bucket.Attempts
	target.Successes += bucket.Successes
	target.Errors += bucket.Errors
	target.TotalTokens += bucket.TotalTokens
	target.CostMicrounits += bucket.CostMicrounits
}

func addUsageMetricSet(target *domain.UsageMetricSet, bucket domain.UsageBucket) {
	target.Requests += bucket.Requests
	target.Attempts += bucket.Attempts
	target.Successes += bucket.Successes
	target.Errors += bucket.Errors
	target.InputTokens += bucket.InputTokens
	target.OutputTokens += bucket.OutputTokens
	target.CachedTokens += bucket.CachedTokens
	target.TotalTokens += usageTotalTokens(bucket)
	target.CostMicrounits += bucket.CostMicrounits
}

func addUsageLayerSummary(target *domain.UsageLayerSummary, bucket domain.UsageBucket) {
	target.Requests += bucket.Requests
	target.Attempts += bucket.Attempts
	target.Successes += bucket.Successes
	target.Errors += bucket.Errors
	target.InputTokens += bucket.InputTokens
	target.OutputTokens += bucket.OutputTokens
	target.CachedTokens += bucket.CachedTokens
	target.TotalTokens += usageTotalTokens(bucket)
	target.CostMicrounits += bucket.CostMicrounits
	if bucket.Currency != "" {
		target.Currency = bucket.Currency
	}
}

func addUsagePoint(target *domain.UsagePoint, bucket domain.UsageBucket) {
	if bucket.MeasurementLayer == domain.MeasurementEdge {
		target.EdgeRequests += bucket.Requests
	} else {
		target.UpstreamAttempts += bucket.Attempts
	}
	target.Errors += bucket.Errors
	target.InputTokens += bucket.InputTokens
	target.OutputTokens += bucket.OutputTokens
	target.CachedTokens += bucket.CachedTokens
	target.TotalTokens += usageTotalTokens(bucket)
	target.CostMicrounits += bucket.CostMicrounits
}

func usageTotalTokens(bucket domain.UsageBucket) int64 {
	if hasString(bucket.AvailableMetrics, "total_tokens") || bucket.TotalTokens != 0 {
		return bucket.TotalTokens
	}
	return bucket.InputTokens + bucket.OutputTokens + bucket.CachedTokens
}

func uniqueSortedStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			seen[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func hasString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func cloneTimePointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copyValue := *value
	return &copyValue
}

func cloneRunSummary(value *domain.CollectionRunSummary) *domain.CollectionRunSummary {
	if value == nil {
		return nil
	}
	copyValue := *value
	copyValue.FinishedAt = cloneTimePointer(value.FinishedAt)
	return &copyValue
}
