export type PlatformKind = 'cliproxyapi' | 'cpamp' | 'sub2api' | 'newapi'

export type HealthStatus = 'unknown' | 'healthy' | 'degraded' | 'down'

export type MeasurementLayer = 'edge' | 'upstream'

export type StoreKind = 'memory' | 'postgres'

export interface RuntimeStatus {
  status: string
  store: StoreKind
  demoMode: boolean
  checkedAt: string
}

export interface Instance {
  id: string
  kind: PlatformKind
  measurementLayer: MeasurementLayer
  name: string
  baseUrl: string
  enabled: boolean
  verifyTls: boolean
  timeoutMs: number
  collectionIntervalSeconds: number
  status: HealthStatus
  latencyMs?: number
  version?: string
  lastSeenAt?: string
  lastError?: string
  capabilities: string[]
  credentialConfigured: boolean
  configRevision: number
  createdAt: string
  updatedAt: string
}

export interface DashboardMetric {
  label: string
  value: number
  unit: string
  delta?: number
  layer?: 'edge' | 'upstream'
  precision?: number
}

export interface TimeseriesPoint {
  timestamp: string
  edgeRequests: number
  upstreamAttempts: number
  errors: number
}

export type AlertSeverity = 'info' | 'warning' | 'critical'

export type AlertIncidentStatus = 'open' | 'acknowledged' | 'silenced' | 'resolved'

export type AlertRuleType =
  | 'instance_down'
  | 'collector_stale'
  | 'resource_unavailable'
  | 'collection_failures'
  | 'usage_threshold'
  | 'cost_budget'

export interface AlertIncident {
  id: string
  ruleId: string
  ruleName: string
  ruleType: AlertRuleType
  severity: AlertSeverity
  status: AlertIncidentStatus
  title: string
  detail: string
  instanceId?: string
  instanceName?: string
  resourceKind?: string
  value: number
  threshold: number
  context: Record<string, unknown>
  firstTriggeredAt: string
  lastTriggeredAt: string
  occurrenceCount: number
  acknowledgedAt?: string
  acknowledgedBy?: string
  silencedUntil?: string
  silencedBy?: string
  resolvedAt?: string
  updatedAt: string
}

export interface AlertIncidentSummary {
  active: number
  open: number
  acknowledged: number
  silenced: number
  resolved: number
  critical: number
  warning: number
  info: number
}

export interface AlertIncidentPage {
  items: AlertIncident[]
  summary: AlertIncidentSummary
  pagination: ResourcePagination
}

export interface AlertRule {
  id: string
  name: string
  type: AlertRuleType
  severity: AlertSeverity
  enabled: boolean
  builtin: boolean
  instanceId?: string
  instanceName?: string
  stream?: 'health' | 'resources' | 'usage' | 'requests'
  resourceKind?: string
  metric?: 'requests' | 'attempts' | 'errors' | 'total_tokens'
  threshold: number
  windowSeconds: number
  consecutiveFailures: number
  staleAfterSeconds: number
  createdAt: string
  updatedAt: string
}

export interface AlertTimelineEvent {
  id: number
  incidentId: string
  type: string
  actor: string
  message: string
  details: Record<string, unknown>
  occurredAt: string
}

export interface ResourceRiskGroup {
  instanceId: string
  instanceName: string
  kind: string
  count: number
  samples: ExternalResource[]
}

export interface NotificationChannel {
  id: string
  name: string
  type: 'webhook' | 'telegram' | 'email'
  enabled: boolean
  configured: boolean
  target: string
  createdAt: string
  updatedAt: string
}

export interface NotificationDelivery {
  id: string
  incidentId?: string
  channelId: string
  channelName: string
  channelType: NotificationChannel['type']
  eventType: 'opened' | 'resolved' | 'test'
  status: 'pending' | 'sending' | 'delivered' | 'failed'
  attemptCount: number
  nextAttemptAt: string
  lastAttemptAt?: string
  deliveredAt?: string
  responseStatus?: number
  errorCode?: string
  createdAt: string
  updatedAt: string
}

export interface DashboardOverview {
  generatedAt: string
  demoMode: boolean
  summary: {
    overall: HealthStatus
    total: number
    healthy: number
    degraded: number
    down: number
  }
  alertSummary?: AlertIncidentSummary
  metrics: DashboardMetric[]
  timeseries: TimeseriesPoint[]
  instances: Instance[]
  incidents: AlertIncident[]
  riskResources?: ResourceRiskGroup[]
  topologyRelations?: TopologyRelation[]
}

