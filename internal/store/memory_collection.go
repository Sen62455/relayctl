package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) ScheduleCollections(_ context.Context, id string, streams []string, nextRun time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.instances[id]; !exists {
		return ErrNotFound
	}
	normalized, err := normalizeCollectionStreams(streams)
	if err != nil {
		return err
	}
	nextRun = nonZeroTime(nextRun)
	for _, stream := range normalized {
		key := collectorKey(id, stream)
		state := m.collectors[key]
		state.enabled = true
		if state.nextRun.IsZero() || nextRun.Before(state.nextRun) {
			state.nextRun = nextRun
		}
		m.collectors[key] = state
	}
	return nil
}

func (m *Memory) CompleteDataCollection(_ context.Context, completion domain.DataCollectionCompletion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, exists := m.instances[completion.Job.InstanceID]
	if !exists {
		return ErrNotFound
	}
	stream := completion.Job.Stream
	if stream != domain.CollectionStreamResources && stream != domain.CollectionStreamUsage && stream != domain.CollectionStreamRequests {
		return ErrConflict
	}
	if completion.Requests != nil {
		if err := validateRequestObservations(completion.Requests.Observations); err != nil {
			return err
		}
	}
	key := collectorKey(completion.Job.InstanceID, stream)
	state, exists := m.collectors[key]
	if !exists || state.leaseOwner != completion.Worker || !state.leaseUntil.After(time.Now().UTC()) {
		return ErrLeaseLost
	}
	finishedAt := nonZeroTime(completion.FinishedAt)
	state.leaseOwner = ""
	state.leaseUntil = time.Time{}
	if completion.Canceled {
		state.nextRun = finishedAt
		m.collectors[key] = state
		return nil
	}
	if instance.ConfigRevision != completion.Job.ExpectedConfigRevision {
		state.failureCount = 0
		state.lastErrorCode = ""
		state.nextRun = finishedAt
		state.latestRun = memoryRunSummary("not_modified", completion.StartedAt, completion.FinishedAt, 0, "stale_configuration")
		m.collectors[key] = state
		return nil
	}
	if completion.CollectorError != "" {
		state.failureCount++
		state.lastErrorCode = "collector_error"
		state.nextRun = finishedAt.Add(collectorBackoff(state.failureCount))
		state.latestRun = memoryRunSummary("failed", completion.StartedAt, completion.FinishedAt, 0, "collector_error")
		m.collectors[key] = state
		return nil
	}

	usageSnapshotDeletes := 0
	switch stream {
	case domain.CollectionStreamResources:
		if completion.Resources == nil {
			return ErrConflict
		}
		state.etag = completion.Resources.ETag
		if !completion.Resources.NotModified {
			if err := m.replaceResourceSnapshotLocked(instance.ID, *completion.Resources); err != nil {
				return err
			}
		}
	case domain.CollectionStreamUsage:
		if completion.Usage == nil {
			return ErrConflict
		}
		state.etag = completion.Usage.ETag
		if !completion.Usage.NotModified {
			snapshotPlans, err := prepareUsageSnapshotPlans(*completion.Usage)
			if err != nil {
				return err
			}
			usageSnapshotDeletes = m.replaceUsageSnapshotsLocked(instance.ID, snapshotPlans)
			m.upsertUsageBucketsLocked(instance.ID, completion.Usage.Buckets)
		}
	case domain.CollectionStreamRequests:
		if completion.Requests == nil {
			return ErrConflict
		}
		state.cursor = append(state.cursor[:0], completion.Requests.Cursor...)
		m.upsertRequestObservationsLocked(instance.ID, completion.Requests.Observations)
		m.pruneRequestObservationsLocked(instance.ID, finishedAt.AddDate(0, 0, -30))
	}
	state.failureCount = 0
	state.lastErrorCode = ""
	state.nextRun = finishedAt.Add(collectionDelay(stream, instance.CollectionIntervalS))
	state.lastSuccess = &finishedAt
	rowsWritten := 0
	status := "succeeded"
	if stream == domain.CollectionStreamResources && completion.Resources != nil {
		rowsWritten = len(completion.Resources.Resources)
		if completion.Resources.NotModified {
			status = "not_modified"
		}
	}
	if stream == domain.CollectionStreamUsage && completion.Usage != nil {
		rowsWritten = len(completion.Usage.Buckets) + usageSnapshotDeletes
		if completion.Usage.NotModified {
			status = "not_modified"
		}
	}
	if stream == domain.CollectionStreamRequests && completion.Requests != nil {
		rowsWritten = len(completion.Requests.Observations)
	}
	state.latestRun = memoryRunSummary(status, completion.StartedAt, completion.FinishedAt, rowsWritten, "")
	m.collectors[key] = state
	return nil
}

func (m *Memory) ListResources(_ context.Context, filter domain.ResourceFilter) (domain.ResourcePage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	records := make([]resourceRecord, 0, len(m.resources))
	for _, resource := range m.resources {
		instance, exists := m.instances[resource.InstanceID]
		if !exists {
			continue
		}
		var stream *domain.CollectionStreamStatus
		if state, ok := m.collectors[collectorKey(resource.InstanceID, domain.CollectionStreamResources)]; ok {
			value := memoryCollectionStreamStatus(instance, domain.CollectionStreamResources, state, time.Now().UTC())
			stream = &value
		}
		records = append(records, resourceRecord{resource: cloneResource(resource), instance: cloneInstance(instance), stream: stream})
	}
	return buildResourcePage(records, filter, time.Now().UTC()), nil
}

