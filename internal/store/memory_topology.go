package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) ListTopologyRelations(_ context.Context) ([]domain.TopologyRelation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.TopologyRelation, 0, len(m.topologyRelations))
	for _, relation := range m.topologyRelations {
		result = append(result, cloneTopologyRelation(relation))
	}
	sortTopologyRelations(result)
	return result, nil
}

func (m *Memory) GetTopologyRelation(_ context.Context, id string) (domain.TopologyRelation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	relation, exists := m.topologyRelations[id]
	if !exists {
		return domain.TopologyRelation{}, ErrNotFound
	}
	return cloneTopologyRelation(relation), nil
}

func (m *Memory) CreateTopologyRelation(_ context.Context, relation domain.TopologyRelation) (domain.TopologyRelation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.topologyRelations[relation.ID]; exists || m.topologyRelationExistsLocked(relation, "") {
		return domain.TopologyRelation{}, ErrConflict
	}
	m.enrichTopologyRelationLocked(&relation)
	m.topologyRelations[relation.ID] = cloneTopologyRelation(relation)
	return cloneTopologyRelation(relation), nil
}

func (m *Memory) UpdateTopologyRelation(_ context.Context, relation domain.TopologyRelation) (domain.TopologyRelation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.topologyRelations[relation.ID]
	if !exists {
		return domain.TopologyRelation{}, ErrNotFound
	}
	current.Enabled = relation.Enabled
	current.TrafficSharePercent = relation.TrafficSharePercent
	current.Notes = relation.Notes
	current.UpdatedAt = relation.UpdatedAt
	m.enrichTopologyRelationLocked(&current)
	m.topologyRelations[relation.ID] = cloneTopologyRelation(current)
	return cloneTopologyRelation(current), nil
}

func (m *Memory) DeleteTopologyRelation(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.topologyRelations[id]; !exists {
		return ErrNotFound
	}
	delete(m.topologyRelations, id)
	return nil
}

