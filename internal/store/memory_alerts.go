package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

var defaultAlertRules = []domain.AlertRule{
	{ID: "00000000-0000-4000-9000-000000000901", Name: "实例离线", Type: domain.AlertRuleInstanceDown, Severity: domain.AlertSeverityCritical, Enabled: true, Builtin: true},
	{ID: "00000000-0000-4000-9000-000000000902", Name: "采集数据陈旧", Type: domain.AlertRuleCollectorStale, Severity: domain.AlertSeverityWarning, Enabled: true, Builtin: true, StaleAfterSeconds: 900},
	{ID: "00000000-0000-4000-9000-000000000903", Name: "资源不可用", Type: domain.AlertRuleResourceUnavailable, Severity: domain.AlertSeverityWarning, Enabled: true, Builtin: true, Threshold: 1},
	{ID: "00000000-0000-4000-9000-000000000904", Name: "连续采集失败", Type: domain.AlertRuleCollectionFailures, Severity: domain.AlertSeverityCritical, Enabled: true, Builtin: true, ConsecutiveFailures: 3},
	{ID: "00000000-0000-4000-9000-000000000905", Name: "每日用量阈值", Type: domain.AlertRuleUsageThreshold, Severity: domain.AlertSeverityWarning, Builtin: true, Metric: "requests", Threshold: 1_000_000, WindowSeconds: 86_400},
	{ID: "00000000-0000-4000-9000-000000000906", Name: "月度成本预算", Type: domain.AlertRuleCostBudget, Severity: domain.AlertSeverityCritical, Builtin: true, Threshold: 100, WindowSeconds: 2_592_000},
}

func (m *Memory) seedAlertRules(now time.Time) {
	for _, rule := range defaultAlertRules {
		rule.CreatedAt = now
		rule.UpdatedAt = now
		m.alertRules[rule.ID] = rule
	}
}

func (m *Memory) ListAlertRules(_ context.Context) ([]domain.AlertRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rules := make([]domain.AlertRule, 0, len(m.alertRules))
	for _, rule := range m.alertRules {
		if rule.DeletedAt != nil {
			continue
		}
		if instance, ok := m.instances[rule.InstanceID]; ok {
			rule.InstanceName = instance.Name
		}
		rules = append(rules, cloneAlertRule(rule))
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Builtin != rules[j].Builtin {
			return rules[i].Builtin
		}
		if rules[i].Type != rules[j].Type {
			return rules[i].Type < rules[j].Type
		}
		return rules[i].Name < rules[j].Name
	})
	return rules, nil
}

func (m *Memory) GetAlertRule(_ context.Context, id string) (domain.AlertRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rule, ok := m.alertRules[id]
	if !ok || rule.DeletedAt != nil {
		return domain.AlertRule{}, ErrNotFound
	}
	if instance, ok := m.instances[rule.InstanceID]; ok {
		rule.InstanceName = instance.Name
	}
	return cloneAlertRule(rule), nil
}

func (m *Memory) CreateAlertRule(_ context.Context, rule domain.AlertRule) (domain.AlertRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.alertRules[rule.ID]; exists {
		return domain.AlertRule{}, ErrConflict
	}
	if rule.InstanceID != "" {
		if _, exists := m.instances[rule.InstanceID]; !exists {
			return domain.AlertRule{}, ErrNotFound
		}
	}
	m.alertRules[rule.ID] = cloneAlertRule(rule)
	return cloneAlertRule(rule), nil
}

func (m *Memory) UpdateAlertRule(_ context.Context, rule domain.AlertRule) (domain.AlertRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.alertRules[rule.ID]
	if !exists || current.DeletedAt != nil {
		return domain.AlertRule{}, ErrNotFound
	}
	if rule.InstanceID != "" {
		if _, exists := m.instances[rule.InstanceID]; !exists {
			return domain.AlertRule{}, ErrNotFound
		}
	}
	rule.CreatedAt = current.CreatedAt
	rule.Builtin = current.Builtin
	rule.Type = current.Type
	m.alertRules[rule.ID] = cloneAlertRule(rule)
	return cloneAlertRule(rule), nil
}

func (m *Memory) ArchiveAlertRule(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rule, exists := m.alertRules[id]
	if !exists || rule.DeletedAt != nil {
		return ErrNotFound
	}
	rule.Enabled = false
	rule.UpdatedAt = at
	rule.DeletedAt = cloneTimePointer(&at)
	m.alertRules[id] = rule
	return nil
}

