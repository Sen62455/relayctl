package connectors

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	CapabilityNewAPIChannelRead           = "newapi.channel.read"
	CapabilityNewAPIChannelStatus         = "newapi.channel.status.write"
	CapabilityNewAPIChannelTest           = "newapi.channel.test.execute"
	CapabilityNewAPIChannelBalance        = "newapi.channel.balance.read"
	CapabilityNewAPIChannelRouting        = "newapi.channel.routing.write"
	CapabilityNewAPIUserRead              = "newapi.tenant_user.read"
	CapabilityNewAPITokenRead             = "newapi.tenant_token.self.read"
	CapabilityNewAPISubscriptionRead      = "newapi.subscription.read"
	CapabilityNewAPIRedemptionRead        = "newapi.redemption.read"
	CapabilityNewAPIUserQuotaWrite        = "newapi.tenant_user.quota.write"
	CapabilityNewAPITokenStatusWrite      = "newapi.tenant_token.status.write"
	CapabilityNewAPITokenLimitsWrite      = "newapi.tenant_token.limits.write"
	CapabilityNewAPIRedemptionStatusWrite = "newapi.redemption.status.write"
	CapabilityNewAPIRedemptionValueWrite  = "newapi.redemption.value.write"
	CapabilitySub2APIAccountRead          = "sub2api.account.read"
	CapabilitySub2APIAccountStatus        = "sub2api.account.status.write"
	CapabilitySub2APIScheduling           = "sub2api.account.scheduling.write"
	CapabilitySub2APIRecover              = "sub2api.account.recover.write"
	CapabilitySub2APICredential           = "sub2api.account.credential.refresh"
	CapabilitySub2APIGroupRead            = "sub2api.group.read"
	CapabilitySub2APIGroupSettings        = "sub2api.group.settings.write"
	CapabilitySub2APIAccountGroups        = "sub2api.account.groups.write"
	CapabilitySub2APIUserRead             = "sub2api.tenant_user.read"
	CapabilitySub2APIUserKeysRead         = "sub2api.tenant_key.read"
	CapabilitySub2APIUserRPMRead          = "sub2api.tenant_rpm.read"
	CapabilitySub2APIPlatformQuotaRead    = "sub2api.platform_quota.read"
	CapabilitySub2APIUserBalanceWrite     = "sub2api.tenant_user.balance.write"
	CapabilitySub2APIUserRPMWrite         = "sub2api.tenant_user.rpm.write"
	CapabilitySub2APIKeyGroupWrite        = "sub2api.tenant_key.group.write"
	CapabilitySub2APIKeyRateResetWrite    = "sub2api.tenant_key.rate_limit_reset.write"
	CapabilitySub2APIPlatformQuotaWrite   = "sub2api.platform_quota.write"
	CapabilityCPAAuthFileRead             = "cliproxyapi.auth_file.read"
	CapabilityCPAAuthFileStatus           = "cliproxyapi.auth_file.status.write"
	CapabilityCPAAuthFileQuotaReset       = "cliproxyapi.auth_file.quota_reset.write"
	CapabilityCPAAPIKeyUsage              = "cliproxyapi.api_key_usage.read"
	CapabilityCPAConfigRead               = "cliproxyapi.config.read"
	CapabilityCPAConfigWrite              = "cliproxyapi.config.write"
	CapabilityCPAClientKeysRead           = "cliproxyapi.client_keys.read"
	CapabilityCPAClientKeysWrite          = "cliproxyapi.client_keys.write"
	CapabilityCPAPluginsRead              = "cliproxyapi.plugins.read"
	CapabilityCPASafeLogsRead             = "cliproxyapi.safe_logs.read"
	CapabilityNewAPILogsRead              = "newapi.logs.read"
	CapabilitySub2APIOpsRequests          = "sub2api.ops.requests.read"
)

type capabilitySpec struct {
	ID             string
	Label          string
	Category       string
	Access         string
	Method         string
	Endpoint       string
	MinimumVersion string
	DependsOn      string
	Probe          bool
}