export type TopologyRelationType = 'manages' | 'routes_to'

export type TopologyMetricState = 'observed' | 'estimated' | 'partial' | 'unavailable'

export interface TopologyRelation {
  id: string
  type: TopologyRelationType
  sourceInstanceId: string
  sourceInstanceName: string
  sourceKind: PlatformKind
  sourceResourceId?: string
  sourceResourceName?: string
  sourceResourceKind?: string
  targetInstanceId: string
  targetInstanceName: string
  targetKind: PlatformKind
  enabled: boolean
  trafficSharePercent: number
  notes?: string
  createdAt: string
  updatedAt: string
}

export interface TopologyMetricValue {
  value: number
  unit: string
  state: TopologyMetricState
  detail?: string
}

export interface TopologyCapacity {
  instanceId: string
  instanceName: string
  kind: PlatformKind
  resourceKinds: string[]
  totalResources: number
  availableResources: number
  unavailableResources: number
  unknownResources: number
  attentionResources: number
  availabilityPercent: number
  loadPerAvailable: TopologyMetricValue
  usage: UsageMetricSet
  availableMetrics: string[]
  resourceStreamState: string
  usageStreamState: string
  lastResourceSyncAt?: string
  lastUsageSyncAt?: string
}

export interface TopologyFault {
  id: string
  chainId?: string
  relationId?: string
  stage: string
  severity: 'critical' | 'warning' | 'info'
  code: string
  title: string
  detail: string
}

export interface TopologyChainMetrics {
  edgeRequests: TopologyMetricValue
  entrySuccessRate: TopologyMetricValue
  upstreamAttempts: TopologyMetricValue
  upstreamSuccessRate: TopologyMetricValue
  retryAmplification: TopologyMetricValue
  edgeCost: TopologyMetricValue
  upstreamCost: TopologyMetricValue
  costDifference: TopologyMetricValue
}

export interface TopologyChain {
  id: string
  relation: TopologyRelation
  source: Instance
  sourceResource?: ExternalResource
  target: Instance
  status: 'healthy' | 'risk' | 'broken'
  metrics: TopologyChainMetrics
  capacity: TopologyCapacity
  faults: TopologyFault[]
}

export interface TopologySummary {
  configuredRoutes: number
  managementLinks: number
  healthyRoutes: number
  riskRoutes: number
  brokenRoutes: number
  unlinkedChannels: number
  availableCapacity: number
  totalCapacity: number
  exactAttributions: number
  estimatedAttributions: number
  unavailableAttributions: number
  edgeRequests: TopologyMetricValue
  upstreamAttempts: TopologyMetricValue
  retryAmplification: TopologyMetricValue
  costDifference: TopologyMetricValue
}

export interface TopologyReport {
  generatedAt: string
  from: string
  to: string
  summary: TopologySummary
  instances: Instance[]
  relations: TopologyRelation[]
  managementLinks: TopologyRelation[]
  edgeChannels: ExternalResource[]
  unlinkedChannels: ExternalResource[]
  chains: TopologyChain[]
  capacities: TopologyCapacity[]
  faults: TopologyFault[]
}

export interface CreateInstanceInput {
  kind: PlatformKind
  name: string
  baseUrl: string
  verifyTls: boolean
  timeoutMs: number
  collectionIntervalSeconds: number
  credential: Record<string, string>
}

export interface ProbeResult {
  status: HealthStatus
  latencyMs: number
  version?: string
  message: string
  capabilities: string[]
  capabilityMatrix: InstanceCapability[]
  checkedAt: string
}

export type CapabilityState = 'supported' | 'missing' | 'denied' | 'blocked' | 'unknown'

export interface InstanceCapability {
  instanceId?: string
  id: string
  label: string
  category: string
  state: CapabilityState
  access: 'read' | 'write' | 'read_write' | 'execute' | string
  method?: string
  endpoint?: string
  minimumVersion?: string
  reason?: string
  evidence?: string
  probedAt: string
}

export interface DiagnosticFinding {
  severity: 'critical' | 'warning' | 'info'
  code: string
  title: string
  detail: string
  recommendation?: string
  stream?: string
}