func (m *Memory) ListResourceRiskGroups(_ context.Context, instanceID, kind string, sampleLimit int) ([]domain.ResourceRiskGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if sampleLimit <= 0 {
		sampleLimit = 3
	}
	type groupKey struct{ instanceID, kind string }
	groups := map[groupKey]*domain.ResourceRiskGroup{}
	now := time.Now().UTC()
	for _, resource := range m.resources {
		if resource.DeletedAt != nil || (instanceID != "" && resource.InstanceID != instanceID) || (kind != "" && resource.Kind != kind) {
			continue
		}
		instance, ok := m.instances[resource.InstanceID]
		if !ok {
			continue
		}
		var stream *domain.CollectionStreamStatus
		if state, ok := m.collectors[collectorKey(resource.InstanceID, domain.CollectionStreamResources)]; ok {
			value := memoryCollectionStreamStatus(instance, domain.CollectionStreamResources, state, now)
			stream = &value
		}
		resource.Assessment = assessResource(resource, stream, now)
		if resource.Assessment.Availability != "unavailable" {
			continue
		}
		key := groupKey{resource.InstanceID, resource.Kind}
		group := groups[key]
		if group == nil {
			group = &domain.ResourceRiskGroup{InstanceID: resource.InstanceID, InstanceName: instance.Name, Kind: resource.Kind, Samples: []domain.ExternalResource{}}
			groups[key] = group
		}
		group.Count++
		if len(group.Samples) < sampleLimit {
			group.Samples = append(group.Samples, cloneResource(resource))
		}
	}
	result := make([]domain.ResourceRiskGroup, 0, len(groups))
	for _, group := range groups {
		sort.Slice(group.Samples, func(i, j int) bool { return group.Samples[i].DisplayName < group.Samples[j].DisplayName })
		result = append(result, *group)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Count != result[j].Count {
			return result[i].Count > result[j].Count
		}
		if result[i].InstanceName != result[j].InstanceName {
			return result[i].InstanceName < result[j].InstanceName
		}
		return result[i].Kind < result[j].Kind
	})
	return result, nil
}

func (m *Memory) ReconcileAlertSignals(_ context.Context, evaluatedRuleIDs []string, signals []domain.AlertSignal, now time.Time) ([]domain.AlertIncident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	evaluated := make(map[string]bool, len(evaluatedRuleIDs))
	for _, id := range evaluatedRuleIDs {
		evaluated[id] = true
	}
	activeByFingerprint := map[string]string{}
	for id, incident := range m.incidents {
		if incident.Status == domain.AlertIncidentResolved {
			continue
		}
		if incident.Status == domain.AlertIncidentSilenced && incident.SilencedUntil != nil && !incident.SilencedUntil.After(now) {
			if incident.AcknowledgedAt != nil {
				incident.Status = domain.AlertIncidentAcknowledged
			} else {
				incident.Status = domain.AlertIncidentOpen
			}
			incident.SilencedUntil = nil
			incident.SilencedBy = ""
			incident.UpdatedAt = now
			m.incidents[id] = incident
			m.appendTimelineLocked(id, "unsilenced", "system", "静默期已结束，告警重新进入待处理队列", nil, now)
		}
		activeByFingerprint[incident.Fingerprint] = id
	}

	byFingerprint := make(map[string]domain.AlertSignal, len(signals))
	for _, signal := range signals {
		byFingerprint[signal.Fingerprint] = signal
	}
	fingerprints := make([]string, 0, len(byFingerprint))
	for fingerprint := range byFingerprint {
		fingerprints = append(fingerprints, fingerprint)
	}
	sort.Strings(fingerprints)
	changed := make([]domain.AlertIncident, 0)
	for _, fingerprint := range fingerprints {
		signal := byFingerprint[fingerprint]
		if id, exists := activeByFingerprint[fingerprint]; exists {
			incident := m.incidents[id]
			previousDetail := incident.Detail
			previousTriggeredAt := incident.LastTriggeredAt
			incident.Severity = signal.Severity
			incident.Title = signal.Title
			incident.Detail = signal.Detail
			incident.Value = signal.Value
			incident.Threshold = signal.Threshold
			incident.Context = cloneMap(signal.Context)
			incident.LastTriggeredAt = now
			incident.OccurrenceCount++
			incident.UpdatedAt = now
			m.incidents[id] = incident
			if previousDetail != signal.Detail || previousTriggeredAt.Before(now.Add(-15*time.Minute)) {
				m.appendTimelineLocked(id, "repeated", "system", "告警条件仍然成立", map[string]any{"value": signal.Value, "threshold": signal.Threshold}, now)
			}
			continue
		}
		incident := domain.AlertIncident{
			ID: newMemoryUUID(), RuleID: signal.RuleID, Fingerprint: signal.Fingerprint,
			Severity: signal.Severity, Status: domain.AlertIncidentOpen, Title: signal.Title,
			Detail: signal.Detail, InstanceID: signal.InstanceID, ResourceKind: signal.ResourceKind,
			Value: signal.Value, Threshold: signal.Threshold, Context: cloneMap(signal.Context),
			FirstTriggeredAt: now, LastTriggeredAt: now, OccurrenceCount: 1, UpdatedAt: now,
		}
		m.enrichIncidentLocked(&incident)
		m.incidents[incident.ID] = incident
		activeByFingerprint[fingerprint] = incident.ID
		m.appendTimelineLocked(incident.ID, "opened", "system", "检测到告警条件，事件已创建", map[string]any{"value": signal.Value, "threshold": signal.Threshold}, now)
		m.queueIncidentNotificationsLocked(incident.ID, "opened", now)
		changed = append(changed, cloneAlertIncident(incident))
	}

	for id, incident := range m.incidents {
		if incident.Status == domain.AlertIncidentResolved || !evaluated[incident.RuleID] {
			continue
		}
		if _, active := byFingerprint[incident.Fingerprint]; active {
			continue
		}
		incident.Status = domain.AlertIncidentResolved
		incident.ResolvedAt = cloneTimePointer(&now)
		incident.UpdatedAt = now
		m.incidents[id] = incident
		m.appendTimelineLocked(id, "resolved", "system", "告警条件已恢复", nil, now)
		m.queueIncidentNotificationsLocked(id, "resolved", now)
		changed = append(changed, cloneAlertIncident(incident))
	}
	return changed, nil
}

