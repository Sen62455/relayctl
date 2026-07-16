package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) ListRequestObservations(_ context.Context, filter domain.RequestObservationFilter) ([]domain.RequestObservation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.RequestObservation, 0)
	for _, observation := range m.requestObservations {
		if filter.InstanceID != "" && observation.InstanceID != filter.InstanceID {
			continue
		}
		if !filter.From.IsZero() && observation.OccurredAt.Before(filter.From) {
			continue
		}
		if !filter.To.IsZero() && !observation.OccurredAt.Before(filter.To) {
			continue
		}
		copy := cloneRequestObservation(observation)
		if instance, ok := m.instances[observation.InstanceID]; ok {
			copy.InstanceName = instance.Name
			copy.Kind = instance.Kind
			copy.MeasurementLayer = instance.MeasurementLayer
		}
		result = append(result, copy)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].OccurredAt.Equal(result[j].OccurredAt) {
			return result[i].ID < result[j].ID
		}
		return result[i].OccurredAt.Before(result[j].OccurredAt)
	})
	return result, nil
}

func (m *Memory) ListRequestRollups(context.Context, domain.RequestObservationFilter) ([]domain.RequestRollupHourly, error) {
	return []domain.RequestRollupHourly{}, nil
}

func (m *Memory) GetSLOPolicy(context.Context) (domain.SLOPolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sloPolicy, nil
}

func (m *Memory) UpdateSLOPolicy(_ context.Context, policy domain.SLOPolicy) (domain.SLOPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	policy.ID = "global"
	policy.Name = strings.TrimSpace(policy.Name)
	if policy.Name == "" {
		policy.Name = "统一请求可用性 SLO"
	}
	policy.Provisional = false
	policy.UpdatedAt = nonZeroTime(policy.UpdatedAt)
	m.sloPolicy = policy
	return policy, nil
}

func (m *Memory) upsertRequestObservationsLocked(instanceID string, observations []domain.RequestObservation) {
	for _, observation := range observations {
		key := requestObservationKey(instanceID, observation.Source, observation.SourceKey)
		current, exists := m.requestObservations[key]
		if exists {
			observation.ID = current.ID
		} else {
			m.requestSequence++
			observation.ID = m.requestSequence
		}
		observation.InstanceID = instanceID
		m.requestObservations[key] = cloneRequestObservation(observation)
	}
}

func (m *Memory) pruneRequestObservationsLocked(instanceID string, before time.Time) {
	for key, observation := range m.requestObservations {
		if observation.InstanceID == instanceID && observation.OccurredAt.Before(before) {
			delete(m.requestObservations, key)
		}
	}
}

func requestObservationKey(instanceID, source, sourceKey string) string {
	return instanceID + "\x00" + source + "\x00" + sourceKey
}

func cloneRequestObservation(observation domain.RequestObservation) domain.RequestObservation {
	observation.Dimensions = cloneMap(observation.Dimensions)
	if observation.LatencyMS != nil {
		value := *observation.LatencyMS
		observation.LatencyMS = &value
	}
	if observation.TTFTMS != nil {
		value := *observation.TTFTMS
		observation.TTFTMS = &value
	}
	return observation
}