export interface DiagnosticCheck {
  id: string
  label: string
  state: 'pass' | 'fail' | 'warning' | 'unknown'
  detail: string
}

export interface CPAUsageDiagnostic {
  state: 'healthy' | 'needs_attention' | 'critical' | string
  summary: string
  checks: DiagnosticCheck[]
}

export interface InstanceDiagnostic {
  instance: Instance
  capabilities: InstanceCapability[]
  streams: CollectionStreamStatus[]
  findings: DiagnosticFinding[]
  plugins: ExternalResource[]
  managementLinks?: TopologyRelation[]
  cpaUsage?: CPAUsageDiagnostic
}

export interface DiagnosticsReport {
  generatedAt: string
  summary: {
    instances: number
    criticalFindings: number
    warningFindings: number
    unsupportedCapabilities: number
    plugins: number
    cpampPlugins: number
  }
  instances: InstanceDiagnostic[]
}

export interface CPAMPLinkRequest {
  mode: 'create' | 'link'
  instanceId?: string
  name?: string
  baseUrl?: string
  adminKey?: string
  verifyTls?: boolean
  timeoutMs?: number
  collectionIntervalSeconds?: number
}

export interface CPAMPLinkResult {
  plugin: ExternalResource
  cpaInstance: Instance
  cpampInstance: Instance
  relation: TopologyRelation
  created: boolean
}

export interface ExternalResource {
  id: string
  instanceId: string
  kind: string
  externalId: string
  displayName: string
  status?: string
  attributes: Record<string, unknown>
  firstSeenAt: string
  lastSeenAt: string
  deletedAt?: string
  assessment?: ResourceAssessment
}

export type ResourceAvailability = 'available' | 'unavailable' | 'unknown'

export type ResourceHealthFilter =
  | 'available'
  | 'unavailable'
  | 'unknown'
  | 'attention'
  | 'stale'
  | 'retired'

export type ResourceSort = 'displayName' | 'status' | 'firstSeenAt' | 'lastSeenAt'

export interface ResourceAssessment {
  availability: ResourceAvailability
  needsAttention: boolean
  stale: boolean
  reasons: string[]
}

export interface ResourceSummary {
  total: number
  available: number
  unavailable: number
  unknown: number
  attention: number
  stale: number
  retired: number
}

export interface ResourcePagination {
  offset: number
  limit: number
  total: number
  hasMore: boolean
}

export interface ResourcePage {
  items: ExternalResource[]
  total?: number
  summary?: ResourceSummary
  pagination?: ResourcePagination
}

export interface CollectionRunSummary {
  status: string
  startedAt: string
  finishedAt?: string
  durationMs?: number
  rowsWritten: number
  errorCode?: string
}

export interface CollectionStreamStatus {
  instanceId: string
  instanceName: string
  kind: PlatformKind
  stream: string
  enabled: boolean
  state: string
  lastSuccessAt?: string
  nextRunAt: string
  failureCount: number
  lastErrorCode?: string
  latestRun?: CollectionRunSummary
}

export interface ResourceAction {
  id: string
  label: string
  confirmation: string
  tone: 'default' | 'warning' | 'danger'
}

export interface ResourceFormDefinition {
  id: string
  label: string
  description?: string
  tone: 'default' | 'warning' | 'danger'
  requiresApproval?: boolean
}

export interface ManagementFormOption {
  value: string
  label: string
}

export interface ManagementFormField {
  id: string
  label: string
  type: 'number' | 'integer' | 'boolean' | 'select' | 'multiselect' | 'command' | string
  required?: boolean
  multiple?: boolean
  min?: number
  max?: number
  options?: ManagementFormOption[]
}

export interface ManagementForm {
  id: string
  label: string
  description?: string
  revision: string
  requiresApproval?: boolean
  fields: ManagementFormField[]
  values: Record<string, unknown>
  warnings: string[]
}

export type ManagementApprovalStatus = 'pending' | 'approved' | 'rejected' | 'executing' | 'succeeded' | 'failed'

export interface ManagementApprovalEvent {
  id: number
  approvalId: string
  type: string
  actor: string
  message?: string
  details: Record<string, unknown>
  occurredAt: string
}