func (m *Memory) ListAlertIncidents(_ context.Context, filter domain.AlertIncidentFilter) (domain.AlertIncidentPage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := make([]domain.AlertIncident, 0, len(m.incidents))
	for _, incident := range m.incidents {
		m.enrichIncidentLocked(&incident)
		if !alertIncidentMatches(incident, filter) {
			continue
		}
		items = append(items, cloneAlertIncident(incident))
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Status == domain.AlertIncidentResolved && items[j].Status != domain.AlertIncidentResolved {
			return false
		}
		if items[i].Status != domain.AlertIncidentResolved && items[j].Status == domain.AlertIncidentResolved {
			return true
		}
		return items[i].UpdatedAt.After(items[j].UpdatedAt)
	})
	summary := summarizeAlertIncidents(items)
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := max(filter.Offset, 0)
	total := len(items)
	start := min(offset, total)
	end := min(start+limit, total)
	return domain.AlertIncidentPage{
		Items: append([]domain.AlertIncident(nil), items[start:end]...), Summary: summary,
		Pagination: domain.Pagination{Offset: offset, Limit: limit, Total: total, HasMore: end < total},
	}, nil
}

func (m *Memory) GetAlertIncident(_ context.Context, id string) (domain.AlertIncident, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	incident, exists := m.incidents[id]
	if !exists {
		return domain.AlertIncident{}, ErrNotFound
	}
	m.enrichIncidentLocked(&incident)
	return cloneAlertIncident(incident), nil
}

func (m *Memory) ListAlertTimeline(_ context.Context, incidentID string) ([]domain.AlertTimelineEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, exists := m.incidents[incidentID]; !exists {
		return nil, ErrNotFound
	}
	values := append([]domain.AlertTimelineEvent(nil), m.timeline[incidentID]...)
	sort.Slice(values, func(i, j int) bool {
		if values[i].OccurredAt.Equal(values[j].OccurredAt) {
			return values[i].ID > values[j].ID
		}
		return values[i].OccurredAt.After(values[j].OccurredAt)
	})
	for index := range values {
		values[index].Details = cloneMap(values[index].Details)
	}
	return values, nil
}

