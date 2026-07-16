package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/store"
)

func (s *Service) ListInstanceCapabilities(ctx context.Context, instanceID string) ([]domain.InstanceCapability, error) {
	return s.store.ListInstanceCapabilities(ctx, strings.TrimSpace(instanceID))
}

func (s *Service) Diagnostics(ctx context.Context, instanceID string) (domain.DiagnosticsReport, error) {
	instances, err := s.store.ListInstances(ctx)
	if err != nil {
		return domain.DiagnosticsReport{}, err
	}
	instanceID = strings.TrimSpace(instanceID)
	if instanceID != "" {
		filtered := make([]domain.Instance, 0, 1)
		for _, instance := range instances {
			if instance.ID == instanceID {
				filtered = append(filtered, instance)
				break
			}
		}
		if len(filtered) == 0 {
			return domain.DiagnosticsReport{}, store.ErrNotFound
		}
		instances = filtered
	}
	capabilities, err := s.store.ListInstanceCapabilities(ctx, instanceID)
	if err != nil {
		return domain.DiagnosticsReport{}, err
	}
	streams, err := s.store.ListCollectionStreams(ctx, domain.CollectionStreamFilter{InstanceID: instanceID})
	if err != nil {
		return domain.DiagnosticsReport{}, err
	}
	relations, err := s.store.ListTopologyRelations(ctx)
	if err != nil {
		return domain.DiagnosticsReport{}, err
	}
	capabilityByInstance := make(map[string][]domain.InstanceCapability)
	for _, capability := range capabilities {
		capabilityByInstance[capability.InstanceID] = append(capabilityByInstance[capability.InstanceID], capability)
	}
	streamByInstance := make(map[string][]domain.CollectionStreamStatus)
	for _, stream := range streams {
		streamByInstance[stream.InstanceID] = append(streamByInstance[stream.InstanceID], stream)
	}

	report := domain.DiagnosticsReport{GeneratedAt: s.now(), Instances: make([]domain.InstanceDiagnostic, 0, len(instances))}
	for _, instance := range instances {
		plugins, err := s.diagnosticResources(ctx, instance.ID, "plugin", 1000)
		if err != nil {
			return domain.DiagnosticsReport{}, err
		}
		diagnostic := domain.InstanceDiagnostic{
			Instance: instance, Capabilities: capabilityByInstance[instance.ID],
			Streams: streamByInstance[instance.ID], Plugins: plugins,
			Findings: []domain.DiagnosticFinding{},
		}
		for _, relation := range relations {
			if relation.Type == domain.TopologyRelationManages && relation.TargetInstanceID == instance.ID {
				diagnostic.ManagementLinks = append(diagnostic.ManagementLinks, relation)
			}
		}
		diagnostic.Findings = append(diagnostic.Findings, collectionFindings(diagnostic.Streams)...)
		diagnostic.Findings = append(diagnostic.Findings, capabilityFindings(diagnostic.Capabilities)...)
		fieldFindings, err := s.resourceFieldFindings(ctx, instance)
		if err != nil {
			return domain.DiagnosticsReport{}, err
		}
		diagnostic.Findings = append(diagnostic.Findings, fieldFindings...)
		if instance.Kind == domain.PlatformCLIProxyAPI {
			diagnostic.Findings = removeDiagnosticFinding(diagnostic.Findings, "collection_zero_rows", domain.CollectionStreamUsage)
			usage, usageFindings, err := s.cpaUsageDiagnostic(ctx, instance, diagnostic.Capabilities, diagnostic.Streams)
			if err != nil {
				return domain.DiagnosticsReport{}, err
			}
			diagnostic.CPAUsage = &usage
			diagnostic.Findings = append(diagnostic.Findings, usageFindings...)
		}
		sortDiagnosticFindings(diagnostic.Findings)
		for _, finding := range diagnostic.Findings {
			switch finding.Severity {
			case "critical":
				report.Summary.CriticalFindings++
			case "warning":
				report.Summary.WarningFindings++
			}
		}
		for _, capability := range diagnostic.Capabilities {
			if capability.State != domain.CapabilitySupported {
				report.Summary.UnsupportedCapabilities++
			}
		}
		report.Summary.Plugins += len(plugins)
		for _, plugin := range plugins {
			if diagnosticBool(plugin.Attributes, "recognizedCPAMP") {
				report.Summary.CPAMPPlugins++
			}
		}
		report.Instances = append(report.Instances, diagnostic)
	}
	report.Summary.Instances = len(report.Instances)
	return report, nil
}