export interface ManagementApproval {
  id: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceId: string
  resourceName: string
  formId: string
  formLabel: string
  requestedBy: string
  decidedBy?: string
  status: ManagementApprovalStatus
  expectedRevision: string
  values: Record<string, unknown>
  preview: ManagementMutationPreview
  result: Record<string, unknown>
  errorCode?: string
  errorMessage?: string
  revision: number
  requestedAt: string
  decidedAt?: string
  startedAt?: string
  finishedAt?: string
  timeline: ManagementApprovalEvent[]
}

export interface TenantMoneyMetric {
  state: string
  microunits: number
  currency: string
  reason?: string
}

export interface TenantBudget {
  resourceId: string
  instanceId: string
  tenantExternalId: string
  amountMicrounits: number
  currency: string
  period: 'weekly' | 'monthly' | 'rolling_30d'
  warningPercent: number
  revision: number
  updatedBy: string
  updatedAt: string
}

export interface TenantBudgetStatus {
  budget: TenantBudget
  spentMicrounits: number
  utilizationPercent?: number
  state: string
  windowFrom: string
  windowTo: string
}

export interface TenantOperationsTenant {
  resourceId: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  externalId: string
  name: string
  status: string
  balanceMicrounits?: number
  currency: string
  credentialCount: number
  activeSubscriptionCount: number
  requests: number
  errors: number
  errorRatePercent?: number
  revenue: TenantMoneyMetric
  cost: TenantMoneyMetric
  grossMargin: TenantMoneyMetric
  grossMarginPercent?: number
  burnRate7dMicrounits?: number
  estimatedExhaustionAt?: string
  budget?: TenantBudgetStatus
  anomalyScore: number
  lastActivityAt?: string
  coverage: string[]
}

export interface TenantCatalogItem {
  resourceId: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  kind: string
  externalId: string
  tenantExternalId?: string
  name: string
  status: string
  attributes: Record<string, unknown>
  lastSeenAt: string
}

export interface TenantDataCoverage {
  instanceId: string
  instanceName: string
  platform: PlatformKind
  users: string
  credentials: string
  subscriptions: string
  revenue: string
  cost: string
  reason?: string
  lastSeenAt?: string
}

export interface TenantOperationsPoint {
  timestamp: string
  revenue: TenantMoneyMetric
  cost: TenantMoneyMetric
  grossMargin: TenantMoneyMetric
}

export interface TenantOperationsReport {
  generatedAt: string
  from: string
  to: string
  summary: {
    tenants: number
    activeTenants: number
    credentials: number
    activeSubscriptions: number
    pendingApprovals: number
    budgetsAtRisk: number
    requests: number
    errors: number
    errorRatePercent?: number
    revenue: TenantMoneyMetric
    cost: TenantMoneyMetric
    grossMargin: TenantMoneyMetric
    grossMarginPercent?: number
  }
  points: TenantOperationsPoint[]
  tenants: TenantOperationsTenant[]
  catalog: TenantCatalogItem[]
  coverage: TenantDataCoverage[]
}

export interface ResourceMutationRequest {
  expectedRevision: string
  values: Record<string, unknown>
}

export interface ManagementMutationPreview {
  formId: string
  actionLabel: string
  revision: string
  changed: boolean
  changedFields: string[]
  before: Record<string, unknown>
  after: Record<string, unknown>
  impact: Record<string, unknown>
  warnings: string[]
}

export interface ManagementActionResult {
  changed?: boolean
  latencyMs?: number
  balance?: number
  balanceUnit?: string
  balanceUsd?: number
}

export interface ManagementOperation {
  id: string
  instanceId: string
  resourceId: string
  actor: string
  action: string
  actionLabel: string
  status: 'running' | 'succeeded' | 'failed'
  httpStatus?: number
  startedAt: string
  finishedAt?: string
  durationMs?: number
  errorCode?: string
  result: ManagementActionResult
}

export type ManagementActionId =
  | 'enable'
  | 'disable'
  | 'test_connection'
  | 'refresh_balance'
  | 'pause_scheduling'
  | 'resume_scheduling'
  | 'recover_state'
  | 'refresh_credential'
  | 'reset_quota'

export interface ManagementPreviewItem {
  resourceId: string
  resourceName: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceKind: string
  eligible: boolean
  reason?: string
}

export interface ManagementImpact {
  resourceCount: number
  instanceCount: number
  platforms: Record<string, number>
  resourceKinds: Record<string, number>
}