func (m *Memory) AcknowledgeAlertIncident(_ context.Context, id, actor string, now time.Time) (domain.AlertIncident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	incident, exists := m.incidents[id]
	if !exists {
		return domain.AlertIncident{}, ErrNotFound
	}
	if incident.Status == domain.AlertIncidentResolved {
		return domain.AlertIncident{}, ErrConflict
	}
	incident.AcknowledgedAt = cloneTimePointer(&now)
	incident.AcknowledgedBy = actor
	if incident.Status != domain.AlertIncidentSilenced {
		incident.Status = domain.AlertIncidentAcknowledged
	}
	incident.UpdatedAt = now
	m.incidents[id] = incident
	m.appendTimelineLocked(id, "acknowledged", actor, "告警已确认，等待条件恢复", nil, now)
	m.enrichIncidentLocked(&incident)
	return cloneAlertIncident(incident), nil
}

func (m *Memory) SilenceAlertIncident(_ context.Context, id, actor string, until, now time.Time) (domain.AlertIncident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	incident, exists := m.incidents[id]
	if !exists {
		return domain.AlertIncident{}, ErrNotFound
	}
	if incident.Status == domain.AlertIncidentResolved || !until.After(now) {
		return domain.AlertIncident{}, ErrConflict
	}
	incident.Status = domain.AlertIncidentSilenced
	incident.SilencedUntil = cloneTimePointer(&until)
	incident.SilencedBy = actor
	incident.UpdatedAt = now
	m.incidents[id] = incident
	m.appendTimelineLocked(id, "silenced", actor, "告警通知已静默", map[string]any{"until": until}, now)
	m.enrichIncidentLocked(&incident)
	return cloneAlertIncident(incident), nil
}

func (m *Memory) ResolveAlertIncident(_ context.Context, id, actor string, now time.Time) (domain.AlertIncident, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	incident, exists := m.incidents[id]
	if !exists {
		return domain.AlertIncident{}, ErrNotFound
	}
	if incident.Status == domain.AlertIncidentResolved {
		return domain.AlertIncident{}, ErrConflict
	}
	incident.Status = domain.AlertIncidentResolved
	incident.ResolvedAt = cloneTimePointer(&now)
	incident.UpdatedAt = now
	m.incidents[id] = incident
	m.appendTimelineLocked(id, "resolved", actor, "告警已由操作员标记为恢复", nil, now)
	m.queueIncidentNotificationsLocked(id, "resolved", now)
	m.enrichIncidentLocked(&incident)
	return cloneAlertIncident(incident), nil
}

