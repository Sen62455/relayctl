import type {
  CreateInstanceInput,
  AlertIncident,
  AlertIncidentPage,
  AlertRule,
  AlertRuleType,
  AlertSeverity,
  AlertTimelineEvent,
  DashboardOverview,
  DiagnosticsReport,
  Instance,
  CPAMPLinkRequest,
  CPAMPLinkResult,
  ManagementActionId,
  ManagementApproval,
  ManagementApprovalStatus,
  ManagementForm,
  ManagementPreview,
  ManagementMutationPreview,
  ManagementTask,
  NotificationChannel,
  NotificationDelivery,
  ProbeResult,
  ResourceActionExecution,
  ResourceMutationExecution,
  ResourceMutationRequest,
  ResourceHealthFilter,
  ResourceDetail,
  ResourcePage,
  ResourceSort,
  ReliabilityReport,
  RuntimeStatus,
  SLOPolicy,
  SyncRequest,
  TopologyRelation,
  TopologyRelationType,
  TopologyReport,
  TenantBudget,
  TenantOperationsReport,
  UsageBreakdownDimension,
  UsageBreakdownMetric,
  UsageBreakdownReport,
  UsageReport,
	AutomationSuggestion,
	ConfigSnapshot,
	ConfigSnapshotDiff,
	DesiredStateTemplate,
	GovernanceChange,
	GovernanceOverview,
	MaintenanceWindow,
  RunbookBinding,
	APIClient,
	APIClientSecret,
	AuthStatus,
	DataRetentionPolicy,
	MaintenanceRun,
	Permission,
	Principal,
	RetentionResult,
	Role,
	SecurityAuditEvent,
	SecurityOverview,
	SecurityUser,
	UpgradeStatus,
} from './types'

export interface TopologyRelationInput {
  type: TopologyRelationType
  sourceInstanceId: string
  sourceResourceId?: string
  targetInstanceId: string
  enabled?: boolean
  trafficSharePercent?: number
  notes?: string
}

export interface AlertRuleInput {
  name: string
  type: AlertRuleType
  severity: AlertSeverity
  enabled?: boolean
  instanceId?: string
  stream?: '' | 'health' | 'resources' | 'usage' | 'requests'
  resourceKind?: string
  metric?: 'requests' | 'attempts' | 'errors' | 'total_tokens'
  threshold?: number
  windowSeconds?: number
  consecutiveFailures?: number
  staleAfterSeconds?: number
}

export interface NotificationChannelInput {
  name: string
  type: NotificationChannel['type']
  enabled?: boolean
  config: Record<string, unknown>
}

interface Envelope<T> {
  data: T
}

interface ErrorEnvelope {
  error?: {
    code?: string
    message?: string
  }
}

export const operatorTokenStorageKey = 'relayctl.operatorToken'
export const operatorTokenHeader = 'X-RelayCtl-Operator-Token'

export class APIError extends Error {
  status: number
  code?: string

  constructor(message: string, status: number, code?: string) {
    super(message)
    this.name = 'APIError'
    this.status = status
    this.code = code
  }
}

export interface APIAuthFailure {
  status: 401 | 403
  code?: string
  message: string
}

const authFailureListeners = new Set<(failure: APIAuthFailure) => void>()

export function subscribeAPIAuthFailures(listener: (failure: APIAuthFailure) => void) {
  authFailureListeners.add(listener)
	return () => {
		authFailureListeners.delete(listener)
	}
}

export function getOperatorToken() {
  if (typeof window === 'undefined') return ''
  try {
    return window.sessionStorage.getItem(operatorTokenStorageKey) || ''
  } catch {
    return ''
  }
}

export function storeOperatorToken(value: string) {
  if (typeof window === 'undefined') return false
  const token = value.trim()
  try {
    if (token) {
      window.sessionStorage.setItem(operatorTokenStorageKey, token)
    } else {
      window.sessionStorage.removeItem(operatorTokenStorageKey)
    }
    return true
  } catch {
    return false
  }
}