func (CLIProxyAPI) DiscoverCapabilities(ctx context.Context, target Target, credential Credential, version string) []domain.InstanceCapability {
	key := strings.TrimSpace(credential["management_key"])
	return discoverCapabilities(ctx, target, version, managementHeaders(key), []capabilitySpec{
		{ID: "cliproxyapi.health.read", Label: "服务健康", Category: "health", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/healthz", Probe: true},
		{ID: CapabilityCPAAuthFileRead, Label: "凭证文件读取", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/auth-files", Probe: true},
		{ID: CapabilityCPAAPIKeyUsage, Label: "API Key 用量", Category: "usage", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/api-key-usage", MinimumVersion: "6.9.47", Probe: true},
		{ID: CapabilityCPAClientKeysRead, Label: "客户端 API Key 读取", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/api-keys", Probe: true},
		{ID: CapabilityCPAConfigRead, Label: "安全配置读取", Category: "configuration", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/usage-statistics-enabled", Probe: true},
		{ID: CapabilityCPAPluginsRead, Label: "插件清单读取", Category: "plugins", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/plugins", Probe: true},
		{ID: CapabilityCPASafeLogsRead, Label: "安全请求日志摘要", Category: "requests", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/logs?limit=1", Probe: true},
		{ID: CapabilityCPAAuthFileStatus, Label: "凭证启停", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPatch, Endpoint: "/v0/management/auth-files/status", MinimumVersion: "6.7.18", DependsOn: CapabilityCPAAuthFileRead},
		{ID: CapabilityCPAAuthFileQuotaReset, Label: "配额冷却清除", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/v0/management/reset-quota", MinimumVersion: "7.2.22", DependsOn: CapabilityCPAAuthFileRead},
		{ID: CapabilityCPAConfigWrite, Label: "安全配置写入", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/v0/management/*", DependsOn: CapabilityCPAConfigRead},
		{ID: CapabilityCPAClientKeysWrite, Label: "API Key 生命周期管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPatch, Endpoint: "/v0/management/api-keys", DependsOn: CapabilityCPAClientKeysRead},
	})
}

func (NewAPI) DiscoverCapabilities(ctx context.Context, target Target, credential Credential, version string) []domain.InstanceCapability {
	headers, _ := newAPIManagementHeaders(credential)
	return discoverCapabilities(ctx, target, version, headers, []capabilitySpec{
		{ID: "newapi.health.read", Label: "服务状态", Category: "health", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/status", Probe: true},
		{ID: CapabilityNewAPIChannelRead, Label: "渠道清单读取", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/channel/?p=1&page_size=1&sort_by=id&sort_order=asc", Probe: true},
		{ID: "newapi.channel.routing_options.read", Label: "模型与分组选项", Category: "configuration", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/group/", Probe: true},
		{ID: CapabilityNewAPILogsRead, Label: "请求与性能日志", Category: "requests", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/log/?p=1&page_size=1&type=5", Probe: true},
		{ID: CapabilityNewAPIUserRead, Label: "用户与额度读取", Category: "tenants", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/user/?p=1&page_size=1", Probe: true},
		{ID: CapabilityNewAPITokenRead, Label: "当前管理员 Token 读取", Category: "tenants", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/token/?p=1&size=1", Probe: true},
		{ID: CapabilityNewAPISubscriptionRead, Label: "套餐与订阅读取", Category: "billing", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/subscription/admin/plans", Probe: true},
		{ID: CapabilityNewAPIRedemptionRead, Label: "兑换码读取", Category: "billing", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/redemption/?p=1&page_size=1", Probe: true},
		{ID: CapabilityNewAPIChannelStatus, Label: "渠道启停", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/api/channel/{id}/status", DependsOn: CapabilityNewAPIChannelRead},
		{ID: CapabilityNewAPIChannelTest, Label: "渠道连通性测试", Category: "management", Access: domain.CapabilityAccessExecute, Method: http.MethodGet, Endpoint: "/api/channel/test/{id}", DependsOn: CapabilityNewAPIChannelRead},
		{ID: CapabilityNewAPIChannelBalance, Label: "渠道余额刷新", Category: "management", Access: domain.CapabilityAccessExecute, Method: http.MethodGet, Endpoint: "/api/channel/update_balance/{id}", DependsOn: CapabilityNewAPIChannelRead},
		{ID: CapabilityNewAPIChannelRouting, Label: "渠道路由配置", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/channel/", DependsOn: "newapi.channel.routing_options.read"},
		{ID: CapabilityNewAPIUserQuotaWrite, Label: "用户额度管理", Category: "billing", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/api/user/manage", DependsOn: CapabilityNewAPIUserRead},
		{ID: CapabilityNewAPITokenStatusWrite, Label: "Token 状态管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/token/?status_only=true", DependsOn: CapabilityNewAPITokenRead},
		{ID: CapabilityNewAPITokenLimitsWrite, Label: "Token 额度与有效期管理", Category: "billing", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/token/", DependsOn: CapabilityNewAPITokenRead},
		{ID: CapabilityNewAPIRedemptionStatusWrite, Label: "兑换码状态管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/redemption/?status_only=true", DependsOn: CapabilityNewAPIRedemptionRead},
		{ID: CapabilityNewAPIRedemptionValueWrite, Label: "兑换码额度与有效期管理", Category: "billing", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/redemption/", DependsOn: CapabilityNewAPIRedemptionRead},
	})
}

func (Sub2API) DiscoverCapabilities(ctx context.Context, target Target, credential Credential, version string) []domain.InstanceCapability {
	headers := map[string]string{"x-api-key": strings.TrimSpace(credential["api_key"])}
	return discoverCapabilities(ctx, target, version, headers, []capabilitySpec{
		{ID: "sub2api.health.read", Label: "服务健康", Category: "health", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/health", Probe: true},
		{ID: CapabilitySub2APIAccountRead, Label: "账号池读取", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/accounts?page=1&page_size=1&sort_by=created_at&sort_order=asc", Probe: true},
		{ID: CapabilitySub2APIGroupRead, Label: "调度分组读取", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/groups/all?include_inactive=true", Probe: true},
		{ID: CapabilitySub2APIOpsRequests, Label: "Ops 请求事件", Category: "requests", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/ops/requests?page=1&page_size=1&kind=all&sort=created_at_desc", Probe: true},
		{ID: CapabilitySub2APIUserRead, Label: "用户与余额读取", Category: "tenants", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/users?page=1&page_size=1&include_subscriptions=true", Probe: true},
		{ID: CapabilitySub2APIUserKeysRead, Label: "用户 API Key 读取", Category: "tenants", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/users/{id}/api-keys", DependsOn: CapabilitySub2APIUserRead},
		{ID: CapabilitySub2APIUserRPMRead, Label: "用户 RPM 读取", Category: "tenants", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/users/{id}/rpm-status", DependsOn: CapabilitySub2APIUserRead},
		{ID: CapabilitySub2APIPlatformQuotaRead, Label: "用户平台配额读取", Category: "billing", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/api/v1/admin/users/{id}/platform-quotas", DependsOn: CapabilitySub2APIUserRead},
		{ID: CapabilitySub2APIAccountStatus, Label: "账号启停", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/accounts/{id}", DependsOn: CapabilitySub2APIAccountRead},
		{ID: CapabilitySub2APIScheduling, Label: "账号调度控制", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/api/v1/admin/accounts/{id}/schedulable", DependsOn: CapabilitySub2APIAccountRead},
		{ID: CapabilitySub2APIRecover, Label: "账号运行态恢复", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/api/v1/admin/accounts/{id}/recover-state", DependsOn: CapabilitySub2APIAccountRead},
		{ID: CapabilitySub2APICredential, Label: "OAuth 凭据刷新", Category: "management", Access: domain.CapabilityAccessExecute, Method: http.MethodPost, Endpoint: "/api/v1/admin/accounts/{id}/refresh", DependsOn: CapabilitySub2APIAccountRead},
		{ID: CapabilitySub2APIGroupSettings, Label: "分组状态管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/groups/{id}", DependsOn: CapabilitySub2APIGroupRead},
		{ID: CapabilitySub2APIAccountGroups, Label: "账号分组管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/accounts/{id}", DependsOn: CapabilitySub2APIGroupRead},
		{ID: CapabilitySub2APIUserBalanceWrite, Label: "用户余额管理", Category: "billing", Access: domain.CapabilityAccessWrite, Method: http.MethodPost, Endpoint: "/api/v1/admin/users/{id}/balance", DependsOn: CapabilitySub2APIUserRead},
		{ID: CapabilitySub2APIUserRPMWrite, Label: "用户 RPM 管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/users/{id}", DependsOn: CapabilitySub2APIUserRPMRead},
		{ID: CapabilitySub2APIKeyGroupWrite, Label: "API Key 分组管理", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/api-keys/{id}", DependsOn: CapabilitySub2APIUserKeysRead},
		{ID: CapabilitySub2APIKeyRateResetWrite, Label: "API Key 限速用量重置", Category: "management", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/api-keys/{id}", DependsOn: CapabilitySub2APIUserKeysRead},
		{ID: CapabilitySub2APIPlatformQuotaWrite, Label: "用户平台配额管理", Category: "billing", Access: domain.CapabilityAccessWrite, Method: http.MethodPut, Endpoint: "/api/v1/admin/users/{id}/platform-quotas", DependsOn: CapabilitySub2APIPlatformQuotaRead},
	})
}

func (CPAMP) DiscoverCapabilities(ctx context.Context, target Target, credential Credential, version string) []domain.InstanceCapability {
	headers := managementHeaders(strings.TrimSpace(credential["admin_key"]))
	return discoverCapabilities(ctx, target, version, headers, []capabilitySpec{
		{ID: "cpamp.health.read", Label: "服务健康", Category: "health", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/health", Probe: true},
		{ID: "cpamp.collector_status.read", Label: "采集器状态", Category: "resources", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/status", Probe: true},
		{ID: "cpamp.analytics.read", Label: "持久化分析", Category: "usage", Access: domain.CapabilityAccessRead, Method: http.MethodGet, Endpoint: "/v0/management/monitoring/analytics", Probe: true},
	})
}

func discoverCapabilities(ctx context.Context, target Target, version string, headers map[string]string, specs []capabilitySpec) []domain.InstanceCapability {
	checkedAt := time.Now().UTC()
	client, clientErr := newRemoteClient(target)
	results := make(map[string]domain.InstanceCapability, len(specs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, spec := range specs {
		if !spec.Probe {
			continue
		}
		spec := spec
		wg.Add(1)
		go func() {
			defer wg.Done()
			capability := capabilityFromSpec(spec, checkedAt)
			if clientErr != nil {
				capability.State = domain.CapabilityUnknown
				capability.Reason = "无法创建安全探测客户端"
			} else if versionBlocked(version, spec.MinimumVersion) {
				capability.State = domain.CapabilityBlocked
				capability.Reason = versionReason(version, spec.MinimumVersion)
			} else {
				response, err := client.getSensitiveResponse(ctx, spec.Endpoint, headers)
				if err == nil {
					clear(response.Body)
					capability.State = domain.CapabilitySupported
					capability.Evidence = "HTTP " + strconv.Itoa(response.StatusCode)
					capability.Reason = "只读端点探测成功"
				} else {
					capability.State, capability.Reason, capability.Evidence = classifyCapabilityError(err)
				}
			}
			mu.Lock()
			results[spec.ID] = capability
			mu.Unlock()
		}()
	}
	wg.Wait()

	for _, spec := range specs {
		if spec.Probe {
			continue
		}
		capability := capabilityFromSpec(spec, checkedAt)
		dependency, exists := results[spec.DependsOn]
		switch {
		case versionBlocked(version, spec.MinimumVersion):
			capability.State = domain.CapabilityBlocked
			capability.Reason = versionReason(version, spec.MinimumVersion)
		case !exists:
			capability.State = domain.CapabilityUnknown
			capability.Reason = "缺少用于推导写能力的读取证据"
		case dependency.State != domain.CapabilitySupported:
			capability.State = dependency.State
			capability.Reason = "依赖能力 " + spec.DependsOn + " 不可用：" + dependency.Reason
			capability.Evidence = dependency.Evidence
		default:
			capability.State = domain.CapabilitySupported
			capability.Reason = "由已验证读取端点推导，未发送写请求"
			capability.Evidence = "depends on " + spec.DependsOn
		}
		results[spec.ID] = capability
	}

	values := make([]domain.InstanceCapability, 0, len(results))
	for _, capability := range results {
		values = append(values, capability)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].ID < values[j].ID })
	return values
}

func capabilityFromSpec(spec capabilitySpec, checkedAt time.Time) domain.InstanceCapability {
	return domain.InstanceCapability{
		ID: spec.ID, Label: spec.Label, Category: spec.Category, State: domain.CapabilityUnknown,
		Access: spec.Access, Method: spec.Method, Endpoint: spec.Endpoint,
		MinimumVersion: spec.MinimumVersion, ProbedAt: checkedAt,
	}
}

func classifyCapabilityError(err error) (string, string, string) {
	var status int
	for _, candidate := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed} {
		if IsStatus(err, candidate) {
			status = candidate
			break
		}
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return domain.CapabilityDenied, "管理凭证无权访问该端点", "HTTP " + strconv.Itoa(status)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return domain.CapabilityMissing, "当前实例未提供该端点", "HTTP " + strconv.Itoa(status)
	default:
		return domain.CapabilityUnknown, "探测失败：" + truncate(err.Error(), 160), "request failed"
	}
}

func versionBlocked(version, minimum string) bool {
	minimum = strings.TrimSpace(minimum)
	if minimum == "" {
		return false
	}
	wanted, wantedOK := parseCPAVersion(minimum)
	current, currentOK := parseCPAVersion(version)
	if !wantedOK || !currentOK {
		return false
	}
	for index := range current {
		if current[index] != wanted[index] {
			return current[index] < wanted[index]
		}
	}
	return false
}

func versionReason(version, minimum string) string {
	return fmt.Sprintf("当前版本 %s 低于最低要求 %s", strings.TrimSpace(version), strings.TrimSpace(minimum))
}