func (m *Memory) ListNotificationChannels(_ context.Context) ([]domain.NotificationChannel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := make([]domain.NotificationChannel, 0, len(m.channels))
	for _, channel := range m.channels {
		if channel.DeletedAt == nil {
			items = append(items, channel)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func (m *Memory) GetNotificationChannelConfig(_ context.Context, id string) (domain.NotificationChannel, domain.EncryptedCredential, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	channel, exists := m.channels[id]
	if !exists || channel.DeletedAt != nil {
		return domain.NotificationChannel{}, domain.EncryptedCredential{}, ErrNotFound
	}
	config, exists := m.channelConfigs[id]
	if !exists {
		return domain.NotificationChannel{}, domain.EncryptedCredential{}, ErrNotFound
	}
	return channel, cloneCredential(config), nil
}

func (m *Memory) CreateNotificationChannel(_ context.Context, channel domain.NotificationChannel, config domain.EncryptedCredential) (domain.NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.channels[channel.ID]; exists {
		return domain.NotificationChannel{}, ErrConflict
	}
	channel.Configured = true
	m.channels[channel.ID] = channel
	m.channelConfigs[channel.ID] = cloneCredential(config)
	return channel, nil
}

func (m *Memory) UpdateNotificationChannel(_ context.Context, channel domain.NotificationChannel, config *domain.EncryptedCredential) (domain.NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.channels[channel.ID]
	if !exists || current.DeletedAt != nil {
		return domain.NotificationChannel{}, ErrNotFound
	}
	channel.CreatedAt = current.CreatedAt
	channel.Type = current.Type
	channel.Configured = true
	m.channels[channel.ID] = channel
	if config != nil {
		m.channelConfigs[channel.ID] = cloneCredential(*config)
	}
	return channel, nil
}

func (m *Memory) ArchiveNotificationChannel(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	channel, exists := m.channels[id]
	if !exists || channel.DeletedAt != nil {
		return ErrNotFound
	}
	channel.Enabled = false
	channel.DeletedAt = cloneTimePointer(&now)
	channel.UpdatedAt = now
	m.channels[id] = channel
	for deliveryID, delivery := range m.deliveries {
		if delivery.ChannelID == id && (delivery.Status == "pending" || delivery.Status == "sending") {
			delivery.Status = "failed"
			delivery.ErrorCode = "channel_archived"
			delivery.LeaseOwner = ""
			delivery.LeaseUntil = time.Time{}
			delivery.UpdatedAt = now
			m.deliveries[deliveryID] = delivery
		}
	}
	return nil
}

func (m *Memory) QueueTestNotification(_ context.Context, channelID string, now time.Time) (domain.NotificationDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	channel, exists := m.channels[channelID]
	if !exists || channel.DeletedAt != nil {
		return domain.NotificationDelivery{}, ErrNotFound
	}
	delivery := m.newDeliveryLocked("", channel, "test", now)
	return delivery, nil
}

func (m *Memory) ListNotificationDeliveries(_ context.Context, filter domain.NotificationDeliveryFilter) ([]domain.NotificationDelivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := make([]domain.NotificationDelivery, 0, len(m.deliveries))
	for _, delivery := range m.deliveries {
		if filter.Status != "" && delivery.Status != filter.Status || filter.ChannelID != "" && delivery.ChannelID != filter.ChannelID {
			continue
		}
		if channel, ok := m.channels[delivery.ChannelID]; ok {
			delivery.ChannelName = channel.Name
			delivery.ChannelType = channel.Type
		}
		items = append(items, delivery)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.After(items[j].CreatedAt) })
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (m *Memory) ClaimNotificationDeliveries(_ context.Context, worker string, limit int, lease time.Duration) ([]domain.NotificationDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 {
		return []domain.NotificationDelivery{}, nil
	}
	now := time.Now().UTC()
	ids := make([]string, 0, len(m.deliveries))
	for id, delivery := range m.deliveries {
		claimable := delivery.Status == "pending" && !delivery.NextAttemptAt.After(now)
		claimable = claimable || delivery.Status == "sending" && !delivery.LeaseUntil.After(now)
		if claimable {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		return m.deliveries[ids[i]].NextAttemptAt.Before(m.deliveries[ids[j]].NextAttemptAt)
	})
	if len(ids) > limit {
		ids = ids[:limit]
	}
	items := make([]domain.NotificationDelivery, 0, len(ids))
	for _, id := range ids {
		delivery := m.deliveries[id]
		delivery.Status = "sending"
		delivery.AttemptCount++
		delivery.LeaseOwner = worker + ":" + newMemoryUUID()
		delivery.LeaseUntil = now.Add(lease)
		delivery.UpdatedAt = now
		m.deliveries[id] = delivery
		if channel, ok := m.channels[delivery.ChannelID]; ok {
			delivery.ChannelName = channel.Name
			delivery.ChannelType = channel.Type
		}
		items = append(items, delivery)
	}
	return items, nil
}

func (m *Memory) CompleteNotificationDelivery(_ context.Context, completion domain.NotificationDeliveryCompletion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delivery, exists := m.deliveries[completion.DeliveryID]
	if !exists {
		return ErrNotFound
	}
	if delivery.Status != "sending" || delivery.LeaseOwner != completion.Worker {
		return ErrLeaseLost
	}
	delivery.LastAttemptAt = cloneTimePointer(&completion.AttemptedAt)
	delivery.LeaseOwner = ""
	delivery.LeaseUntil = time.Time{}
	delivery.UpdatedAt = completion.AttemptedAt
	if completion.ResponseStatus > 0 {
		value := completion.ResponseStatus
		delivery.ResponseStatus = &value
	}
	if completion.Delivered {
		delivery.Status = "delivered"
		delivery.DeliveredAt = cloneTimePointer(&completion.AttemptedAt)
		delivery.ErrorCode = ""
		if delivery.IncidentID != "" {
			m.appendTimelineLocked(delivery.IncidentID, "notification_delivered", "system", "通知已送达 "+delivery.ChannelName, map[string]any{"channelId": delivery.ChannelID}, completion.AttemptedAt)
		}
	} else if completion.RetryAt != nil {
		delivery.Status = "pending"
		delivery.ErrorCode = completion.ErrorCode
		delivery.NextAttemptAt = *completion.RetryAt
	} else {
		delivery.Status = "failed"
		delivery.ErrorCode = completion.ErrorCode
		if delivery.IncidentID != "" {
			m.appendTimelineLocked(delivery.IncidentID, "notification_failed", "system", "通知投递失败 "+delivery.ChannelName, map[string]any{"channelId": delivery.ChannelID, "errorCode": completion.ErrorCode}, completion.AttemptedAt)
		}
	}
	m.deliveries[delivery.ID] = delivery
	return nil
}

func (m *Memory) appendTimelineLocked(incidentID, eventType, actor, message string, details map[string]any, at time.Time) {
	m.timelineSequence++
	m.timeline[incidentID] = append(m.timeline[incidentID], domain.AlertTimelineEvent{
		ID: m.timelineSequence, IncidentID: incidentID, Type: eventType, Actor: actor,
		Message: message, Details: cloneMap(details), OccurredAt: at,
	})
}

func (m *Memory) enrichIncidentLocked(incident *domain.AlertIncident) {
	if rule, ok := m.alertRules[incident.RuleID]; ok {
		incident.RuleName = rule.Name
		incident.RuleType = rule.Type
	}
	if instance, ok := m.instances[incident.InstanceID]; ok {
		incident.InstanceName = instance.Name
	}
}

func (m *Memory) queueIncidentNotificationsLocked(incidentID, eventType string, now time.Time) {
	incident := m.incidents[incidentID]
	if incident.Status == domain.AlertIncidentSilenced && incident.SilencedUntil != nil && incident.SilencedUntil.After(now) {
		return
	}
	for _, channel := range m.channels {
		if channel.Enabled && channel.DeletedAt == nil {
			m.newDeliveryLocked(incidentID, channel, eventType, now)
		}
	}
}

func (m *Memory) newDeliveryLocked(incidentID string, channel domain.NotificationChannel, eventType string, now time.Time) domain.NotificationDelivery {
	delivery := domain.NotificationDelivery{
		ID: newMemoryUUID(), IncidentID: incidentID, ChannelID: channel.ID, ChannelName: channel.Name,
		ChannelType: channel.Type, EventType: eventType, Status: "pending", NextAttemptAt: now,
		CreatedAt: now, UpdatedAt: now,
	}
	m.deliveries[delivery.ID] = delivery
	return delivery
}

func alertIncidentMatches(incident domain.AlertIncident, filter domain.AlertIncidentFilter) bool {
	switch filter.Status {
	case "active":
		if incident.Status == domain.AlertIncidentResolved {
			return false
		}
	case "", "all":
	default:
		if incident.Status != filter.Status {
			return false
		}
	}
	if filter.Severity != "" && incident.Severity != filter.Severity || filter.RuleType != "" && incident.RuleType != filter.RuleType || filter.InstanceID != "" && incident.InstanceID != filter.InstanceID {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	return query == "" || strings.Contains(strings.ToLower(incident.Title), query) || strings.Contains(strings.ToLower(incident.Detail), query) || strings.Contains(strings.ToLower(incident.InstanceName), query)
}

func summarizeAlertIncidents(items []domain.AlertIncident) domain.AlertIncidentSummary {
	var summary domain.AlertIncidentSummary
	for _, incident := range items {
		switch incident.Status {
		case domain.AlertIncidentOpen:
			summary.Open++
			summary.Active++
		case domain.AlertIncidentAcknowledged:
			summary.Acknowledged++
			summary.Active++
		case domain.AlertIncidentSilenced:
			summary.Silenced++
			summary.Active++
		case domain.AlertIncidentResolved:
			summary.Resolved++
		}
		if incident.Status != domain.AlertIncidentResolved {
			switch incident.Severity {
			case domain.AlertSeverityCritical:
				summary.Critical++
			case domain.AlertSeverityWarning:
				summary.Warning++
			default:
				summary.Info++
			}
		}
	}
	return summary
}

func cloneAlertRule(rule domain.AlertRule) domain.AlertRule {
	rule.DeletedAt = cloneTimePointer(rule.DeletedAt)
	return rule
}

func cloneAlertIncident(incident domain.AlertIncident) domain.AlertIncident {
	incident.Context = cloneMap(incident.Context)
	incident.AcknowledgedAt = cloneTimePointer(incident.AcknowledgedAt)
	incident.SilencedUntil = cloneTimePointer(incident.SilencedUntil)
	incident.ResolvedAt = cloneTimePointer(incident.ResolvedAt)
	return incident
}

func newMemoryUUID() string {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return hex.EncodeToString([]byte(time.Now().UTC().Format(time.RFC3339Nano)))[:32]
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	encoded := hex.EncodeToString(value)
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
}