export function clearOperatorToken() {
  return storeOperatorToken('')
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const method = (init?.method || 'GET').toUpperCase()
  const headers = new Headers(init?.headers)
  if (!headers.has('Content-Type')) headers.set('Content-Type', 'application/json')
  if (method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS') {
    const operatorToken = getOperatorToken()
    if (operatorToken) headers.set(operatorTokenHeader, operatorToken)
  }
  const response = await fetch(path, {
    ...init,
    headers,
		credentials: 'same-origin',
  })

  if (!response.ok) {
    let message = `请求失败 (${response.status})`
    let code: string | undefined
    try {
      const payload = (await response.json()) as ErrorEnvelope
      message = payload.error?.message || message
      code = payload.error?.code
    } catch {
      // Keep the status-based fallback when the server did not return JSON.
    }
		const error = new APIError(message, response.status, code)
		if (response.status === 401 || response.status === 403) {
			const failure = { status: response.status, code, message } as APIAuthFailure
			authFailureListeners.forEach((listener) => listener(failure))
		}
		throw error
  }

  if (response.status === 204) {
    return undefined as T
  }
  return (await response.json()) as T
}

function unwrapData<T>(response: T | Envelope<T>): T {
	if (response && typeof response === 'object' && 'data' in response) {
		return (response as Envelope<T>).data
	}
	return response as T
}

export async function getAuthStatus(signal?: AbortSignal) {
	const response = await request<AuthStatus | Envelope<AuthStatus>>('/api/v1/auth/status', { signal })
	return unwrapData(response)
}

export async function setupOwner(input: { username: string; displayName: string; password: string }) {
	const response = await request<{ principal: Principal; expiresAt: string } | Envelope<{ principal: Principal; expiresAt: string }>>('/api/v1/auth/setup', {
		method: 'POST',
		body: JSON.stringify(input),
	})
	return unwrapData(response)
}

export async function login(input: { username: string; password: string }) {
	const response = await request<{ principal: Principal; expiresAt: string } | Envelope<{ principal: Principal; expiresAt: string }>>('/api/v1/auth/login', {
		method: 'POST',
		body: JSON.stringify(input),
	})
	return unwrapData(response)
}

export async function logout() {
	await request<void>('/api/v1/auth/logout', { method: 'POST' })
}

export async function changePassword(input: { currentPassword: string; newPassword: string }) {
	const response = await request<SecurityUser | Envelope<SecurityUser>>('/api/v1/auth/change-password', {
		method: 'POST',
		body: JSON.stringify(input),
	})
	return unwrapData(response)
}

export async function getSecurityOverview(signal?: AbortSignal) {
	const response = await request<Envelope<SecurityOverview>>('/api/v1/security/overview', { signal })
	return response.data
}

export async function getUsers(signal?: AbortSignal) {
	const response = await request<Envelope<SecurityUser[]>>('/api/v1/security/users', { signal })
	return response.data
}

export async function createUser(input: {
	username: string
	displayName: string
	password: string
	roleId: string
	mustChangePassword: boolean
}) {
	const response = await request<Envelope<SecurityUser>>('/api/v1/security/users', {
		method: 'POST', body: JSON.stringify(input),
	})
	return response.data
}

export async function updateUser(id: string, input: {
	displayName: string
	roleId: string
	enabled: boolean
	mustChangePassword: boolean
	revision: number
}) {
	const response = await request<Envelope<SecurityUser>>(`/api/v1/security/users/${encodeURIComponent(id)}`, {
		method: 'PATCH', body: JSON.stringify(input),
	})
	return response.data
}

export async function resetUserPassword(id: string, input: { password: string; mustChangePassword: boolean; revision: number }) {
	const response = await request<Envelope<SecurityUser>>(`/api/v1/security/users/${encodeURIComponent(id)}/reset-password`, {
		method: 'POST', body: JSON.stringify(input),
	})
	return response.data
}

export async function getRoles(signal?: AbortSignal) {
	const response = await request<Envelope<Role[]>>('/api/v1/security/roles', { signal })
	return response.data
}

export async function getAPIClients(signal?: AbortSignal) {
	const response = await request<Envelope<APIClient[]>>('/api/v1/security/api-clients', { signal })
	return response.data
}

export async function createAPIClient(input: { name: string; permissions: Permission[]; enabled: boolean; expiresAt?: string }) {
	const response = await request<Envelope<APIClientSecret>>('/api/v1/security/api-clients', {
		method: 'POST', body: JSON.stringify(input),
	})
	return response.data
}

export async function updateAPIClient(id: string, input: {
	name: string
	permissions: Permission[]
	enabled: boolean
	expiresAt?: string
	revision: number
}) {
	const response = await request<Envelope<APIClient>>(`/api/v1/security/api-clients/${encodeURIComponent(id)}`, {
		method: 'PATCH', body: JSON.stringify(input),
	})
	return response.data
}