func removeDiagnosticFinding(findings []domain.DiagnosticFinding, code, stream string) []domain.DiagnosticFinding {
	result := findings[:0]
	for _, finding := range findings {
		if finding.Code == code && finding.Stream == stream {
			continue
		}
		result = append(result, finding)
	}
	return result
}

func (s *Service) LinkCPAMPPlugin(ctx context.Context, resourceID string, request domain.CPAMPLinkRequest) (domain.CPAMPLinkResult, error) {
	detail, err := s.store.GetResourceDetail(ctx, strings.TrimSpace(resourceID))
	if err != nil {
		return domain.CPAMPLinkResult{}, err
	}
	if detail.Resource.DeletedAt != nil || detail.Resource.Kind != "plugin" || detail.Instance.Kind != domain.PlatformCLIProxyAPI {
		return domain.CPAMPLinkResult{}, errors.New("resource must be an active CLIProxyAPI plugin")
	}
	if !diagnosticBool(detail.Resource.Attributes, "recognizedCPAMP") {
		return domain.CPAMPLinkResult{}, errors.New("plugin is not recognized as CPA Manager Plus")
	}

	mode := strings.ToLower(strings.TrimSpace(request.Mode))
	created := false
	var cpamp domain.Instance
	switch mode {
	case "link":
		cpamp, err = s.store.GetInstance(ctx, strings.TrimSpace(request.InstanceID))
		if err != nil {
			return domain.CPAMPLinkResult{}, err
		}
		if cpamp.Kind != domain.PlatformCPAMP {
			return domain.CPAMPLinkResult{}, errors.New("linked instance must be CPA Manager Plus")
		}
	case "create":
		if strings.TrimSpace(request.AdminKey) == "" {
			return domain.CPAMPLinkResult{}, errors.New("adminKey is required when creating CPA Manager Plus")
		}
		cpamp, err = s.CreateInstance(ctx, CreateInstanceInput{
			Kind: domain.PlatformCPAMP, Name: request.Name, BaseURL: request.BaseURL,
			VerifyTLS: request.VerifyTLS, TimeoutMS: request.TimeoutMS,
			CollectionIntervalSeconds: request.CollectionIntervalSeconds,
			Credential:                connectors.Credential{"admin_key": request.AdminKey},
		})
		request.AdminKey = ""
		if err != nil {
			return domain.CPAMPLinkResult{}, err
		}
		created = true
	default:
		return domain.CPAMPLinkResult{}, errors.New("mode must be create or link")
	}

	relations, err := s.store.ListTopologyRelations(ctx)
	if err != nil {
		if created {
			_ = s.store.DeleteInstance(ctx, cpamp.ID)
		}
		return domain.CPAMPLinkResult{}, err
	}
	for _, relation := range relations {
		if relation.Type == domain.TopologyRelationManages && relation.SourceInstanceID == cpamp.ID && relation.TargetInstanceID == detail.Instance.ID {
			return domain.CPAMPLinkResult{Plugin: detail.Resource, CPAInstance: detail.Instance, CPAMPInstance: cpamp, Relation: relation, Created: created}, nil
		}
	}
	relation, err := s.CreateTopologyRelation(ctx, CreateTopologyRelationInput{
		Type: domain.TopologyRelationManages, SourceInstanceID: cpamp.ID,
		TargetInstanceID: detail.Instance.ID, Notes: "由 CLIProxyAPI 插件清单关联",
	})
	if err != nil {
		if created {
			_ = s.store.DeleteInstance(ctx, cpamp.ID)
		}
		return domain.CPAMPLinkResult{}, err
	}
	_ = s.store.ScheduleCollections(ctx, cpamp.ID, domain.CollectionStreamsFor(cpamp.Kind), s.now())
	return domain.CPAMPLinkResult{
		Plugin: detail.Resource, CPAInstance: detail.Instance, CPAMPInstance: cpamp,
		Relation: relation, Created: created,
	}, nil
}

