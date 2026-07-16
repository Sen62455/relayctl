package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type CreateTopologyRelationInput struct {
	Type                string  `json:"type"`
	SourceInstanceID    string  `json:"sourceInstanceId"`
	SourceResourceID    string  `json:"sourceResourceId,omitempty"`
	TargetInstanceID    string  `json:"targetInstanceId"`
	Enabled             *bool   `json:"enabled,omitempty"`
	TrafficSharePercent float64 `json:"trafficSharePercent,omitempty"`
	Notes               string  `json:"notes,omitempty"`
}

type UpdateTopologyRelationInput struct {
	Enabled             *bool    `json:"enabled,omitempty"`
	TrafficSharePercent *float64 `json:"trafficSharePercent,omitempty"`
	Notes               *string  `json:"notes,omitempty"`
}

func (s *Service) ListTopologyRelations(ctx context.Context) ([]domain.TopologyRelation, error) {
	return s.store.ListTopologyRelations(ctx)
}

func (s *Service) CreateTopologyRelation(ctx context.Context, input CreateTopologyRelationInput) (domain.TopologyRelation, error) {
	now := s.now()
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	share := input.TrafficSharePercent
	if share == 0 || strings.TrimSpace(input.Type) == domain.TopologyRelationManages {
		share = 100
	}
	relation := domain.TopologyRelation{
		ID:                  newID(),
		Type:                strings.TrimSpace(input.Type),
		SourceInstanceID:    strings.TrimSpace(input.SourceInstanceID),
		SourceResourceID:    strings.TrimSpace(input.SourceResourceID),
		TargetInstanceID:    strings.TrimSpace(input.TargetInstanceID),
		Enabled:             enabled,
		TrafficSharePercent: share,
		Notes:               strings.TrimSpace(input.Notes),
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := s.validateTopologyRelation(ctx, relation, ""); err != nil {
		return domain.TopologyRelation{}, err
	}
	return s.store.CreateTopologyRelation(ctx, relation)
}

func (s *Service) UpdateTopologyRelation(ctx context.Context, id string, input UpdateTopologyRelationInput) (domain.TopologyRelation, error) {
	relation, err := s.store.GetTopologyRelation(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.TopologyRelation{}, err
	}
	if input.Enabled != nil {
		relation.Enabled = *input.Enabled
	}
	if input.TrafficSharePercent != nil && relation.Type == domain.TopologyRelationRoutesTo {
		relation.TrafficSharePercent = *input.TrafficSharePercent
	}
	if input.Notes != nil {
		relation.Notes = strings.TrimSpace(*input.Notes)
	}
	relation.UpdatedAt = s.now()
	if err := s.validateTopologyRelation(ctx, relation, relation.ID); err != nil {
		return domain.TopologyRelation{}, err
	}
	return s.store.UpdateTopologyRelation(ctx, relation)
}

func (s *Service) DeleteTopologyRelation(ctx context.Context, id string) error {
	return s.store.DeleteTopologyRelation(ctx, strings.TrimSpace(id))
}

func (s *Service) TopologyReport(ctx context.Context, filter domain.TopologyFilter) (domain.TopologyReport, error) {
	if !filter.From.Before(filter.To) || filter.To.Sub(filter.From) > 366*24*time.Hour {
		return domain.TopologyReport{}, errors.New("topology range must be positive and no longer than 366 days")
	}
	snapshot, err := s.store.GetTopologySnapshot(ctx, filter)
	if err != nil {
		return domain.TopologyReport{}, err
	}
	return buildTopologyReport(snapshot, filter, s.now()), nil
}

func (s *Service) validateTopologyRelation(ctx context.Context, relation domain.TopologyRelation, exceptID string) error {
	if relation.Type != domain.TopologyRelationManages && relation.Type != domain.TopologyRelationRoutesTo {
		return errors.New("topology relation type must be manages or routes_to")
	}
	if relation.SourceInstanceID == "" || relation.TargetInstanceID == "" {
		return errors.New("source and target instances are required")
	}
	if relation.SourceInstanceID == relation.TargetInstanceID {
		return errors.New("source and target instances must be different")
	}
	if relation.TrafficSharePercent <= 0 || relation.TrafficSharePercent > 100 {
		return errors.New("traffic share percent must be greater than 0 and at most 100")
	}
	if len(relation.Notes) > 500 {
		return errors.New("topology relation notes must be at most 500 characters")
	}
	source, err := s.store.GetInstance(ctx, relation.SourceInstanceID)
	if err != nil {
		return fmt.Errorf("source instance: %w", err)
	}
	target, err := s.store.GetInstance(ctx, relation.TargetInstanceID)
	if err != nil {
		return fmt.Errorf("target instance: %w", err)
	}
	switch relation.Type {
	case domain.TopologyRelationManages:
		if source.Kind != domain.PlatformCPAMP || target.Kind != domain.PlatformCLIProxyAPI {
			return errors.New("manages must connect CPA Manager Plus to CLIProxyAPI")
		}
		if relation.SourceResourceID != "" {
			return errors.New("manages cannot use a source resource")
		}
	case domain.TopologyRelationRoutesTo:
		if source.Kind != domain.PlatformNewAPI {
			return errors.New("routes_to source must be a NewAPI instance")
		}
		if target.Kind != domain.PlatformCLIProxyAPI && target.Kind != domain.PlatformSub2API {
			return errors.New("routes_to target must be CLIProxyAPI or Sub2API")
		}
		if relation.SourceResourceID != "" {
			detail, err := s.store.GetResourceDetail(ctx, relation.SourceResourceID)
			if err != nil {
				return fmt.Errorf("source channel: %w", err)
			}
			if detail.Resource.InstanceID != source.ID || detail.Resource.Kind != "channel" || detail.Resource.DeletedAt != nil {
				return errors.New("routes_to source resource must be an active channel from the source NewAPI instance")
			}
		}
	}
	if !relation.Enabled || relation.Type != domain.TopologyRelationRoutesTo {
		return nil
	}
	relations, err := s.store.ListTopologyRelations(ctx)
	if err != nil {
		return err
	}
	totalShare := relation.TrafficSharePercent
	for _, current := range relations {
		if current.ID == exceptID || !current.Enabled || current.Type != domain.TopologyRelationRoutesTo {
			continue
		}
		if current.SourceInstanceID == relation.SourceInstanceID && current.SourceResourceID == relation.SourceResourceID {
			totalShare += current.TrafficSharePercent
		}
	}
	if totalShare > 100.001 {
		return errors.New("enabled routes from the same source exceed 100 percent traffic share")
	}
	return nil
}

type topologyChainBuild struct {
	relation     domain.TopologyRelation
	edgeUsage    *domain.TopologyUsageSlice
	edgeFactor   float64
	edgeState    string
	targetUsage  *domain.TopologyUsageSlice
	targetFactor float64
	targetState  string
}

func buildTopologyReport(snapshot domain.TopologySnapshot, filter domain.TopologyFilter, now time.Time) domain.TopologyReport {
	report := domain.TopologyReport{
		GeneratedAt:      now,
		From:             filter.From,
		To:               filter.To,
		Instances:        snapshot.Instances,
		Relations:        snapshot.Relations,
		EdgeChannels:     snapshot.EdgeChannels,
		Chains:           []domain.TopologyChain{},
		Capacities:       snapshot.Capacities,
		Faults:           []domain.TopologyFault{},
		ManagementLinks:  []domain.TopologyRelation{},
		UnlinkedChannels: []domain.ExternalResource{},
	}
	instanceByID := make(map[string]domain.Instance, len(snapshot.Instances))
	for _, instance := range snapshot.Instances {
		instanceByID[instance.ID] = instance
	}
	channelByID := make(map[string]domain.ExternalResource, len(snapshot.EdgeChannels))
	for _, channel := range snapshot.EdgeChannels {
		channelByID[channel.ID] = channel
	}
	usageByKey := make(map[string]*domain.TopologyUsageSlice, len(snapshot.Usage))
	for index := range snapshot.Usage {
		usage := &snapshot.Usage[index]
		usageByKey[topologyUsageKey(usage.InstanceID, usage.ResourceID)] = usage
	}
	usageAuthorityByTarget := make(map[string]string)
	for _, relation := range snapshot.Relations {
		if relation.Enabled && relation.Type == domain.TopologyRelationManages {
			usageAuthorityByTarget[relation.TargetInstanceID] = relation.SourceInstanceID
		}
	}
	usageAuthority := func(instanceID string) string {
		if authorityID := usageAuthorityByTarget[instanceID]; authorityID != "" {
			return authorityID
		}
		return instanceID
	}
	streamByKey := make(map[string]domain.CollectionStreamStatus, len(snapshot.Streams))
	for _, stream := range snapshot.Streams {
		streamByKey[stream.InstanceID+"\x00"+stream.Stream] = stream
	}
	capacityByID := make(map[string]domain.TopologyCapacity, len(snapshot.Capacities))
	for index := range report.Capacities {
		capacity := &report.Capacities[index]
		if capacity.TotalResources > 0 {
			capacity.AvailabilityPercent = float64(capacity.AvailableResources) / float64(capacity.TotalResources) * 100
		}
		if stream, exists := streamByKey[capacity.InstanceID+"\x00"+domain.CollectionStreamResources]; exists {
			capacity.ResourceStreamState = stream.State
			capacity.LastResourceSyncAt = stream.LastSuccessAt
		}
		authorityID := usageAuthority(capacity.InstanceID)
		if stream, exists := streamByKey[authorityID+"\x00"+domain.CollectionStreamUsage]; exists {
			capacity.UsageStreamState = stream.State
			capacity.LastUsageSyncAt = stream.LastSuccessAt
		}
		if usage := usageByKey[topologyUsageKey(authorityID, "")]; usage != nil {
			capacity.Usage = usage.Metrics
			capacity.AvailableMetrics = append([]string(nil), usage.AvailableMetrics...)
			if capacity.AvailableResources > 0 && topologyHasMetric(usage, "attempts") {
				capacity.LoadPerAvailable = domain.TopologyMetricValue{
					Value:  float64(usage.Metrics.Attempts) / float64(capacity.AvailableResources),
					Unit:   "次/资源",
					State:  domain.TopologyMetricObserved,
					Detail: "窗口内上游尝试 / 可用资源",
				}
			} else {
				capacity.LoadPerAvailable = unavailableTopologyMetric("次/资源", "缺少上游尝试或可用资源")
			}
		} else {
			capacity.LoadPerAvailable = unavailableTopologyMetric("次/资源", "统计窗口内没有上游用量")
		}
		capacityByID[capacity.InstanceID] = *capacity
		report.Summary.AvailableCapacity += capacity.AvailableResources
		report.Summary.TotalCapacity += capacity.TotalResources
	}

	enabledRoutes := make([]domain.TopologyRelation, 0)
	linkedChannels := make(map[string]struct{})
	defaultLinkedInstances := make(map[string]struct{})
	for _, relation := range snapshot.Relations {
		if relation.Type == domain.TopologyRelationManages {
			if relation.Enabled {
				report.ManagementLinks = append(report.ManagementLinks, relation)
				report.Summary.ManagementLinks++
				report.Faults = append(report.Faults, managementRelationFaults(relation, instanceByID)...)
			}
			continue
		}
		if !relation.Enabled {
			continue
		}
		enabledRoutes = append(enabledRoutes, relation)
		report.Summary.ConfiguredRoutes++
		if relation.SourceResourceID == "" {
			defaultLinkedInstances[relation.SourceInstanceID] = struct{}{}
		} else {
			linkedChannels[relation.SourceResourceID] = struct{}{}
		}
	}
	for _, channel := range snapshot.EdgeChannels {
		_, directlyLinked := linkedChannels[channel.ID]
		_, defaultLinked := defaultLinkedInstances[channel.InstanceID]
		if directlyLinked || defaultLinked {
			continue
		}
		report.UnlinkedChannels = append(report.UnlinkedChannels, channel)
		severity := "info"
		if channel.Assessment.Availability == "available" {
			severity = "warning"
		}
		report.Faults = append(report.Faults, domain.TopologyFault{
			ID:       "channel:" + channel.ID + ":unlinked",
			Stage:    "routing",
			Severity: severity,
			Code:     "channel_unlinked",
			Title:    "NewAPI 渠道未配置上游",
			Detail:   channel.DisplayName + " 尚未关联 CLIProxyAPI 或 Sub2API",
		})
	}
	report.Summary.UnlinkedChannels = len(report.UnlinkedChannels)

	incomingByTarget := make(map[string][]int)
	builds := make([]topologyChainBuild, 0, len(enabledRoutes))
	for _, relation := range enabledRoutes {
		build := topologyChainBuild{
			relation:   relation,
			edgeFactor: relation.TrafficSharePercent / 100,
			edgeState:  domain.TopologyMetricObserved,
		}
		build.edgeUsage = usageByKey[topologyUsageKey(relation.SourceInstanceID, relation.SourceResourceID)]
		if build.edgeUsage == nil {
			build.edgeState = domain.TopologyMetricUnavailable
		} else if relation.TrafficSharePercent < 99.999 {
			build.edgeState = domain.TopologyMetricEstimated
		}
		build.targetUsage = usageByKey[topologyUsageKey(usageAuthority(relation.TargetInstanceID), "")]
		builds = append(builds, build)
		incomingByTarget[relation.TargetInstanceID] = append(incomingByTarget[relation.TargetInstanceID], len(builds)-1)
	}
	for _, indexes := range incomingByTarget {
		if len(indexes) == 1 {
			builds[indexes[0]].targetFactor = 1
			builds[indexes[0]].targetState = domain.TopologyMetricObserved
			continue
		}
		totalWeight := float64(0)
		allObserved := true
		for _, index := range indexes {
			build := &builds[index]
			if build.edgeUsage == nil || !topologyHasMetric(build.edgeUsage, "requests") {
				allObserved = false
				break
			}
			totalWeight += float64(build.edgeUsage.Metrics.Requests) * build.edgeFactor
		}
		if !allObserved || totalWeight <= 0 {
			for _, index := range indexes {
				builds[index].targetState = domain.TopologyMetricUnavailable
			}
			continue
		}
		for _, index := range indexes {
			weight := float64(builds[index].edgeUsage.Metrics.Requests) * builds[index].edgeFactor
			builds[index].targetFactor = weight / totalWeight
			builds[index].targetState = domain.TopologyMetricEstimated
		}
	}

	for _, build := range builds {
		source := instanceByID[build.relation.SourceInstanceID]
		target := instanceByID[build.relation.TargetInstanceID]
		chain := domain.TopologyChain{
			ID:       build.relation.ID,
			Relation: build.relation,
			Source:   source,
			Target:   target,
			Capacity: capacityByID[target.ID],
			Faults:   []domain.TopologyFault{},
		}
		if channel, exists := channelByID[build.relation.SourceResourceID]; exists {
			value := channel
			chain.SourceResource = &value
		}
		chain.Metrics = topologyChainMetrics(build)
		chain.Faults = topologyChainFaults(chain, streamByKey)
		chain.Status = topologyChainStatus(chain.Faults)
		switch chain.Status {
		case "broken":
			report.Summary.BrokenRoutes++
		case "risk":
			report.Summary.RiskRoutes++
		default:
			report.Summary.HealthyRoutes++
		}
		switch topologyAttributionState(chain.Metrics) {
		case domain.TopologyMetricObserved:
			report.Summary.ExactAttributions++
		case domain.TopologyMetricEstimated:
			report.Summary.EstimatedAttributions++
		default:
			report.Summary.UnavailableAttributions++
		}
		report.Chains = append(report.Chains, chain)
		report.Faults = append(report.Faults, chain.Faults...)
	}
	finalizeTopologySummary(&report)
	sortTopologyReport(&report)
	return report
}

func topologyChainMetrics(build topologyChainBuild) domain.TopologyChainMetrics {
	metrics := domain.TopologyChainMetrics{
		EdgeRequests:        unavailableTopologyMetric("次", topologyEdgeUnavailableDetail(build)),
		EntrySuccessRate:    unavailableTopologyMetric("%", "入口源未提供完整成功与错误计数"),
		UpstreamAttempts:    unavailableTopologyMetric("次", topologyTargetUnavailableDetail(build)),
		UpstreamSuccessRate: unavailableTopologyMetric("%", "上游源未提供完整成功与错误计数"),
		RetryAmplification:  unavailableTopologyMetric("x", "需要同一链路的入口请求与上游尝试"),
		EdgeCost:            unavailableTopologyMetric("USD", topologyEdgeUnavailableDetail(build)),
		UpstreamCost:        unavailableTopologyMetric("USD", topologyTargetUnavailableDetail(build)),
		CostDifference:      unavailableTopologyMetric("USD", "需要同一链路的边缘与上游成本"),
	}
	if build.edgeUsage != nil {
		metrics.EdgeRequests = topologyUsageMetric(build.edgeUsage, "requests", build.edgeFactor, build.edgeState, "次")
		metrics.EdgeCost = topologyUsageMetric(build.edgeUsage, "cost_microunits", build.edgeFactor/1_000_000, build.edgeState, "USD")
		if topologyHasMetric(build.edgeUsage, "successes") && topologyHasMetric(build.edgeUsage, "errors") {
			denominator := build.edgeUsage.Metrics.Successes + build.edgeUsage.Metrics.Errors
			if denominator > 0 {
				metrics.EntrySuccessRate = domain.TopologyMetricValue{
					Value:  float64(build.edgeUsage.Metrics.Successes) / float64(denominator) * 100,
					Unit:   "%",
					State:  build.edgeState,
					Detail: "成功 / (成功 + 错误)",
				}
			}
		}
	}
	if build.targetUsage != nil && build.targetState != domain.TopologyMetricUnavailable {
		metrics.UpstreamAttempts = topologyUsageMetric(build.targetUsage, "attempts", build.targetFactor, build.targetState, "次")
		metrics.UpstreamCost = topologyUsageMetric(build.targetUsage, "cost_microunits", build.targetFactor/1_000_000, build.targetState, "USD")
		if topologyHasMetric(build.targetUsage, "successes") && topologyHasMetric(build.targetUsage, "errors") {
			denominator := build.targetUsage.Metrics.Successes + build.targetUsage.Metrics.Errors
			if denominator > 0 {
				metrics.UpstreamSuccessRate = domain.TopologyMetricValue{
					Value:  float64(build.targetUsage.Metrics.Successes) / float64(denominator) * 100,
					Unit:   "%",
					State:  build.targetState,
					Detail: "成功 / (成功 + 错误)",
				}
			}
		}
	}
	if metrics.EdgeRequests.State != domain.TopologyMetricUnavailable && metrics.EdgeRequests.Value > 0 &&
		metrics.UpstreamAttempts.State != domain.TopologyMetricUnavailable {
		metrics.RetryAmplification = domain.TopologyMetricValue{
			Value:  metrics.UpstreamAttempts.Value / metrics.EdgeRequests.Value,
			Unit:   "x",
			State:  combinedTopologyMetricState(metrics.EdgeRequests.State, metrics.UpstreamAttempts.State),
			Detail: "归因后的上游尝试 / 入口请求",
		}
	}
	if metrics.EdgeCost.State != domain.TopologyMetricUnavailable && metrics.UpstreamCost.State != domain.TopologyMetricUnavailable {
		metrics.CostDifference = domain.TopologyMetricValue{
			Value:  metrics.UpstreamCost.Value - metrics.EdgeCost.Value,
			Unit:   "USD",
			State:  combinedTopologyMetricState(metrics.EdgeCost.State, metrics.UpstreamCost.State),
			Detail: "归因上游成本 - 边缘计费成本",
		}
	}
	return metrics
}

func topologyChainFaults(chain domain.TopologyChain, streams map[string]domain.CollectionStreamStatus) []domain.TopologyFault {
	faults := make([]domain.TopologyFault, 0)
	add := func(stage, severity, code, title, detail string) {
		faults = append(faults, domain.TopologyFault{
			ID:         chain.ID + ":" + code,
			ChainID:    chain.ID,
			RelationID: chain.Relation.ID,
			Stage:      stage,
			Severity:   severity,
			Code:       code,
			Title:      title,
			Detail:     detail,
		})
	}
	appendInstanceFaults := func(instance domain.Instance, stage string) {
		if !instance.Enabled || instance.Status == domain.HealthDown {
			add(stage, "critical", stage+"_down", instance.Name+" 不可用", "实例已停用或健康状态为离线")
		} else if instance.Status == domain.HealthDegraded || instance.Status == domain.HealthUnknown {
			add(stage, "warning", stage+"_degraded", instance.Name+" 状态异常", "实例健康状态为 "+string(instance.Status))
		}
	}
	appendInstanceFaults(chain.Source, "edge_instance")
	appendInstanceFaults(chain.Target, "upstream_instance")
	if chain.SourceResource != nil {
		if chain.SourceResource.Assessment.Availability == "unavailable" {
			add("edge_channel", "critical", "edge_channel_unavailable", "入口渠道不可用", chain.SourceResource.DisplayName+" 已被禁用或自动停用")
		} else if chain.SourceResource.Assessment.NeedsAttention {
			add("edge_channel", "warning", "edge_channel_attention", "入口渠道需要关注", chain.SourceResource.DisplayName+" 存在资源或采集风险")
		}
	}
	if chain.Capacity.TotalResources == 0 {
		if chain.Capacity.ResourceStreamState == "fresh" {
			add("upstream_pool", "critical", "upstream_pool_empty", "上游资源池为空", chain.Target.Name+" 已完成采集但没有可用资源")
		} else {
			add("upstream_pool", "warning", "upstream_capacity_unknown", "上游容量未知", chain.Target.Name+" 尚无可确认的资源容量")
		}
	} else if chain.Capacity.AvailableResources == 0 {
		add("upstream_pool", "critical", "upstream_pool_exhausted", "上游没有可用资源", fmt.Sprintf("%d 个资源均不可用或状态未知", chain.Capacity.TotalResources))
	} else if chain.Capacity.UnavailableResources > 0 || chain.Capacity.AttentionResources > 0 {
		add("upstream_pool", "warning", "upstream_pool_degraded", "上游资源池降级", fmt.Sprintf("%d/%d 个资源可用，%d 个需要关注", chain.Capacity.AvailableResources, chain.Capacity.TotalResources, chain.Capacity.AttentionResources))
	}
	for _, streamName := range []string{domain.CollectionStreamResources, domain.CollectionStreamUsage} {
		stream, exists := streams[chain.Target.ID+"\x00"+streamName]
		if !exists || stream.State == "never" || stream.State == "stale" || stream.State == "retrying" {
			state := "missing"
			if exists {
				state = stream.State
			}
			add("collection", "warning", streamName+"_collection_"+state, "上游采集异常", streamName+" 采集状态为 "+state)
		}
	}
	if topologyAttributionState(chain.Metrics) == domain.TopologyMetricUnavailable {
		add("attribution", "info", "metric_coverage_gap", "链路指标覆盖不足", "当前数据源无法把请求、重试或成本完整归因到该链路")
	}
	return faults
}

func managementRelationFaults(relation domain.TopologyRelation, instances map[string]domain.Instance) []domain.TopologyFault {
	source, sourceOK := instances[relation.SourceInstanceID]
	target, targetOK := instances[relation.TargetInstanceID]
	if !sourceOK || !targetOK {
		return nil
	}
	result := make([]domain.TopologyFault, 0, 2)
	if !source.Enabled || source.Status == domain.HealthDown {
		result = append(result, domain.TopologyFault{
			ID: relation.ID + ":manager_down", RelationID: relation.ID, Stage: "management", Severity: "warning",
			Code: "manager_down", Title: "管理面不可用", Detail: source.Name + " 无法管理 " + target.Name,
		})
	}
	if !target.Enabled || target.Status == domain.HealthDown {
		result = append(result, domain.TopologyFault{
			ID: relation.ID + ":managed_target_down", RelationID: relation.ID, Stage: "upstream_instance", Severity: "critical",
			Code: "managed_target_down", Title: "被管理实例离线", Detail: target.Name + " 当前不可用",
		})
	}
	return result
}

func finalizeTopologySummary(report *domain.TopologyReport) {
	edgeAvailable := 0
	upstreamAvailable := 0
	costAvailable := 0
	allEdgeObserved := true
	allUpstreamObserved := true
	allCostObserved := true
	for _, chain := range report.Chains {
		if chain.Metrics.EdgeRequests.State != domain.TopologyMetricUnavailable {
			report.Summary.EdgeRequests.Value += chain.Metrics.EdgeRequests.Value
			edgeAvailable++
			allEdgeObserved = allEdgeObserved && chain.Metrics.EdgeRequests.State == domain.TopologyMetricObserved
		} else {
			allEdgeObserved = false
		}
		if chain.Metrics.UpstreamAttempts.State != domain.TopologyMetricUnavailable {
			report.Summary.UpstreamAttempts.Value += chain.Metrics.UpstreamAttempts.Value
			upstreamAvailable++
			allUpstreamObserved = allUpstreamObserved && chain.Metrics.UpstreamAttempts.State == domain.TopologyMetricObserved
		} else {
			allUpstreamObserved = false
		}
		if chain.Metrics.CostDifference.State != domain.TopologyMetricUnavailable {
			report.Summary.CostDifference.Value += chain.Metrics.CostDifference.Value
			costAvailable++
			allCostObserved = allCostObserved && chain.Metrics.CostDifference.State == domain.TopologyMetricObserved
		} else {
			allCostObserved = false
		}
	}
	report.Summary.EdgeRequests = finalizeTopologyAggregate(report.Summary.EdgeRequests.Value, "次", edgeAvailable, len(report.Chains), allEdgeObserved, "仅包含有渠道维度数据的链路")
	report.Summary.UpstreamAttempts = finalizeTopologyAggregate(report.Summary.UpstreamAttempts.Value, "次", upstreamAvailable, len(report.Chains), allUpstreamObserved, "按配置关系和入口流量归因")
	report.Summary.CostDifference = finalizeTopologyAggregate(report.Summary.CostDifference.Value, "USD", costAvailable, len(report.Chains), allCostObserved, "可归因链路的上游成本 - 边缘成本")
	if report.Summary.EdgeRequests.State != domain.TopologyMetricUnavailable && report.Summary.EdgeRequests.Value > 0 &&
		report.Summary.UpstreamAttempts.State != domain.TopologyMetricUnavailable {
		report.Summary.RetryAmplification = domain.TopologyMetricValue{
			Value:  report.Summary.UpstreamAttempts.Value / report.Summary.EdgeRequests.Value,
			Unit:   "x",
			State:  combinedTopologyMetricState(report.Summary.EdgeRequests.State, report.Summary.UpstreamAttempts.State),
			Detail: "可归因上游尝试 / 可归因入口请求",
		}
	} else {
		report.Summary.RetryAmplification = unavailableTopologyMetric("x", "需要入口请求与上游尝试")
	}
}

func finalizeTopologyAggregate(value float64, unit string, available, total int, allObserved bool, detail string) domain.TopologyMetricValue {
	if available == 0 {
		return unavailableTopologyMetric(unit, "统计窗口内没有可归因数据")
	}
	state := domain.TopologyMetricPartial
	if available == total && allObserved {
		state = domain.TopologyMetricObserved
	} else if available == total {
		state = domain.TopologyMetricEstimated
	}
	return domain.TopologyMetricValue{Value: value, Unit: unit, State: state, Detail: detail}
}

func topologyUsageMetric(usage *domain.TopologyUsageSlice, metric string, factor float64, state, unit string) domain.TopologyMetricValue {
	if usage == nil || !topologyHasMetric(usage, metric) {
		return unavailableTopologyMetric(unit, "数据源未提供 "+metric)
	}
	value := float64(0)
	switch metric {
	case "requests":
		value = float64(usage.Metrics.Requests)
	case "attempts":
		value = float64(usage.Metrics.Attempts)
	case "cost_microunits":
		value = float64(usage.Metrics.CostMicrounits)
	}
	return domain.TopologyMetricValue{Value: value * factor, Unit: unit, State: state}
}

func topologyHasMetric(usage *domain.TopologyUsageSlice, wanted string) bool {
	if usage == nil {
		return false
	}
	for _, metric := range usage.AvailableMetrics {
		if metric == wanted {
			return true
		}
	}
	return false
}

func topologyUsageKey(instanceID, resourceID string) string { return instanceID + "\x00" + resourceID }

func topologyEdgeUnavailableDetail(build topologyChainBuild) string {
	if build.relation.SourceResourceID != "" {
		return "NewAPI 未返回该渠道的 channel_id 用量维度"
	}
	return "统计窗口内没有 NewAPI 实例级用量"
}

func topologyTargetUnavailableDetail(build topologyChainBuild) string {
	if build.targetUsage == nil {
		return "统计窗口内没有目标实例用量"
	}
	if build.targetState == domain.TopologyMetricUnavailable {
		return "目标被多条入口共享且缺少可用于拆分的渠道请求"
	}
	return "目标数据源未提供该指标"
}

func topologyAttributionState(metrics domain.TopologyChainMetrics) string {
	states := []string{metrics.RetryAmplification.State, metrics.CostDifference.State}
	for _, state := range states {
		if state == domain.TopologyMetricObserved {
			return domain.TopologyMetricObserved
		}
	}
	for _, state := range states {
		if state == domain.TopologyMetricEstimated || state == domain.TopologyMetricPartial {
			return domain.TopologyMetricEstimated
		}
	}
	return domain.TopologyMetricUnavailable
}

func combinedTopologyMetricState(left, right string) string {
	if left == domain.TopologyMetricUnavailable || right == domain.TopologyMetricUnavailable {
		return domain.TopologyMetricUnavailable
	}
	if left == domain.TopologyMetricPartial || right == domain.TopologyMetricPartial {
		return domain.TopologyMetricPartial
	}
	if left == domain.TopologyMetricEstimated || right == domain.TopologyMetricEstimated {
		return domain.TopologyMetricEstimated
	}
	return domain.TopologyMetricObserved
}

func unavailableTopologyMetric(unit, detail string) domain.TopologyMetricValue {
	return domain.TopologyMetricValue{Unit: unit, State: domain.TopologyMetricUnavailable, Detail: detail}
}

func topologyChainStatus(faults []domain.TopologyFault) string {
	status := "healthy"
	for _, fault := range faults {
		if fault.Severity == "critical" {
			return "broken"
		}
		if fault.Severity == "warning" {
			status = "risk"
		}
	}
	return status
}

func sortTopologyReport(report *domain.TopologyReport) {
	statusOrder := map[string]int{"broken": 0, "risk": 1, "healthy": 2}
	sort.Slice(report.Chains, func(i, j int) bool {
		if report.Chains[i].Status != report.Chains[j].Status {
			return statusOrder[report.Chains[i].Status] < statusOrder[report.Chains[j].Status]
		}
		if report.Chains[i].Source.Name != report.Chains[j].Source.Name {
			return report.Chains[i].Source.Name < report.Chains[j].Source.Name
		}
		return report.Chains[i].Relation.SourceResourceName < report.Chains[j].Relation.SourceResourceName
	})
	severityOrder := map[string]int{"critical": 0, "warning": 1, "info": 2}
	sort.SliceStable(report.Faults, func(i, j int) bool {
		return severityOrder[report.Faults[i].Severity] < severityOrder[report.Faults[j].Severity]
	})
}