export interface ManagementPreview {
  action: ManagementActionId
  actionLabel?: string
  eligible: number
  blocked: number
  impact: ManagementImpact
  items: ManagementPreviewItem[]
}

export type ManagementTaskStatus =
  | 'queued'
  | 'running'
  | 'cancel_requested'
  | 'succeeded'
  | 'partial'
  | 'failed'
  | 'canceled'

export type ManagementTaskItemStatus =
  | 'queued'
  | 'running'
  | 'succeeded'
  | 'failed'
  | 'canceled'

export interface ManagementTaskSummary {
  total: number
  queued: number
  running: number
  succeeded: number
  failed: number
  canceled: number
}

export interface ManagementTaskItem {
  id: string
  taskId: string
  resourceId: string
  resourceName: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceKind: string
  position: number
  status: ManagementTaskItemStatus
  attempts: number
  startedAt?: string
  finishedAt?: string
  errorCode?: string
}

export interface ManagementTask {
  id: string
  actor: string
  action: ManagementActionId
  actionLabel: string
  status: ManagementTaskStatus
  concurrencyLimit: number
  summary: ManagementTaskSummary
  createdAt: string
  startedAt?: string
  finishedAt?: string
  items?: ManagementTaskItem[]
}

export interface ResourceDetail {
  resource: ExternalResource
  instance: Instance
  collectionStream?: CollectionStreamStatus
  actions: ResourceAction[]
  forms: ResourceFormDefinition[]
  operations: ManagementOperation[]
}

export interface ResourceActionExecution {
  operation: ManagementOperation
  refreshScheduled: boolean
  scheduledAt?: string
}

export interface ResourceMutationExecution extends ResourceActionExecution {
  oneTimeSecret?: string
}

export interface UsageLayerSummary {
  layer: MeasurementLayer
  requests: number
  attempts: number
  successes: number
  errors: number
  inputTokens: number
  outputTokens: number
  cachedTokens: number
  totalTokens: number
  costMicrounits: number
  currency: string
}

export interface UsagePoint extends TimeseriesPoint {
  inputTokens: number
  outputTokens: number
  cachedTokens: number
  totalTokens: number
  costMicrounits: number
}

export interface UsageReport {
  generatedAt: string
  from: string
  to: string
  summaries: UsageLayerSummary[]
  points: UsagePoint[]
}

export type EdgeUsageBreakdownDimension = 'channel' | 'model' | 'group'

export type UpstreamUsageBreakdownDimension = 'provider' | 'upstream_host' | 'api_key'

export type UsageBreakdownDimension =
  | EdgeUsageBreakdownDimension
  | UpstreamUsageBreakdownDimension

export type EdgeUsageBreakdownMetric = 'requests' | 'total_tokens' | 'cost_microunits'

export type UpstreamUsageBreakdownMetric = 'attempts' | 'successes' | 'errors'

export type UsageBreakdownMetric =
  | EdgeUsageBreakdownMetric
  | UpstreamUsageBreakdownMetric

export interface UsageMetricSet {
  requests: number
  attempts: number
  successes: number
  errors: number
  inputTokens: number
  outputTokens: number
  cachedTokens: number
  totalTokens: number
  costMicrounits: number
}

export interface UsageBreakdownItem {
  key: string
  label: string
  instanceId: string
  instanceName: string
  kind: PlatformKind
  current: UsageMetricSet
  previous: UsageMetricSet
  availableMetrics: string[]
  currentBuckets: number
  previousBuckets: number
}

export interface UsageBreakdownReport {
  generatedAt: string
  from: string
  to: string
  previousFrom: string
  previousTo: string
  dimension: UsageBreakdownDimension
  metric: UsageBreakdownMetric
  state: 'available' | 'supported_no_data' | 'unavailable'
  availableMetrics: string[]
  currentTotal: UsageMetricSet
  previousTotal: UsageMetricSet
  totalItems: number
  items: UsageBreakdownItem[]
}

export interface SyncRequest {
  instanceId: string
  streams: string[]
  scheduledAt: string
}

export type RequestOutcome = 'success' | 'error' | 'unknown'
export type RequestErrorClass = 'none' | 'client' | 'channel' | 'account' | 'rate_limit' | 'quota' | 'model' | 'upstream' | 'unknown'
export type ReliabilityConfidence = 'exact' | 'high' | 'medium' | 'low'