func (s *Service) diagnosticResources(ctx context.Context, instanceID, kind string, limit int) ([]domain.ExternalResource, error) {
	page, err := s.store.ListResources(ctx, domain.ResourceFilter{
		InstanceID: instanceID, Kind: kind, Sort: "displayName", Direction: "asc", Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

func collectionFindings(streams []domain.CollectionStreamStatus) []domain.DiagnosticFinding {
	findings := make([]domain.DiagnosticFinding, 0)
	for _, stream := range streams {
		if stream.State == "stale" || stream.State == "retrying" || stream.State == "never" {
			findings = append(findings, domain.DiagnosticFinding{
				Severity: "warning", Code: "collection_" + stream.State, Stream: stream.Stream,
				Title: "采集流状态为 " + stream.State, Detail: "采集数据可能无法反映当前上游状态",
				Recommendation: "检查实例连通性、凭证和下一次采集时间",
			})
		}
		if stream.LatestRun == nil {
			continue
		}
		run := stream.LatestRun
		switch run.Status {
		case "failed":
			findings = append(findings, domain.DiagnosticFinding{
				Severity: "critical", Code: "collection_failed", Stream: stream.Stream,
				Title: "最近一次采集失败", Detail: "错误代码：" + firstDiagnosticValue(run.ErrorCode, "collector_error"),
				Recommendation: "在能力矩阵中确认端点和权限，再手动同步实例",
			})
		case "not_modified":
			findings = append(findings, domain.DiagnosticFinding{
				Severity: "info", Code: "collection_not_modified", Stream: stream.Stream,
				Title: "上游返回 304 Not Modified", Detail: "ETag 命中，系统保留了上一份快照且没有重复写入",
			})
		case "succeeded":
			if run.RowsWritten == 0 {
				findings = append(findings, domain.DiagnosticFinding{
					Severity: "warning", Code: "collection_zero_rows", Stream: stream.Stream,
					Title: "采集成功但写入 0 行", Detail: "接口调用成功，返回数据在当前窗口内为空或缺少可映射字段",
					Recommendation: "查看本页的能力、字段和平台专项检查",
				})
			}
		}
	}
	return findings
}

func capabilityFindings(capabilities []domain.InstanceCapability) []domain.DiagnosticFinding {
	findings := make([]domain.DiagnosticFinding, 0)
	for _, capability := range capabilities {
		severity := ""
		switch capability.State {
		case domain.CapabilityDenied:
			severity = "warning"
		case domain.CapabilityBlocked:
			severity = "warning"
		case domain.CapabilityUnknown:
			severity = "info"
		default:
			continue
		}
		findings = append(findings, domain.DiagnosticFinding{
			Severity: severity, Code: "capability_" + capability.State,
			Title: capability.Label + "不可用", Detail: capability.Reason,
			Recommendation: capabilityRecommendation(capability),
		})
	}
	return findings
}

func capabilityRecommendation(capability domain.InstanceCapability) string {
	switch capability.State {
	case domain.CapabilityDenied:
		return "确认管理密钥权限及上游访问策略"
	case domain.CapabilityBlocked:
		return "升级实例到 " + capability.MinimumVersion + " 或更高版本"
	case domain.CapabilityUnknown:
		return "检查网络后重新探测实例"
	default:
		return ""
	}
}

func (s *Service) resourceFieldFindings(ctx context.Context, instance domain.Instance) ([]domain.DiagnosticFinding, error) {
	page, err := s.store.ListResources(ctx, domain.ResourceFilter{InstanceID: instance.ID, Limit: 5000, Sort: "displayName", Direction: "asc"})
	if err != nil {
		return nil, err
	}
	required := map[string][]string{
		"channel": {"enabled"}, "account": {"schedulable"}, "cli_config": {"availableFields"},
		"plugin": {"pluginId", "recognizedCPAMP"},
	}
	missingByKind := make(map[string]map[string]int)
	for _, resource := range page.Items {
		for _, field := range required[resource.Kind] {
			if _, exists := resource.Attributes[field]; !exists {
				if missingByKind[resource.Kind] == nil {
					missingByKind[resource.Kind] = make(map[string]int)
				}
				missingByKind[resource.Kind][field]++
			}
		}
	}
	findings := make([]domain.DiagnosticFinding, 0)
	for kind, fields := range missingByKind {
		for field, count := range fields {
			findings = append(findings, domain.DiagnosticFinding{
				Severity: "warning", Code: "resource_field_missing", Title: "资源字段缺失",
				Detail:         fmt.Sprintf("%d 个 %s 资源缺少 %s 字段", count, kind, field),
				Recommendation: "确认上游版本响应结构，并重新采集资源",
			})
		}
	}
	return findings, nil
}

func (s *Service) cpaUsageDiagnostic(ctx context.Context, instance domain.Instance, capabilities []domain.InstanceCapability, streams []domain.CollectionStreamStatus) (domain.CPAUsageDiagnostic, []domain.DiagnosticFinding, error) {
	diagnostic := domain.CPAUsageDiagnostic{State: "healthy", Summary: "CPA 用量采集已有可用数据", Checks: []domain.DiagnosticCheck{}}
	latestRows := -1
	latestStatus := "never"
	for _, stream := range streams {
		if stream.Stream == domain.CollectionStreamUsage && stream.LatestRun != nil {
			latestRows = stream.LatestRun.RowsWritten
			latestStatus = stream.LatestRun.Status
			break
		}
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{
		ID: "latest_run", Label: "最近用量采集", State: diagnosticCheckState(latestStatus == "succeeded" && latestRows > 0, latestStatus == "failed"),
		Detail: fmt.Sprintf("状态 %s，写入 %d 行", latestStatus, max(latestRows, 0)),
	})

	configs, err := s.diagnosticResources(ctx, instance.ID, "cli_config", 10)
	if err != nil {
		return domain.CPAUsageDiagnostic{}, nil, err
	}
	statisticsKnown := false
	statisticsEnabled := false
	if len(configs) > 0 {
		statisticsEnabled, statisticsKnown = configs[0].Attributes["usageStatisticsEnabled"].(bool)
	}
	statisticsState := "unknown"
	statisticsDetail := "没有采集到 usageStatisticsEnabled 字段"
	if statisticsKnown {
		statisticsState = diagnosticCheckState(statisticsEnabled, !statisticsEnabled)
		statisticsDetail = "usage-statistics-enabled=" + fmt.Sprintf("%t", statisticsEnabled)
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{ID: "statistics_enabled", Label: "用量统计开关", State: statisticsState, Detail: statisticsDetail})

	usageCapability := domain.InstanceCapability{State: domain.CapabilityUnknown, Reason: "尚未完成能力探测"}
	for _, capability := range capabilities {
		if capability.ID == connectors.CapabilityCPAAPIKeyUsage {
			usageCapability = capability
			break
		}
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{
		ID: "usage_endpoint", Label: "api-key-usage 端点", State: capabilityCheckState(usageCapability.State),
		Detail: firstDiagnosticValue(usageCapability.Reason, "能力状态 "+usageCapability.State),
	})

	authFiles, err := s.diagnosticResources(ctx, instance.ID, "auth_file", 10000)
	if err != nil {
		return domain.CPAUsageDiagnostic{}, nil, err
	}
	recentRequests := int64(0)
	for _, authFile := range authFiles {
		recentRequests += diagnosticInt64(authFile.Attributes["recentSuccess"]) + diagnosticInt64(authFile.Attributes["recentFailed"])
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{
		ID: "recent_traffic", Label: "凭证近期请求", State: diagnosticCheckState(recentRequests > 0, false),
		Detail: fmt.Sprintf("%d 个凭证共记录 %d 次近期请求", len(authFiles), recentRequests),
	})

	clientKeys, err := s.diagnosticResources(ctx, instance.ID, "client_key", 10000)
	if err != nil {
		return domain.CPAUsageDiagnostic{}, nil, err
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{
		ID: "client_keys", Label: "客户端 API Key 维度", State: diagnosticCheckState(len(clientKeys) > 0, false),
		Detail: fmt.Sprintf("已采集 %d 个客户端 API Key", len(clientKeys)),
	})

	now := s.now()
	buckets, err := s.store.ListUsageBuckets(ctx, domain.UsageFilter{InstanceID: instance.ID, From: now.Add(-30 * 24 * time.Hour), To: now})
	if err != nil {
		return domain.CPAUsageDiagnostic{}, nil, err
	}
	diagnostic.Checks = append(diagnostic.Checks, domain.DiagnosticCheck{
		ID: "stored_buckets", Label: "本地用量桶", State: diagnosticCheckState(len(buckets) > 0, false),
		Detail: fmt.Sprintf("最近 30 天有 %d 个本地用量桶", len(buckets)),
	})

	findings := []domain.DiagnosticFinding{}
	if latestStatus == "succeeded" && latestRows == 0 {
		diagnostic.State = "needs_attention"
		switch {
		case statisticsKnown && !statisticsEnabled:
			diagnostic.Summary = "CPA 用量为 0 行：CLIProxyAPI 用量统计开关已关闭"
		case usageCapability.State == domain.CapabilityMissing || usageCapability.State == domain.CapabilityBlocked:
			diagnostic.Summary = "CPA 用量为 0 行：当前版本未提供 api-key-usage 能力"
		case recentRequests == 0:
			diagnostic.Summary = "CPA 用量为 0 行：滚动窗口内未观察到请求流量"
		case len(clientKeys) == 0:
			diagnostic.Summary = "CPA 用量为 0 行：没有客户端 API Key 可形成用量维度"
		default:
			diagnostic.Summary = "CPA 用量端点成功返回空结果，需要核对上游字段结构"
		}
		findings = append(findings, domain.DiagnosticFinding{
			Severity: "warning", Code: "cpa_usage_zero_rows", Stream: domain.CollectionStreamUsage,
			Title: "CLIProxyAPI 用量专项诊断", Detail: diagnostic.Summary,
			Recommendation: "依次确认统计开关、端点能力、近期流量和客户端 API Key",
		})
	} else if latestStatus == "failed" {
		diagnostic.State = "critical"
		diagnostic.Summary = "CPA 用量采集失败，请先修复端点或权限问题"
	} else if latestStatus == "not_modified" {
		diagnostic.State = "healthy"
		diagnostic.Summary = "CPA 用量未变化，304 响应已复用上一份数据"
	}
	return diagnostic, findings, nil
}

func diagnosticBool(values map[string]any, key string) bool {
	value, _ := values[key].(bool)
	return value
}

func diagnosticInt64(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	default:
		return 0
	}
}

func diagnosticCheckState(pass, fail bool) string {
	if pass {
		return "pass"
	}
	if fail {
		return "fail"
	}
	return "warning"
}

func capabilityCheckState(state string) string {
	if state == domain.CapabilitySupported {
		return "pass"
	}
	if state == domain.CapabilityDenied || state == domain.CapabilityBlocked || state == domain.CapabilityMissing {
		return "fail"
	}
	return "unknown"
}

func firstDiagnosticValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return "未知"
}

func sortDiagnosticFindings(findings []domain.DiagnosticFinding) {
	order := map[string]int{"critical": 0, "warning": 1, "info": 2}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return order[findings[i].Severity] < order[findings[j].Severity]
		}
		return findings[i].Title < findings[j].Title
	})
}