func (m *Memory) GetTopologySnapshot(ctx context.Context, filter domain.TopologyFilter) (domain.TopologySnapshot, error) {
	instances, err := m.ListInstances(ctx)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	relations, err := m.ListTopologyRelations(ctx)
	if err != nil {
		return domain.TopologySnapshot{}, err
	}
	streams, err := m.ListCollectionStreams(ctx, domain.CollectionStreamFilter{})
	if err != nil {
		return domain.TopologySnapshot{}, err
	}

	instanceByID := make(map[string]domain.Instance, len(instances))
	for _, instance := range instances {
		instanceByID[instance.ID] = instance
	}
	resourceStreamByInstance := make(map[string]*domain.CollectionStreamStatus)
	for index := range streams {
		if streams[index].Stream == domain.CollectionStreamResources {
			value := streams[index]
			resourceStreamByInstance[value.InstanceID] = &value
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	channels := make([]domain.ExternalResource, 0)
	capacityByInstance := make(map[string]*domain.TopologyCapacity)
	resourceKinds := make(map[string]map[string]struct{})
	for _, instance := range instances {
		if instance.MeasurementLayer == domain.MeasurementUpstream {
			capacityByInstance[instance.ID] = &domain.TopologyCapacity{
				InstanceID: instance.ID, InstanceName: instance.Name, Kind: instance.Kind, ResourceKinds: []string{},
			}
			resourceKinds[instance.ID] = make(map[string]struct{})
		}
	}
	channelByExternalID := make(map[string]string)
	for _, stored := range m.resources {
		resource := cloneResource(stored)
		instance, exists := instanceByID[resource.InstanceID]
		if !exists || resource.DeletedAt != nil {
			continue
		}
		resource.Assessment = assessResource(resource, resourceStreamByInstance[resource.InstanceID], time.Now().UTC())
		if instance.Kind == domain.PlatformNewAPI && resource.Kind == "channel" {
			channels = append(channels, resource)
			channelByExternalID[resource.InstanceID+"\x00"+resource.ExternalID] = resource.ID
		}
		capacity := capacityByInstance[resource.InstanceID]
		if capacity == nil {
			continue
		}
		capacity.TotalResources++
		resourceKinds[resource.InstanceID][resource.Kind] = struct{}{}
		switch resource.Assessment.Availability {
		case "available":
			capacity.AvailableResources++
		case "unavailable":
			capacity.UnavailableResources++
		default:
			capacity.UnknownResources++
		}
		if resource.Assessment.NeedsAttention {
			capacity.AttentionResources++
		}
	}

	capacities := make([]domain.TopologyCapacity, 0, len(capacityByInstance))
	for instanceID, capacity := range capacityByInstance {
		for kind := range resourceKinds[instanceID] {
			capacity.ResourceKinds = append(capacity.ResourceKinds, kind)
		}
		sort.Strings(capacity.ResourceKinds)
		capacities = append(capacities, *capacity)
	}
	sort.Slice(capacities, func(i, j int) bool { return capacities[i].InstanceName < capacities[j].InstanceName })
	sort.Slice(channels, func(i, j int) bool {
		if channels[i].InstanceID != channels[j].InstanceID {
			return channels[i].InstanceID < channels[j].InstanceID
		}
		return strings.ToLower(channels[i].DisplayName) < strings.ToLower(channels[j].DisplayName)
	})

	usageByKey := make(map[string]*domain.TopologyUsageSlice)
	for _, bucket := range m.usage {
		if bucket.TenantKey != "" || !bucket.BucketEnd.After(filter.From) || !bucket.BucketStart.Before(filter.To) {
			continue
		}
		resourceID := ""
		if bucket.SourceStream == "usage_dimensions" {
			externalID, _ := bucket.Dimensions["channelExternalId"].(string)
			resourceID = channelByExternalID[bucket.InstanceID+"\x00"+strings.TrimSpace(externalID)]
			if resourceID == "" {
				continue
			}
		} else if bucket.Model != "" || bucket.ResourceID != "" {
			continue
		}
		key := bucket.InstanceID + "\x00" + resourceID
		slice := usageByKey[key]
		if slice == nil {
			slice = &domain.TopologyUsageSlice{InstanceID: bucket.InstanceID, ResourceID: resourceID, Layer: bucket.MeasurementLayer}
			usageByKey[key] = slice
		}
		addTopologyUsageMetrics(&slice.Metrics, bucket.Requests, bucket.Attempts, bucket.Successes, bucket.Errors, bucket.InputTokens, bucket.OutputTokens, bucket.CachedTokens, bucket.TotalTokens, bucket.CostMicrounits)
		slice.AvailableMetrics = sortedUniqueStrings(append(slice.AvailableMetrics, bucket.AvailableMetrics...))
		slice.BucketCount++
		if slice.LastBucketAt == nil || bucket.BucketEnd.After(*slice.LastBucketAt) {
			value := bucket.BucketEnd
			slice.LastBucketAt = &value
		}
	}
	usage := make([]domain.TopologyUsageSlice, 0, len(usageByKey))
	for _, slice := range usageByKey {
		usage = append(usage, *slice)
	}
	sort.Slice(usage, func(i, j int) bool {
		if usage[i].InstanceID != usage[j].InstanceID {
			return usage[i].InstanceID < usage[j].InstanceID
		}
		return usage[i].ResourceID < usage[j].ResourceID
	})
	return domain.TopologySnapshot{
		Instances: instances, Relations: relations, EdgeChannels: channels, Capacities: capacities, Streams: streams, Usage: usage,
	}, nil
}

func (m *Memory) topologyRelationExistsLocked(relation domain.TopologyRelation, exceptID string) bool {
	for id, current := range m.topologyRelations {
		if id == exceptID {
			continue
		}
		if current.Type == relation.Type && current.SourceInstanceID == relation.SourceInstanceID &&
			current.TargetInstanceID == relation.TargetInstanceID && current.SourceResourceID == relation.SourceResourceID {
			return true
		}
	}
	return false
}

func (m *Memory) enrichTopologyRelationLocked(relation *domain.TopologyRelation) {
	if source, exists := m.instances[relation.SourceInstanceID]; exists {
		relation.SourceInstanceName = source.Name
		relation.SourceKind = source.Kind
	}
	if target, exists := m.instances[relation.TargetInstanceID]; exists {
		relation.TargetInstanceName = target.Name
		relation.TargetKind = target.Kind
	}
	if relation.SourceResourceID != "" {
		for _, resource := range m.resources {
			if resource.ID == relation.SourceResourceID {
				relation.SourceResourceName = resource.DisplayName
				relation.SourceResourceKind = resource.Kind
				break
			}
		}
	}
}

func cloneTopologyRelation(value domain.TopologyRelation) domain.TopologyRelation { return value }

func sortTopologyRelations(values []domain.TopologyRelation) {
	sort.Slice(values, func(i, j int) bool {
		if values[i].Type != values[j].Type {
			return values[i].Type < values[j].Type
		}
		if values[i].SourceInstanceName != values[j].SourceInstanceName {
			return values[i].SourceInstanceName < values[j].SourceInstanceName
		}
		if values[i].SourceResourceName != values[j].SourceResourceName {
			return values[i].SourceResourceName < values[j].SourceResourceName
		}
		return values[i].TargetInstanceName < values[j].TargetInstanceName
	})
}

func addTopologyUsageMetrics(target *domain.UsageMetricSet, requests, attempts, successes, failures, input, output, cached, total, cost int64) {
	target.Requests += requests
	target.Attempts += attempts
	target.Successes += successes
	target.Errors += failures
	target.InputTokens += input
	target.OutputTokens += output
	target.CachedTokens += cached
	target.TotalTokens += total
	target.CostMicrounits += cost
}