export interface SLOPolicy {
  id: string
  name: string
  targetPercent: number
  latencyObjectiveMs: number
  windowDays: number
  provisional: boolean
  updatedAt: string
}

export interface ReliabilityMetricSummary {
  requests: number
  knownOutcomes: number
  successes: number
  errors: number
  throughputPerMinute?: number
  errorRatePercent?: number
  p50LatencyMs?: number
  p95LatencyMs?: number
  p99LatencyMs?: number
  latencySamples: number
  latencyCoveragePercent: number
  outcomeCoveragePercent: number
}

export interface ReliabilityPoint {
  timestamp: string
  requests: number
  errors: number
  throughputPerMinute: number
  errorRatePercent?: number
  p95LatencyMs?: number
}

export interface ErrorClassSummary {
  class: RequestErrorClass
  count: number
  percent: number
}

export interface SLOBurnWindow {
  label: string
  windowSeconds: number
  knownOutcomes: number
  errors: number
  successRatePercent?: number
  burnRate?: number
  state: 'healthy' | 'warning' | 'critical' | 'insufficient_data'
}

export interface SLOStatus {
  policy: SLOPolicy
  state: 'healthy' | 'at_risk' | 'breached' | 'insufficient_data'
  windowFrom: string
  windowTo: string
  successRatePercent?: number
  latencyCompliancePercent?: number
  errorBudgetRemainingPercent?: number
  knownOutcomes: number
  latencySamples: number
  windows: SLOBurnWindow[]
}

export interface ReliabilitySource {
  instanceId: string
  instanceName: string
  kind: PlatformKind
  measurementLayer: MeasurementLayer
  source: string
  requests: number
  knownOutcomes: number
  latencySamples: number
  outcomeCoveragePercent: number
  latencyCoveragePercent: number
  lastObservedAt?: string
  freshness: 'fresh' | 'stale' | 'no_data' | 'collector_error'
  collectionStreamState: string
  metrics: ReliabilityMetricSummary
}

export interface CorrelationMember {
  instanceId: string
  instanceName: string
  kind: PlatformKind
  measurementLayer: MeasurementLayer
  source: string
  occurredAt: string
  offsetMs: number
  outcome: RequestOutcome
  errorClass: RequestErrorClass
  model?: string
  channel?: string
}

export interface RequestCorrelation {
  id: string
  occurredAt: string
  confidence: ReliabilityConfidence
  score: number
  estimated: boolean
  basis: string[]
  members: CorrelationMember[]
}

export interface ReliabilityAnomaly {
  id: string
  type: 'error_rate_spike' | 'p95_latency_spike' | 'throughput_drop' | string
  severity: 'warning' | 'critical'
  startedAt: string
  endedAt?: string
  instanceId?: string
  instanceName?: string
  title: string
  detail: string
  confidence: ReliabilityConfidence
  sampleCount: number
  baselineSampleCount: number
  currentValue?: number
  baselineValue?: number
  unit?: string
  baselineWindow: string
}

export interface CapacityForecast {
  instanceId: string
  instanceName: string
  resourceId: string
  resourceName: string
  metric: 'rpm' | 'balance_usd' | string
  unit: string
  current: number
  limit: number
  remaining: number
  utilizationPercent: number
  trendPerHour?: number
  hoursRemaining?: number
  estimatedExhaustAt?: string
  state: 'healthy' | 'warning' | 'critical' | 'unavailable'
  confidence: ReliabilityConfidence
  basis: string
}

export interface ReliabilityTimelineEvent {
  id: string
  occurredAt: string
  endedAt?: string
  type: 'anomaly' | 'collector' | 'capacity' | 'correlated_failure' | 'error_burst' | string
  severity: 'info' | 'warning' | 'critical'
  instanceId?: string
  instanceName?: string
  title: string
  detail: string
  confidence: ReliabilityConfidence
}

export interface ReliabilityReport {
  generatedAt: string
  from: string
  to: string
  primaryLayer: MeasurementLayer
  metrics: ReliabilityMetricSummary
  slo: SLOStatus
  points: ReliabilityPoint[]
  errors: ErrorClassSummary[]
  sources: ReliabilitySource[]
  correlations: RequestCorrelation[]
  anomalies: ReliabilityAnomaly[]
  capacityForecasts: CapacityForecast[]
  timeline: ReliabilityTimelineEvent[]
  notes: string[]
}

