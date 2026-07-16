package application

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
)

const tenantOperationsMaximumRange = 90 * 24 * time.Hour

type tenantSignalTotals struct {
	requests        int64
	errors          int64
	charge          int64
	cost            int64
	chargeAvailable bool
	costAvailable   bool
	currency        string
	lastActivity    *time.Time
}

type tenantDaySource struct {
	requests  int64
	errors    int64
	charge    int64
	cost      int64
	hasCharge bool
	hasCost   bool
	currency  string
}

func (s *Service) TenantOperations(ctx context.Context, filter domain.TenantOperationsFilter) (domain.TenantOperationsReport, error) {
	if filter.From.IsZero() || filter.To.IsZero() || !filter.From.Before(filter.To) {
		return domain.TenantOperationsReport{}, errors.New("tenant operations range is invalid")
	}
	if filter.To.Sub(filter.From) > tenantOperationsMaximumRange {
		return domain.TenantOperationsReport{}, errors.New("tenant operations range must not exceed 90 days")
	}
	instances, err := s.store.ListInstances(ctx)
	if err != nil {
		return domain.TenantOperationsReport{}, err
	}
	resources, err := s.listTenantResources(ctx, filter.InstanceID)
	if err != nil {
		return domain.TenantOperationsReport{}, err
	}
	budgets, err := s.store.ListTenantBudgets(ctx, filter.InstanceID)
	if err != nil {
		return domain.TenantOperationsReport{}, err
	}
	signalFrom := filter.From
	if candidate := filter.To.AddDate(0, 0, -31); candidate.Before(signalFrom) {
		signalFrom = candidate
	}
	signals, err := s.store.ListTenantEconomicSignals(ctx, domain.TenantOperationsFilter{
		InstanceID: filter.InstanceID, From: signalFrom, To: filter.To,
	})
	if err != nil {
		return domain.TenantOperationsReport{}, err
	}
	approvals, err := s.store.ListManagementApprovals(ctx, domain.ManagementApprovalFilter{
		Status: domain.ManagementApprovalPending, InstanceID: filter.InstanceID, Limit: 500,
	})
	if err != nil {
		return domain.TenantOperationsReport{}, err
	}
	return buildTenantOperationsReport(filter, s.now(), instances, resources, budgets, signals, approvals), nil
}

func (s *Service) listTenantResources(ctx context.Context, instanceID string) ([]domain.ExternalResource, error) {
	result := make([]domain.ExternalResource, 0)
	for offset := 0; ; offset += 500 {
		page, err := s.store.ListResources(ctx, domain.ResourceFilter{
			InstanceID: instanceID, IncludeDeleted: false, Offset: offset, Limit: 500,
		})
		if err != nil {
			return nil, err
		}
		for _, resource := range page.Items {
			if isTenantResourceKind(resource.Kind) {
				result = append(result, resource)
			}
		}
		if !page.Pagination.HasMore {
			break
		}
	}
	return result, nil
}

func (s *Service) UpdateTenantBudget(ctx context.Context, resourceID string, input domain.TenantBudgetInput) (domain.TenantBudget, error) {
	resourceID = strings.TrimSpace(resourceID)
	input.Currency = strings.ToUpper(strings.TrimSpace(input.Currency))
	input.Period = strings.TrimSpace(input.Period)
	if resourceID == "" || input.AmountMicrounits <= 0 || len(input.Currency) < 1 || len(input.Currency) > 16 {
		return domain.TenantBudget{}, errors.New("tenant budget amount and currency are required")
	}
	if input.Period != "weekly" && input.Period != "monthly" && input.Period != "rolling_30d" {
		return domain.TenantBudget{}, errors.New("tenant budget period must be weekly, monthly, or rolling_30d")
	}
	if math.IsNaN(input.WarningPercent) || math.IsInf(input.WarningPercent, 0) || input.WarningPercent <= 0 || input.WarningPercent > 100 {
		return domain.TenantBudget{}, errors.New("tenant budget warningPercent must be greater than 0 and at most 100")
	}
	return s.store.UpsertTenantBudget(ctx, domain.TenantBudget{
		ResourceID: resourceID, AmountMicrounits: input.AmountMicrounits,
		Currency: input.Currency, Period: input.Period, WarningPercent: input.WarningPercent,
		Revision: input.ExpectedRevision, UpdatedBy: identity.Actor(ctx), UpdatedAt: s.now(),
	})
}