func (m *Memory) ListUsageBuckets(_ context.Context, filter domain.UsageFilter) ([]domain.UsageBucket, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	buckets := make([]domain.UsageBucket, 0)
	for _, bucket := range m.usage {
		if bucket.TenantKey != "" {
			continue
		}
		if filter.InstanceID != "" && bucket.InstanceID != filter.InstanceID {
			continue
		}
		if filter.Layer != "" && bucket.MeasurementLayer != filter.Layer {
			continue
		}
		if !bucket.BucketEnd.After(filter.From) || !bucket.BucketStart.Before(filter.To) {
			continue
		}
		buckets = append(buckets, cloneUsageBucket(bucket))
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].BucketStart.Equal(buckets[j].BucketStart) {
			return buckets[i].SourceKey < buckets[j].SourceKey
		}
		return buckets[i].BucketStart.Before(buckets[j].BucketStart)
	})
	return buckets, nil
}

func (m *Memory) replaceResourceSnapshotLocked(instanceID string, collection domain.ResourceCollection) error {
	kinds := collection.ResourceKinds()
	if len(kinds) == 0 {
		return ErrConflict
	}
	allowedKinds := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		allowedKinds[kind] = struct{}{}
	}
	collectedAt := probeTime(collection.CollectedAt, time.Now().UTC())
	seen := make(map[string]struct{}, len(collection.Resources))
	for _, resource := range collection.Resources {
		kind := strings.TrimSpace(resource.Kind)
		if _, allowed := allowedKinds[kind]; !allowed || strings.TrimSpace(resource.ExternalID) == "" {
			return ErrConflict
		}
		key := memoryResourceKey(instanceID, kind, resource.ExternalID)
		seen[key] = struct{}{}
		current, exists := m.resources[key]
		if !exists {
			current.ID = memoryResourceID(key)
			current.InstanceID = instanceID
			current.Kind = kind
			current.ExternalID = resource.ExternalID
			current.FirstSeenAt = collectedAt
		}
		current.DisplayName = resource.DisplayName
		current.Status = resource.Status
		current.Attributes = cloneMap(resource.Attributes)
		current.LastSeenAt = collectedAt
		current.DeletedAt = nil
		m.resources[key] = current
	}
	for key, resource := range m.resources {
		if resource.InstanceID != instanceID || resource.DeletedAt != nil {
			continue
		}
		if _, covered := allowedKinds[resource.Kind]; !covered {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		deletedAt := collectedAt
		resource.DeletedAt = &deletedAt
		m.resources[key] = resource
	}
	return nil
}

func (m *Memory) upsertUsageBucketsLocked(instanceID string, buckets []domain.UsageBucket) {
	for _, bucket := range buckets {
		key := memoryUsageKey(instanceID, bucket.SourceStream, bucket.SourceKey)
		current, exists := m.usage[key]
		if !exists {
			m.usageSequence++
			current.ID = m.usageSequence
		} else if bucket.MergeMaxCounters {
			bucket.Requests = max(current.Requests, bucket.Requests)
			bucket.Attempts = max(current.Attempts, bucket.Attempts)
			bucket.Successes = max(current.Successes, bucket.Successes)
			bucket.Errors = max(current.Errors, bucket.Errors)
			bucket.InputTokens = max(current.InputTokens, bucket.InputTokens)
			bucket.OutputTokens = max(current.OutputTokens, bucket.OutputTokens)
			bucket.CachedTokens = max(current.CachedTokens, bucket.CachedTokens)
			bucket.TotalTokens = max(current.TotalTokens, bucket.TotalTokens)
			bucket.ChargeMicrounits = max(current.ChargeMicrounits, bucket.ChargeMicrounits)
			bucket.CostMicrounits = max(current.CostMicrounits, bucket.CostMicrounits)
		}
		bucket.ID = current.ID
		bucket.InstanceID = instanceID
		m.usage[key] = cloneUsageBucket(bucket)
	}
}

func (m *Memory) replaceUsageSnapshotsLocked(instanceID string, plans []usageSnapshotPlan) int {
	deleted := 0
	for _, plan := range plans {
		for key, bucket := range m.usage {
			if bucket.InstanceID != instanceID || bucket.SourceStream != plan.sourceStream || bucket.BucketStart.Before(plan.from) || !bucket.BucketStart.Before(plan.to) {
				continue
			}
			if _, keep := plan.sourceKeySet[bucket.SourceKey]; keep {
				continue
			}
			delete(m.usage, key)
			deleted++
		}
	}
	return deleted
}

func memoryResourceKey(instanceID, kind, externalID string) string {
	return instanceID + "\x00" + kind + "\x00" + externalID
}

func memoryResourceID(key string) string {
	value := sha256.Sum256([]byte(key))
	value[6] = (value[6] & 0x0f) | 0x50
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
}

func memoryUsageKey(instanceID, stream, sourceKey string) string {
	return instanceID + "\x00" + stream + "\x00" + sourceKey
}

func cloneResource(resource domain.ExternalResource) domain.ExternalResource {
	resource.Attributes = cloneMap(resource.Attributes)
	resource.Assessment.Reasons = append([]string{}, resource.Assessment.Reasons...)
	if resource.DeletedAt != nil {
		value := *resource.DeletedAt
		resource.DeletedAt = &value
	}
	return resource
}

func cloneUsageBucket(bucket domain.UsageBucket) domain.UsageBucket {
	bucket.SourceNativeUnits = cloneMap(bucket.SourceNativeUnits)
	bucket.QualityFlags = cloneMap(bucket.QualityFlags)
	bucket.Dimensions = cloneMap(bucket.Dimensions)
	bucket.AvailableMetrics = append([]string(nil), bucket.AvailableMetrics...)
	return bucket
}

func cloneMap(value map[string]any) map[string]any {
	result := make(map[string]any, len(value))
	for key, item := range value {
		result[key] = item
	}
	return result
}