export async function rotateAPIClient(id: string, input: { revision: number }) {
	const response = await request<Envelope<APIClientSecret>>(`/api/v1/security/api-clients/${encodeURIComponent(id)}/rotate`, {
		method: 'POST', body: JSON.stringify(input),
	})
	return response.data
}

export async function getSecurityAudits(limit = 100, signal?: AbortSignal) {
	const bounded = Math.min(500, Math.max(1, Math.trunc(limit)))
	const response = await request<Envelope<SecurityAuditEvent[]>>(`/api/v1/security/audits?limit=${bounded}`, { signal })
	return response.data
}

export async function getMaintenanceRuns(signal?: AbortSignal) {
	const response = await request<Envelope<MaintenanceRun[]>>('/api/v1/operations/maintenance-runs?limit=100', { signal })
	return response.data
}

export async function getRetentionPolicy(signal?: AbortSignal) {
	const response = await request<Envelope<DataRetentionPolicy>>('/api/v1/operations/retention', { signal })
	return response.data
}

export async function updateRetentionPolicy(input: DataRetentionPolicy) {
	const payload = {
		enabled: input.enabled,
		rawRequestDays: input.rawRequestDays,
		rollupDays: input.rollupDays,
		collectionRunDays: input.collectionRunDays,
		configSnapshotDays: input.configSnapshotDays,
		securityAuditDays: input.securityAuditDays,
		integrationEventDays: input.integrationEventDays,
		revision: input.revision,
	}
	const response = await request<Envelope<DataRetentionPolicy>>('/api/v1/operations/retention', {
		method: 'PUT', body: JSON.stringify(payload),
	})
	return response.data
}

export async function runRetention() {
	const response = await request<Envelope<RetentionResult>>('/api/v1/operations/retention/run', { method: 'POST' })
	return response.data
}

export async function getUpgradeStatus(signal?: AbortSignal) {
	const response = await request<Envelope<UpgradeStatus>>('/api/v1/system/upgrade', { signal })
	return response.data
}

export async function checkForUpgrade() {
	const response = await request<Envelope<UpgradeStatus>>('/api/v1/system/upgrade/check', { method: 'POST' })
	return response.data
}

export async function getOverview(signal?: AbortSignal) {
  const response = await request<Envelope<DashboardOverview>>(
    '/api/v1/dashboard/overview',
    { signal },
  )
  return response.data
}

export async function getRuntimeStatus(signal?: AbortSignal) {
  return request<RuntimeStatus>('/api/v1/system/readyz', { signal })
}

export async function getTopology(query: { from?: string; to?: string } = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<TopologyReport>>(`/api/v1/topology${suffix}`, { signal })
  return response.data
}