export type GovernanceSuggestionStatus = 'suggested' | 'submitted' | 'dismissed' | 'expired'
export type GovernanceChangeStatus =
  | 'pending_approval'
  | 'approved'
  | 'scheduled'
  | 'executing'
  | 'succeeded'
  | 'failed'
  | 'rollback_pending'
  | 'rolled_back'
  | 'rollback_failed'
  | 'rejected'
  | 'canceled'

export interface ConfigSnapshot {
  id: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceId: string
  resourceName: string
  resourceKind: string
  formId: string
  source: 'collection' | 'manual' | 'post_change' | 'rollback'
  values: Record<string, unknown>
  checksum: string
  fieldCoverage: string[]
  missingFields: string[]
  observedAt: string
  createdAt: string
}

export interface ConfigSnapshotDiff {
  id: number
  snapshotId: string
  previousSnapshotId?: string
  fieldPath: string
  changeType: 'added' | 'changed' | 'removed'
  beforeValue: unknown
  afterValue: unknown
  detectedAt: string
}

export interface DesiredStateTemplate {
  id: string
  name: string
  platform: PlatformKind
  instanceId?: string
  instanceName?: string
  resourceKind: string
  formId: string
  desiredValues: Record<string, unknown>
  severity: AlertSeverity
  enabled: boolean
  revision: number
  createdBy: string
  updatedBy: string
  createdAt: string
  updatedAt: string
}

export interface ConfigDrift {
  id: string
  templateId: string
  templateName: string
  snapshotId: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceId: string
  resourceName: string
  resourceKind: string
  formId: string
  fieldPath: string
  severity: AlertSeverity
  status: 'open' | 'resolved' | 'ignored'
  expectedValue: unknown
  actualValue: unknown
  firstDetectedAt: string
  lastDetectedAt: string
  resolvedAt?: string
  updatedAt: string
}

export interface MaintenanceWindow {
  id: string
  name: string
  instanceId?: string
  instanceName?: string
  timezone: string
  weekdays: number[]
  startMinute: number
  durationMinutes: number
  enabled: boolean
  revision: number
  createdBy: string
  updatedBy: string
  createdAt: string
  updatedAt: string
}

export interface RunbookStep {
  order: number
  label: string
  action: string
}

export interface RunbookBinding {
  id: string
  name: string
  alertRuleType: string
  platform: PlatformKind
  resourceKind: string
  actionId: ManagementActionId
  steps: RunbookStep[]
  notifyOnFailure: boolean
  enabled: boolean
  revision: number
  createdBy: string
  updatedBy: string
  createdAt: string
  updatedAt: string
}

export interface AutomationSuggestion {
  id: string
  sourceType: 'config_drift' | 'alert_runbook'
  sourceId: string
  incidentId?: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceId: string
  resourceName: string
  resourceKind: string
  actionType: 'resource_form' | 'resource_action'
  formId?: string
  actionId?: ManagementActionId
  title: string
  reason: string
  proposedValues: Record<string, unknown>
  confidence: 'exact' | 'high' | 'medium' | 'low'
  status: GovernanceSuggestionStatus
  changeId?: string
  createdAt: string
  updatedAt: string
}

export interface GovernanceChangeEvent {
  id: number
  changeId: string
  type: string
  actor: string
  message: string
  details: Record<string, unknown>
  occurredAt: string
}

export interface GovernanceChange {
  id: string
  suggestionId?: string
  incidentId?: string
  instanceId: string
  instanceName: string
  platform: PlatformKind
  resourceId: string
  resourceName: string
  resourceKind: string
  actionType: 'resource_form' | 'resource_action'
  formId?: string
  actionId?: ManagementActionId
  actionLabel: string
  expectedRevision?: string
  values: Record<string, unknown>
  beforeValues: Record<string, unknown>
  afterValues: Record<string, unknown>
  rollbackValues: Record<string, unknown>
  status: GovernanceChangeStatus
  scheduledFor?: string
  maintenanceWindowId?: string
  autoRollback: boolean
  requestedBy: string
  approvedBy?: string
  rejectedBy?: string
  revision: number
  errorCode?: string
  errorMessage?: string
  result: Record<string, unknown>
  requestedAt: string
  decidedAt?: string
  startedAt?: string
  finishedAt?: string
  updatedAt: string
  timeline: GovernanceChangeEvent[]
}