func buildTenantOperationsReport(
	filter domain.TenantOperationsFilter,
	generatedAt time.Time,
	instances []domain.Instance,
	resources []domain.ExternalResource,
	budgets []domain.TenantBudget,
	signals []domain.TenantEconomicSignal,
	approvals []domain.ManagementApproval,
) domain.TenantOperationsReport {
	report := domain.TenantOperationsReport{
		GeneratedAt: generatedAt, From: filter.From, To: filter.To,
		Points: []domain.TenantOperationsPoint{}, Tenants: []domain.TenantOperationsTenant{},
		Catalog: []domain.TenantCatalogItem{}, Coverage: []domain.TenantDataCoverage{},
	}
	instanceByID := make(map[string]domain.Instance, len(instances))
	for _, instance := range instances {
		instanceByID[instance.ID] = instance
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	users := make(map[string]domain.ExternalResource)
	credentials := make(map[string]int)
	subscriptions := make(map[string]int)
	coverageKinds := make(map[string]map[string]bool)
	for _, resource := range resources {
		instance := instanceByID[resource.InstanceID]
		tenantID := tenantExternalID(resource)
		if coverageKinds[resource.InstanceID] == nil {
			coverageKinds[resource.InstanceID] = make(map[string]bool)
		}
		coverageKinds[resource.InstanceID][resource.Kind] = true
		if resource.Kind == domain.TenantResourceUser {
			users[tenantKey(resource.InstanceID, resource.ExternalID)] = resource
			tenantID = resource.ExternalID
		}
		if resource.Kind == domain.TenantResourceToken {
			credentials[tenantKey(resource.InstanceID, tenantID)]++
		}
		if resource.Kind == domain.TenantResourceSubscription && resourceStatusActive(resource.Status) {
			subscriptions[tenantKey(resource.InstanceID, tenantID)]++
		}
		if query == "" || strings.Contains(strings.ToLower(resource.DisplayName), query) ||
			strings.Contains(strings.ToLower(resource.ExternalID), query) ||
			strings.Contains(strings.ToLower(instance.Name), query) {
			report.Catalog = append(report.Catalog, domain.TenantCatalogItem{
				ResourceID: resource.ID, InstanceID: resource.InstanceID, InstanceName: instance.Name,
				Platform: instance.Kind, Kind: resource.Kind, ExternalID: resource.ExternalID,
				TenantExternalID: tenantID, Name: resource.DisplayName, Status: resource.Status,
				Attributes: resource.Attributes, LastSeenAt: resource.LastSeenAt,
			})
		}
	}

	totals, daily, margins := normalizeTenantSignals(signals, filter.From, filter.To)
	budgetByResource := make(map[string]domain.TenantBudget, len(budgets))
	for _, budget := range budgets {
		budgetByResource[budget.ResourceID] = budget
	}
	maxRequests := int64(0)
	for key, resource := range users {
		instance := instanceByID[resource.InstanceID]
		if query != "" && !strings.Contains(strings.ToLower(resource.DisplayName), query) &&
			!strings.Contains(strings.ToLower(resource.ExternalID), query) &&
			!strings.Contains(strings.ToLower(instance.Name), query) {
			continue
		}
		values := totals[key]
		margin, hasMargin := margins[key]
		if !values.chargeAvailable && hasMargin && margin.chargeAvailable {
			values.charge, values.chargeAvailable, values.currency = margin.charge, true, margin.currency
		}
		if hasMargin && margin.costAvailable {
			values.cost, values.costAvailable = margin.cost, true
			if values.currency == "" {
				values.currency = margin.currency
			}
		}
		tenant := domain.TenantOperationsTenant{
			ResourceID: resource.ID, InstanceID: resource.InstanceID, InstanceName: instance.Name,
			Platform: instance.Kind, ExternalID: resource.ExternalID, Name: resource.DisplayName,
			Status: resource.Status, Currency: firstNonEmpty(attributeString(resource.Attributes, "currency"), values.currency, "USD"),
			CredentialCount: credentials[key], ActiveSubscriptionCount: subscriptions[key],
			Requests: values.requests, Errors: values.errors,
			Revenue:  moneyMetric(values.charge, values.chargeAvailable, values.currency, "上游未提供租户收入"),
			Cost:     moneyMetric(values.cost, values.costAvailable, values.currency, "上游未提供可归因的租户成本"),
			Coverage: tenantCoverage(values, credentials[key], subscriptions[key]),
		}
		tenant.GrossMargin = grossMarginMetric(tenant.Revenue, tenant.Cost)
		tenant.ErrorRatePercent = ratioPercent(values.errors, values.requests)
		tenant.GrossMarginPercent = marginPercent(tenant.GrossMargin, tenant.Revenue)
		tenant.BalanceMicrounits = attributeInt64Pointer(resource.Attributes, "balanceMicrounits", "quotaMicrounits")
		tenant.LastActivityAt = values.lastActivity
		burnTotal := tenantChargeInWindow(daily[key], filter.To.AddDate(0, 0, -7), filter.To)
		burnRate := burnTotal / 7
		if burnTotal > 0 {
			tenant.BurnRate7dMicrounits = &burnRate
			if tenant.BalanceMicrounits != nil && burnRate > 0 {
				days := float64(*tenant.BalanceMicrounits) / float64(burnRate)
				if days >= 0 && days <= 36500 {
					exhaustion := filter.To.Add(time.Duration(days * float64(24*time.Hour)))
					tenant.EstimatedExhaustionAt = &exhaustion
				}
			}
		}
		if budget, exists := budgetByResource[resource.ID]; exists {
			tenant.Budget = buildTenantBudgetStatus(budget, daily[key], filter.To)
		}
		if values.requests > maxRequests {
			maxRequests = values.requests
		}
		report.Tenants = append(report.Tenants, tenant)
	}
	for index := range report.Tenants {
		tenant := &report.Tenants[index]
		errorComponent := 0.0
		if tenant.ErrorRatePercent != nil {
			errorComponent = math.Min(*tenant.ErrorRatePercent, 100) * 0.7
		}
		volumeComponent := 0.0
		if maxRequests > 0 {
			volumeComponent = 30 * math.Log1p(float64(tenant.Requests)) / math.Log1p(float64(maxRequests))
		}
		tenant.AnomalyScore = math.Round(math.Min(errorComponent+volumeComponent, 100)*10) / 10
	}
	sort.Slice(report.Tenants, func(i, j int) bool {
		if report.Tenants[i].AnomalyScore != report.Tenants[j].AnomalyScore {
			return report.Tenants[i].AnomalyScore > report.Tenants[j].AnomalyScore
		}
		return strings.ToLower(report.Tenants[i].Name) < strings.ToLower(report.Tenants[j].Name)
	})
	sort.Slice(report.Catalog, func(i, j int) bool {
		if report.Catalog[i].Kind != report.Catalog[j].Kind {
			return report.Catalog[i].Kind < report.Catalog[j].Kind
		}
		return strings.ToLower(report.Catalog[i].Name) < strings.ToLower(report.Catalog[j].Name)
	})
	report.Points = tenantOperationsPoints(filter, daily)
	report.Coverage = tenantCoverageByInstance(instances, coverageKinds, signals)
	report.Summary = summarizeTenantOperations(report.Tenants, len(approvals))
	return report
}

func normalizeTenantSignals(signals []domain.TenantEconomicSignal, from, to time.Time) (
	map[string]tenantSignalTotals,
	map[string]map[time.Time]tenantSignalTotals,
	map[string]tenantSignalTotals,
) {
	byTenantDaySource := make(map[string]map[time.Time]map[string]*tenantDaySource)
	margins := make(map[string]tenantSignalTotals)
	marginEnd := make(map[string]time.Time)
	for _, signal := range signals {
		key := tenantKey(signal.InstanceID, signal.TenantExternalID)
		if signal.AggregateWindow || signal.Source == domain.TenantSourceMarginWindow {
			if current, exists := marginEnd[key]; !exists || signal.BucketEnd.After(current) {
				margins[key] = tenantSignalTotals{
					requests: signal.Requests, errors: signal.Errors, charge: signal.ChargeMicrounits,
					cost: signal.CostMicrounits, chargeAvailable: signal.ChargeAvailable,
					costAvailable: signal.CostAvailable, currency: signal.Currency,
				}
				marginEnd[key] = signal.BucketEnd
			}
			continue
		}
		if !signal.BucketEnd.After(from) || !signal.BucketStart.Before(to) {
			continue
		}
		day := utcDay(signal.BucketStart)
		if byTenantDaySource[key] == nil {
			byTenantDaySource[key] = make(map[time.Time]map[string]*tenantDaySource)
		}
		if byTenantDaySource[key][day] == nil {
			byTenantDaySource[key][day] = make(map[string]*tenantDaySource)
		}
		value := byTenantDaySource[key][day][signal.Source]
		if value == nil {
			value = &tenantDaySource{}
			byTenantDaySource[key][day][signal.Source] = value
		}
		value.requests += signal.Requests
		value.errors += signal.Errors
		if signal.ChargeAvailable {
			value.charge += signal.ChargeMicrounits
			value.hasCharge = true
		}
		if signal.CostAvailable {
			value.cost += signal.CostMicrounits
			value.hasCost = true
		}
		value.currency = firstNonEmpty(value.currency, signal.Currency)
	}
	totals := make(map[string]tenantSignalTotals)
	daily := make(map[string]map[time.Time]tenantSignalTotals)
	for key, days := range byTenantDaySource {
		daily[key] = make(map[time.Time]tenantSignalTotals)
		for day, sources := range days {
			selected := selectTenantDaySource(sources)
			value := tenantSignalTotals{
				requests: selected.requests, errors: selected.errors, charge: selected.charge,
				cost: selected.cost, chargeAvailable: selected.hasCharge,
				costAvailable: selected.hasCost, currency: selected.currency,
			}
			activity := day.Add(24 * time.Hour)
			value.lastActivity = &activity
			daily[key][day] = value
			total := totals[key]
			total.requests += value.requests
			total.errors += value.errors
			if value.chargeAvailable {
				total.charge += value.charge
				total.chargeAvailable = true
			}
			if value.costAvailable {
				total.cost += value.cost
				total.costAvailable = true
			}
			total.currency = firstNonEmpty(total.currency, value.currency)
			if total.lastActivity == nil || activity.After(*total.lastActivity) {
				total.lastActivity = &activity
			}
			totals[key] = total
		}
	}
	return totals, daily, margins
}

func selectTenantDaySource(sources map[string]*tenantDaySource) tenantDaySource {
	if value := sources[domain.TenantSourceDaily]; value != nil {
		return *value
	}
	var result tenantDaySource
	for _, value := range sources {
		result.requests += value.requests
		result.errors += value.errors
		if value.hasCharge {
			result.charge += value.charge
			result.hasCharge = true
		}
		if value.hasCost {
			result.cost += value.cost
			result.hasCost = true
		}
		result.currency = firstNonEmpty(result.currency, value.currency)
	}
	return result
}

func tenantOperationsPoints(filter domain.TenantOperationsFilter, daily map[string]map[time.Time]tenantSignalTotals) []domain.TenantOperationsPoint {
	result := make([]domain.TenantOperationsPoint, 0)
	for day := utcDay(filter.From); day.Before(filter.To); day = day.AddDate(0, 0, 1) {
		var revenue, cost int64
		hasRevenue, hasCost := false, false
		for _, values := range daily {
			value, exists := values[day]
			if !exists {
				continue
			}
			if value.chargeAvailable {
				revenue += value.charge
				hasRevenue = true
			}
			if value.costAvailable {
				cost += value.cost
				hasCost = true
			}
		}
		revenueMetric := moneyMetric(revenue, hasRevenue, "USD", "该日无租户收入数据")
		costMetric := moneyMetric(cost, hasCost, "USD", "上游仅提供聚合成本窗口")
		result = append(result, domain.TenantOperationsPoint{
			Timestamp: day, Revenue: revenueMetric, Cost: costMetric,
			GrossMargin: grossMarginMetric(revenueMetric, costMetric),
		})
	}
	return result
}

func summarizeTenantOperations(tenants []domain.TenantOperationsTenant, pendingApprovals int) domain.TenantOperationsSummary {
	summary := domain.TenantOperationsSummary{Tenants: len(tenants), PendingApprovals: pendingApprovals}
	revenueAvailable, costAvailable, marginAvailable := 0, 0, 0
	for _, tenant := range tenants {
		if resourceStatusActive(tenant.Status) {
			summary.ActiveTenants++
		}
		summary.Credentials += tenant.CredentialCount
		summary.ActiveSubscriptions += tenant.ActiveSubscriptionCount
		summary.Requests += tenant.Requests
		summary.Errors += tenant.Errors
		if tenant.Revenue.State == "available" {
			summary.Revenue.Microunits += tenant.Revenue.Microunits
			revenueAvailable++
		}
		if tenant.Cost.State == "available" {
			summary.Cost.Microunits += tenant.Cost.Microunits
			costAvailable++
		}
		if tenant.GrossMargin.State == "available" {
			summary.GrossMargin.Microunits += tenant.GrossMargin.Microunits
			marginAvailable++
		}
		if tenant.Budget != nil && (tenant.Budget.State == "warning" || tenant.Budget.State == "exceeded") {
			summary.BudgetsAtRisk++
		}
	}
	summary.ErrorRatePercent = ratioPercent(summary.Errors, summary.Requests)
	summary.Revenue = summaryMoneyMetric(summary.Revenue.Microunits, revenueAvailable, len(tenants), "租户收入未采集")
	summary.Cost = summaryMoneyMetric(summary.Cost.Microunits, costAvailable, len(tenants), "租户成本未采集")
	summary.GrossMargin = summaryMoneyMetric(summary.GrossMargin.Microunits, marginAvailable, len(tenants), "收入或成本覆盖不足")
	summary.GrossMarginPercent = marginPercent(summary.GrossMargin, summary.Revenue)
	return summary
}

func tenantCoverageByInstance(instances []domain.Instance, kinds map[string]map[string]bool, signals []domain.TenantEconomicSignal) []domain.TenantDataCoverage {
	hasRevenue := make(map[string]bool)
	hasCost := make(map[string]bool)
	lastSeen := make(map[string]time.Time)
	for _, signal := range signals {
		hasRevenue[signal.InstanceID] = hasRevenue[signal.InstanceID] || signal.ChargeAvailable
		hasCost[signal.InstanceID] = hasCost[signal.InstanceID] || signal.CostAvailable
		if signal.BucketEnd.After(lastSeen[signal.InstanceID]) {
			lastSeen[signal.InstanceID] = signal.BucketEnd
		}
	}
	result := make([]domain.TenantDataCoverage, 0)
	for _, instance := range instances {
		if instance.Kind != domain.PlatformNewAPI && instance.Kind != domain.PlatformSub2API {
			continue
		}
		coverage := domain.TenantDataCoverage{
			InstanceID: instance.ID, InstanceName: instance.Name, Platform: instance.Kind,
			Users:         coverageState(kinds[instance.ID][domain.TenantResourceUser]),
			Credentials:   coverageState(kinds[instance.ID][domain.TenantResourceToken]),
			Subscriptions: coverageState(kinds[instance.ID][domain.TenantResourceSubscription]),
			Revenue:       coverageState(hasRevenue[instance.ID]), Cost: coverageState(hasCost[instance.ID]),
		}
		if value := lastSeen[instance.ID]; !value.IsZero() {
			coverage.LastSeenAt = &value
		}
		if coverage.Cost == "unavailable" {
			coverage.Reason = "官方接口未提供可按日归因的成本；毛差仅在收入和成本同时存在时计算"
		}
		result = append(result, coverage)
	}
	sort.Slice(result, func(i, j int) bool {
		return strings.ToLower(result[i].InstanceName) < strings.ToLower(result[j].InstanceName)
	})
	return result
}

func buildTenantBudgetStatus(budget domain.TenantBudget, daily map[time.Time]tenantSignalTotals, to time.Time) *domain.TenantBudgetStatus {
	from := to.AddDate(0, 0, -30)
	switch budget.Period {
	case "weekly":
		from = to.AddDate(0, 0, -7)
	case "monthly":
		from = time.Date(to.UTC().Year(), to.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	spent := tenantChargeInWindow(daily, from, to)
	utilization := float64(spent) * 100 / float64(budget.AmountMicrounits)
	state := "ok"
	if utilization >= 100 {
		state = "exceeded"
	} else if utilization >= budget.WarningPercent {
		state = "warning"
	}
	return &domain.TenantBudgetStatus{
		Budget: budget, SpentMicrounits: spent, UtilizationPercent: &utilization,
		State: state, WindowFrom: from, WindowTo: to,
	}
}

func tenantChargeInWindow(values map[time.Time]tenantSignalTotals, from, to time.Time) int64 {
	var total int64
	for day, value := range values {
		if !day.Before(from) && day.Before(to) && value.chargeAvailable {
			total += value.charge
		}
	}
	return total
}

func moneyMetric(value int64, available bool, currency, reason string) domain.TenantMoneyMetric {
	if !available {
		return domain.TenantMoneyMetric{State: "unavailable", Currency: firstNonEmpty(currency, "USD"), Reason: reason}
	}
	return domain.TenantMoneyMetric{State: "available", Microunits: value, Currency: firstNonEmpty(currency, "USD")}
}

func summaryMoneyMetric(value int64, available, total int, reason string) domain.TenantMoneyMetric {
	if available == 0 {
		return domain.TenantMoneyMetric{State: "unavailable", Currency: "USD", Reason: reason}
	}
	state := "available"
	if available < total {
		state = "partial"
	}
	return domain.TenantMoneyMetric{State: state, Microunits: value, Currency: "USD", Reason: map[bool]string{true: "部分租户缺少该指标"}[state == "partial"]}
}

func grossMarginMetric(revenue, cost domain.TenantMoneyMetric) domain.TenantMoneyMetric {
	if revenue.State != "available" || cost.State != "available" {
		return domain.TenantMoneyMetric{State: "unavailable", Currency: firstNonEmpty(revenue.Currency, cost.Currency, "USD"), Reason: "收入和成本必须同时可用"}
	}
	return domain.TenantMoneyMetric{State: "available", Microunits: revenue.Microunits - cost.Microunits, Currency: firstNonEmpty(revenue.Currency, cost.Currency, "USD")}
}

func marginPercent(margin, revenue domain.TenantMoneyMetric) *float64 {
	if margin.State != "available" || revenue.State != "available" || revenue.Microunits == 0 {
		return nil
	}
	value := float64(margin.Microunits) * 100 / float64(revenue.Microunits)
	return &value
}

func ratioPercent(numerator, denominator int64) *float64 {
	if denominator <= 0 {
		return nil
	}
	value := float64(numerator) * 100 / float64(denominator)
	return &value
}

func tenantExternalID(resource domain.ExternalResource) string {
	return firstNonEmpty(attributeString(resource.Attributes, "tenantExternalId", "userId"), resource.ExternalID)
}

func attributeString(attributes map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := attributes[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func attributeInt64Pointer(attributes map[string]any, keys ...string) *int64 {
	for _, key := range keys {
		switch value := attributes[key].(type) {
		case int64:
			result := value
			return &result
		case int:
			result := int64(value)
			return &result
		case float64:
			if value >= 0 && value <= math.MaxInt64 && math.Trunc(value) == value {
				result := int64(value)
				return &result
			}
		case string:
			if parsed, err := strconv.ParseInt(value, 10, 64); err == nil && parsed >= 0 {
				return &parsed
			}
		}
	}
	return nil
}

func tenantCoverage(values tenantSignalTotals, credentials, subscriptions int) []string {
	result := []string{"user"}
	if credentials > 0 {
		result = append(result, "credentials")
	}
	if subscriptions > 0 {
		result = append(result, "subscriptions")
	}
	if values.chargeAvailable {
		result = append(result, "revenue")
	}
	if values.costAvailable {
		result = append(result, "cost")
	}
	return result
}

func resourceStatusActive(status string) bool {
	status = strings.ToLower(strings.TrimSpace(status))
	return status == "active" || status == "enabled" || status == "valid" || status == "1"
}

func coverageState(value bool) string {
	if value {
		return "available"
	}
	return "unavailable"
}

func isTenantResourceKind(kind string) bool {
	switch kind {
	case domain.TenantResourceUser, domain.TenantResourceToken, domain.TenantResourceSubscription,
		domain.TenantResourceRedemption, domain.TenantResourceQuota, domain.TenantResourcePlan:
		return true
	default:
		return false
	}
}

func tenantKey(instanceID, tenantID string) string { return instanceID + "\x00" + tenantID }

func utcDay(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