export async function createTopologyRelation(input: TopologyRelationInput) {
  const response = await request<Envelope<TopologyRelation>>('/api/v1/topology/relations', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function updateTopologyRelation(
  id: string,
  input: { enabled?: boolean; trafficSharePercent?: number; notes?: string },
) {
  const response = await request<Envelope<TopologyRelation>>(
    `/api/v1/topology/relations/${encodeURIComponent(id)}`,
    { method: 'PATCH', body: JSON.stringify(input) },
  )
  return response.data
}

export async function deleteTopologyRelation(id: string) {
  await request<void>(`/api/v1/topology/relations/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function getAlertRules(signal?: AbortSignal) {
  const response = await request<Envelope<AlertRule[]>>('/api/v1/alerts/rules', { signal })
  return response.data
}

export async function createAlertRule(input: AlertRuleInput) {
  const response = await request<Envelope<AlertRule>>('/api/v1/alerts/rules', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function updateAlertRule(id: string, input: Partial<Omit<AlertRuleInput, 'type'>>) {
  const response = await request<Envelope<AlertRule>>(`/api/v1/alerts/rules/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function deleteAlertRule(id: string) {
  await request<void>(`/api/v1/alerts/rules/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export interface AlertIncidentQuery {
  status?: 'all' | 'active' | AlertIncident['status']
  severity?: AlertSeverity
  ruleType?: AlertRuleType
  instanceId?: string
  q?: string
  offset?: number
  limit?: number
}

export async function getAlertIncidents(query: AlertIncidentQuery = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  Object.entries(query).forEach(([key, value]) => {
    if (value !== undefined && value !== '') params.set(key, String(value))
  })
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<AlertIncidentPage>>(`/api/v1/alerts/incidents${suffix}`, { signal })
  return response.data
}

export async function getAlertTimeline(id: string, signal?: AbortSignal) {
  const response = await request<Envelope<AlertTimelineEvent[]>>(
    `/api/v1/alerts/incidents/${encodeURIComponent(id)}/timeline`,
    { signal },
  )
  return response.data
}

export async function acknowledgeAlertIncident(id: string) {
  const response = await request<Envelope<AlertIncident>>(
    `/api/v1/alerts/incidents/${encodeURIComponent(id)}/acknowledge`,
    { method: 'POST' },
  )
  return response.data
}

export async function silenceAlertIncident(id: string, until: string) {
  const response = await request<Envelope<AlertIncident>>(
    `/api/v1/alerts/incidents/${encodeURIComponent(id)}/silence`,
    { method: 'POST', body: JSON.stringify({ until }) },
  )
  return response.data
}

export async function resolveAlertIncident(id: string) {
  const response = await request<Envelope<AlertIncident>>(
    `/api/v1/alerts/incidents/${encodeURIComponent(id)}/resolve`,
    { method: 'POST' },
  )
  return response.data
}

export async function evaluateAlerts() {
  const response = await request<Envelope<{ changed: AlertIncident[]; evaluatedAt: string }>>(
    '/api/v1/alerts/evaluate',
    { method: 'POST' },
  )
  return response.data
}

export async function getNotificationChannels(signal?: AbortSignal) {
  const response = await request<Envelope<NotificationChannel[]>>('/api/v1/notifications/channels', { signal })
  return response.data
}

export async function createNotificationChannel(input: NotificationChannelInput) {
  const response = await request<Envelope<NotificationChannel>>('/api/v1/notifications/channels', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function updateNotificationChannel(
  id: string,
  input: { name?: string; enabled?: boolean; config?: Record<string, unknown> },
) {
  const response = await request<Envelope<NotificationChannel>>(
    `/api/v1/notifications/channels/${encodeURIComponent(id)}`,
    { method: 'PATCH', body: JSON.stringify(input) },
  )
  return response.data
}

export async function deleteNotificationChannel(id: string) {
  await request<void>(`/api/v1/notifications/channels/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function testNotificationChannel(id: string) {
  const response = await request<Envelope<NotificationDelivery>>(
    `/api/v1/notifications/channels/${encodeURIComponent(id)}/test`,
    { method: 'POST' },
  )
  return response.data
}

export async function getNotificationDeliveries(signal?: AbortSignal) {
  const response = await request<Envelope<NotificationDelivery[]>>(
    '/api/v1/notifications/deliveries?limit=50',
    { signal },
  )
  return response.data
}

export async function createInstance(input: CreateInstanceInput) {
  const response = await request<Envelope<Instance>>('/api/v1/instances', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function probeInstance(id: string) {
  const response = await request<Envelope<ProbeResult>>(
    `/api/v1/instances/${encodeURIComponent(id)}/probe`,
    { method: 'POST' },
  )
  return response.data
}

export async function syncInstance(id: string) {
  const response = await request<Envelope<SyncRequest>>(
    `/api/v1/instances/${encodeURIComponent(id)}/sync`,
    { method: 'POST' },
  )
  return response.data
}

export async function getDiagnostics(instanceId = '', signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (instanceId) params.set('instanceId', instanceId)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<DiagnosticsReport>>(`/api/v1/diagnostics${suffix}`, { signal })
  return response.data
}

export async function linkCPAMPPlugin(resourceId: string, input: CPAMPLinkRequest) {
  const response = await request<Envelope<CPAMPLinkResult>>(
    `/api/v1/resources/${encodeURIComponent(resourceId)}/cpamp-link`,
    { method: 'POST', body: JSON.stringify(input) },
  )
  return response.data
}

export interface ResourceQuery {
  instanceId?: string
  kind?: string
  status?: string
  q?: string
  health?: ResourceHealthFilter
  sort?: ResourceSort
  direction?: 'asc' | 'desc'
  offset?: number
  includeDeleted?: boolean
  limit?: number
}

export async function getResources(query: ResourceQuery = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.instanceId) params.set('instanceId', query.instanceId)
  if (query.kind) params.set('kind', query.kind)
  if (query.status) params.set('status', query.status)
  if (query.q) params.set('q', query.q)
  if (query.health) params.set('health', query.health)
  if (query.sort) params.set('sort', query.sort)
  if (query.direction) params.set('direction', query.direction)
  if (query.offset !== undefined) params.set('offset', String(query.offset))
  if (query.includeDeleted) params.set('includeDeleted', 'true')
  if (query.limit !== undefined) params.set('limit', String(query.limit))
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<ResourcePage>>(`/api/v1/resources${suffix}`, { signal })
  return response.data
}

export async function getResourceDetail(id: string, signal?: AbortSignal) {
  const response = await request<Envelope<ResourceDetail>>(
    `/api/v1/resources/${encodeURIComponent(id)}`,
    { signal },
  )
  return response.data
}

export async function executeResourceAction(resourceId: string, actionId: string) {
  const response = await request<Envelope<ResourceActionExecution>>(
    `/api/v1/resources/${encodeURIComponent(resourceId)}/actions/${encodeURIComponent(actionId)}`,
    { method: 'POST' },
  )
  return response.data
}

export async function getResourceForm(resourceId: string, formId: string, signal?: AbortSignal) {
  const response = await request<Envelope<ManagementForm>>(
    `/api/v1/resources/${encodeURIComponent(resourceId)}/forms/${encodeURIComponent(formId)}`,
    { signal },
  )
  return response.data
}

export async function previewResourceMutation(
  resourceId: string,
  formId: string,
  input: ResourceMutationRequest,
  signal?: AbortSignal,
) {
  const response = await request<Envelope<ManagementMutationPreview>>(
    `/api/v1/resources/${encodeURIComponent(resourceId)}/forms/${encodeURIComponent(formId)}/preview`,
    { method: 'POST', body: JSON.stringify(input), signal },
  )
  return response.data
}

export async function executeResourceMutation(
  resourceId: string,
  formId: string,
  input: ResourceMutationRequest,
) {
  const response = await request<Envelope<ResourceMutationExecution>>(
    `/api/v1/resources/${encodeURIComponent(resourceId)}/forms/${encodeURIComponent(formId)}`,
    { method: 'PATCH', body: JSON.stringify(input) },
  )
  return response.data
}

export async function createManagementApproval(input: {
  resourceId: string
  formId: string
  expectedRevision: string
  values: Record<string, unknown>
}) {
  const response = await request<Envelope<ManagementApproval>>('/api/v1/management/approvals', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function getManagementApprovals(query: {
  status?: ManagementApprovalStatus | ''
  instanceId?: string
  limit?: number
} = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.status) params.set('status', query.status)
  if (query.instanceId) params.set('instanceId', query.instanceId)
  params.set('limit', String(Math.min(500, Math.max(1, Math.trunc(query.limit ?? 100)))))
  const response = await request<Envelope<ManagementApproval[]>>(`/api/v1/management/approvals?${params.toString()}`, { signal })
  return response.data
}

export async function getManagementApproval(id: string, signal?: AbortSignal) {
  const response = await request<Envelope<ManagementApproval>>(`/api/v1/management/approvals/${encodeURIComponent(id)}`, { signal })
  return response.data
}

export async function approveManagementApproval(id: string) {
  const response = await request<Envelope<ManagementApproval>>(`/api/v1/management/approvals/${encodeURIComponent(id)}/approve`, { method: 'POST' })
  return response.data
}

export async function rejectManagementApproval(id: string) {
  const response = await request<Envelope<ManagementApproval>>(`/api/v1/management/approvals/${encodeURIComponent(id)}/reject`, { method: 'POST' })
  return response.data
}

export async function getTenantOperations(query: {
  instanceId?: string
  query?: string
  from?: string
  to?: string
} = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.instanceId) params.set('instanceId', query.instanceId)
  if (query.query) params.set('query', query.query)
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<TenantOperationsReport>>(`/api/v1/tenant-operations${suffix}`, { signal })
  return response.data
}

export async function updateTenantBudget(resourceId: string, input: {
  amountMicrounits: number
  currency: string
  period: TenantBudget['period']
  warningPercent: number
  expectedRevision: number
}) {
  const response = await request<Envelope<TenantBudget>>(`/api/v1/tenant-budgets/${encodeURIComponent(resourceId)}`, {
    method: 'PUT',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function previewManagementTask(
  action: ManagementActionId,
  resourceIds: string[],
  signal?: AbortSignal,
) {
  const response = await request<Envelope<ManagementPreview>>('/api/v1/management/previews', {
    method: 'POST',
    body: JSON.stringify({ action, resourceIds }),
    signal,
  })
  return response.data
}

export async function createManagementTask(input: {
  action: ManagementActionId
  resourceIds: string[]
  concurrencyLimit: number
}) {
  const response = await request<Envelope<ManagementTask>>('/api/v1/management/tasks', {
    method: 'POST',
    body: JSON.stringify({ ...input, confirmed: true }),
  })
  return response.data
}

export async function getManagementTasks(limit = 50, signal?: AbortSignal) {
  const response = await request<Envelope<ManagementTask[]>>(
    `/api/v1/management/tasks?limit=${Math.min(50, Math.max(1, Math.trunc(limit)))}`,
    { signal },
  )
  return response.data
}

export async function getManagementTask(id: string, signal?: AbortSignal) {
  const response = await request<Envelope<ManagementTask>>(
    `/api/v1/management/tasks/${encodeURIComponent(id)}`,
    { signal },
  )
  return response.data
}

export async function retryManagementTask(id: string) {
  const response = await request<Envelope<ManagementTask>>(
    `/api/v1/management/tasks/${encodeURIComponent(id)}/retry`,
    { method: 'POST' },
  )
  return response.data
}

export async function cancelManagementTask(id: string) {
  const response = await request<Envelope<ManagementTask>>(
    `/api/v1/management/tasks/${encodeURIComponent(id)}/cancel`,
    { method: 'POST' },
  )
  return response.data
}

interface UsageQuery {
  instanceId?: string
  layer?: 'edge' | 'upstream'
  from?: string
  to?: string
}

export async function getUsage(query: UsageQuery = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.instanceId) params.set('instanceId', query.instanceId)
  if (query.layer) params.set('layer', query.layer)
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<UsageReport>>(`/api/v1/usage${suffix}`, { signal })
  return response.data
}

export interface UsageBreakdownQuery {
  instanceId?: string
  layer?: 'edge' | 'upstream'
  dimension: UsageBreakdownDimension
  metric: UsageBreakdownMetric
  from?: string
  to?: string
  limit?: number
}

export async function getUsageBreakdown(query: UsageBreakdownQuery, signal?: AbortSignal) {
  const params = new URLSearchParams({
    dimension: query.dimension,
    metric: query.metric,
  })
  if (query.instanceId) params.set('instanceId', query.instanceId)
  if (query.layer) params.set('layer', query.layer)
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  if (query.limit !== undefined) params.set('limit', String(query.limit))
  const response = await request<Envelope<UsageBreakdownReport>>(
    `/api/v1/usage/breakdowns?${params.toString()}`,
    { signal },
  )
  return response.data
}

export interface ReliabilityQuery {
  instanceId?: string
  from?: string
  to?: string
}

export async function getReliability(query: ReliabilityQuery = {}, signal?: AbortSignal) {
  const params = new URLSearchParams()
  if (query.instanceId) params.set('instanceId', query.instanceId)
  if (query.from) params.set('from', query.from)
  if (query.to) params.set('to', query.to)
  const suffix = params.size ? `?${params.toString()}` : ''
  const response = await request<Envelope<ReliabilityReport>>(`/api/v1/reliability${suffix}`, { signal })
  return response.data
}

export async function getSLOPolicy(signal?: AbortSignal) {
  const response = await request<Envelope<SLOPolicy>>('/api/v1/reliability/slo', { signal })
  return response.data
}

export async function updateSLOPolicy(input: Partial<Pick<SLOPolicy, 'name' | 'targetPercent' | 'latencyObjectiveMs' | 'windowDays'>>) {
  const response = await request<Envelope<SLOPolicy>>('/api/v1/reliability/slo', {
    method: 'PATCH',
    body: JSON.stringify(input),
  })
  return response.data
}

export async function deleteInstance(id: string) {
  await request<void>(`/api/v1/instances/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
}

export async function getGovernanceOverview(signal?: AbortSignal) {
  const response = await request<Envelope<GovernanceOverview>>('/api/v1/governance/overview', { signal })
  return response.data
}

export async function captureConfigSnapshots(instanceId = '') {
  const response = await request<Envelope<ConfigSnapshot[]>>('/api/v1/governance/snapshots/capture', {
    method: 'POST',
    body: JSON.stringify(instanceId ? { instanceId } : {}),
  })
  return response.data
}

export async function getConfigSnapshotDiffs(id: string, signal?: AbortSignal) {
  const response = await request<Envelope<ConfigSnapshotDiff[]>>(
    `/api/v1/governance/snapshots/${encodeURIComponent(id)}/diffs`,
    { signal },
  )
  return response.data
}

export interface DesiredStateTemplateInput {
  name: string
  platform: DesiredStateTemplate['platform']
  instanceId?: string
  resourceKind: string
  formId: string
  desiredValues: Record<string, unknown>
  severity: DesiredStateTemplate['severity']
  enabled: boolean
  revision?: number
}

export async function createDesiredStateTemplate(input: DesiredStateTemplateInput) {
  const response = await request<Envelope<DesiredStateTemplate>>('/api/v1/governance/templates', {
    method: 'POST', body: JSON.stringify(input),
  })
  return response.data
}

export async function updateDesiredStateTemplate(id: string, input: DesiredStateTemplateInput) {
  const response = await request<Envelope<DesiredStateTemplate>>(
    `/api/v1/governance/templates/${encodeURIComponent(id)}`,
    { method: 'PUT', body: JSON.stringify(input) },
  )
  return response.data
}

export async function deleteDesiredStateTemplate(id: string) {
  await request<void>(`/api/v1/governance/templates/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function evaluateDesiredStateTemplate(id: string) {
  await request<Envelope<unknown>>(`/api/v1/governance/templates/${encodeURIComponent(id)}/evaluate`, {
    method: 'POST',
  })
}

export interface MaintenanceWindowInput {
  name: string
  instanceId?: string
  timezone: string
  weekdays: number[]
  startMinute: number
  durationMinutes: number
  enabled: boolean
  revision?: number
}

export async function createMaintenanceWindow(input: MaintenanceWindowInput) {
  const response = await request<Envelope<MaintenanceWindow>>('/api/v1/governance/maintenance-windows', {
    method: 'POST', body: JSON.stringify(input),
  })
  return response.data
}

export async function updateMaintenanceWindow(id: string, input: MaintenanceWindowInput) {
  const response = await request<Envelope<MaintenanceWindow>>(
    `/api/v1/governance/maintenance-windows/${encodeURIComponent(id)}`,
    { method: 'PUT', body: JSON.stringify(input) },
  )
  return response.data
}

export async function deleteMaintenanceWindow(id: string) {
  await request<void>(`/api/v1/governance/maintenance-windows/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export interface RunbookBindingInput {
  name: string
  alertRuleType: string
  platform: RunbookBinding['platform']
  resourceKind: string
  actionId: RunbookBinding['actionId']
  notifyOnFailure: boolean
  enabled: boolean
  revision?: number
}

export async function createRunbookBinding(input: RunbookBindingInput) {
  const response = await request<Envelope<RunbookBinding>>('/api/v1/governance/runbooks', {
    method: 'POST', body: JSON.stringify(input),
  })
  return response.data
}

export async function updateRunbookBinding(id: string, input: RunbookBindingInput) {
  const response = await request<Envelope<RunbookBinding>>(
    `/api/v1/governance/runbooks/${encodeURIComponent(id)}`,
    { method: 'PUT', body: JSON.stringify(input) },
  )
  return response.data
}

export async function deleteRunbookBinding(id: string) {
  await request<void>(`/api/v1/governance/runbooks/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function submitAutomationSuggestion(id: string, input: {
  scheduledFor?: string
  maintenanceWindowId?: string
  autoRollback: boolean
}) {
  const response = await request<Envelope<GovernanceChange>>(
    `/api/v1/governance/suggestions/${encodeURIComponent(id)}/submit`,
    { method: 'POST', body: JSON.stringify(input) },
  )
  return response.data
}

export async function dismissAutomationSuggestion(id: string) {
  const response = await request<Envelope<AutomationSuggestion>>(
    `/api/v1/governance/suggestions/${encodeURIComponent(id)}/dismiss`,
    { method: 'POST' },
  )
  return response.data
}

export async function approveGovernanceChange(id: string) {
  const response = await request<Envelope<GovernanceChange>>(
    `/api/v1/governance/changes/${encodeURIComponent(id)}/approve`,
    { method: 'POST' },
  )
  return response.data
}

export async function rejectGovernanceChange(id: string) {
  const response = await request<Envelope<GovernanceChange>>(
    `/api/v1/governance/changes/${encodeURIComponent(id)}/reject`,
    { method: 'POST' },
  )
  return response.data
}