export interface GovernanceOverview {
  generatedAt: string
  summary: {
    snapshots24h: number
    openDrifts: number
    criticalDrifts: number
    suggestions: number
    pendingApprovals: number
    scheduledChanges: number
    failedChanges: number
  }
  snapshots: ConfigSnapshot[]
  drifts: ConfigDrift[]
  templates: DesiredStateTemplate[]
  suggestions: AutomationSuggestion[]
  changes: GovernanceChange[]
  maintenanceWindows: MaintenanceWindow[]
  runbooks: RunbookBinding[]
}

export type Permission =
  | 'dashboard.read'
  | 'instances.read'
  | 'instances.manage'
  | 'resources.read'
  | 'resources.manage'
  | 'usage.read'
  | 'reliability.read'
  | 'reliability.manage'
  | 'topology.read'
  | 'topology.manage'
  | 'events.read'
  | 'events.manage'
  | 'tenants.read'
  | 'tenants.manage'
  | 'governance.read'
  | 'governance.manage'
  | 'approvals.approve'
  | 'diagnostics.read'
  | 'settings.read'
  | 'settings.manage'
  | 'users.read'
  | 'users.manage'
  | 'api_clients.manage'
  | 'audits.read'
  | 'backups.read'
  | 'backups.manage'
  | 'integrations.publish'
  | 'system.upgrade'

export interface Principal {
  type: 'user' | 'api_client'
  id: string
  name: string
  displayName: string
  roleId?: string
  permissions: Permission[]
  mustChangePassword?: boolean
}

export interface AuthStatus {
  setupRequired: boolean
  authenticated: boolean
  principal?: Principal
}

export interface Role {
  id: string
  name: string
  description: string
  builtIn: boolean
  permissions: Permission[]
}

export interface SecurityUser {
  id: string
  username: string
  displayName: string
  roleId: string
  roleName?: string
  permissions?: Permission[]
  enabled: boolean
  mustChangePassword: boolean
  revision: number
  lastLoginAt?: string
  createdBy?: string
  createdAt: string
  updatedAt: string
}

export interface APIClient {
  id: string
  name: string
  tokenPrefix: string
  permissions: Permission[]
  enabled: boolean
  expiresAt?: string
  lastUsedAt?: string
  revision: number
  createdBy?: string
  createdAt: string
  updatedAt: string
}

export interface APIClientSecret {
  client: APIClient
  oneTimeSecret: string
}

export interface SecurityAuditEvent {
  id: number
  actorType: string
  actorId?: string
  actorName: string
  action: string
  targetType?: string
  targetId?: string
  outcome: string
  details: Record<string, unknown>
  occurredAt: string
}

export interface DataRetentionPolicy {
  enabled: boolean
  rawRequestDays: number
  rollupDays: number
  collectionRunDays: number
  configSnapshotDays: number
  securityAuditDays: number
  integrationEventDays: number
  revision: number
  updatedBy: string
  updatedAt: string
}

export interface RetentionResult {
  skipped: boolean
  rollupsWritten: number
  requestObservationsPurged: number
  rollupsPurged: number
  collectionRunsPurged: number
  configSnapshotsPurged: number
  securityAuditsPurged: number
  integrationEventsPurged: number
}

export interface MaintenanceRun {
  id: string
  type: string
  status: string
  artifactName?: string
  artifactBytes?: number
  checksumSha256?: string
  result: Record<string, unknown>
  errorCode?: string
  startedAt: string
  finishedAt?: string
}

export interface SecurityOverview {
  generatedAt: string
  users: SecurityUser[]
  roles: Role[]
  apiClients: APIClient[]
  auditEvents: SecurityAuditEvent[]
  retentionPolicy: DataRetentionPolicy
  maintenanceRuns: MaintenanceRun[]
}

export interface UpgradeStatus {
  state?: 'current' | 'available' | 'unavailable' | 'error' | string
  currentVersion: string
  latestVersion?: string
  updateAvailable?: boolean
  releaseUrl?: string
  releaseNotes?: string
  channel?: string
  checkedAt?: string
  error?: string
}
