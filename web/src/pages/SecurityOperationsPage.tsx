import { useEffect, useMemo, useState, type FormEvent } from 'react'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Clipboard,
  Clock3,
  DatabaseBackup,
  FileClock,
  KeyRound,
  LoaderCircle,
  Pencil,
  Plus,
  RefreshCw,
  RotateCw,
  RotateCcwKey,
  Search,
  ShieldCheck,
  ShieldEllipsis,
  TerminalSquare,
  UserCog,
  Users,
  X,
} from 'lucide-react'
import {
  checkForUpgrade,
  createAPIClient,
  createUser,
  getAPIClients,
  getMaintenanceRuns,
  getRetentionPolicy,
  getRoles,
  getSecurityAudits,
  getUpgradeStatus,
  getUsers,
  resetUserPassword,
  rotateAPIClient,
  runRetention,
  updateAPIClient,
  updateRetentionPolicy,
  updateUser,
} from '../api'
import { useAuth } from '../auth/AuthContext'
import { formatDateTime, formatRelative } from '../lib/format'
import type {
  APIClient,
  APIClientSecret,
  DataRetentionPolicy,
  MaintenanceRun,
  Permission,
  RetentionResult,
  Role,
  SecurityAuditEvent,
  SecurityUser,
  UpgradeStatus,
} from '../types'
import './SecurityOperationsPage.css'

type SecurityTab = 'users' | 'clients' | 'audits' | 'operations'
type Notice = { tone: 'success' | 'error'; message: string }

const permissionLabels: Record<Permission, string> = {
  'dashboard.read': '查看总览',
  'instances.read': '查看实例',
  'instances.manage': '管理实例',
  'resources.read': '查看资源',
  'resources.manage': '管理资源',
  'usage.read': '查看用量',
  'reliability.read': '查看 SLO',
  'reliability.manage': '管理 SLO',
  'topology.read': '查看拓扑',
  'topology.manage': '管理拓扑',
  'events.read': '查看事件',
  'events.manage': '管理事件',
  'tenants.read': '查看租户',
  'tenants.manage': '管理租户',
  'governance.read': '查看治理',
  'governance.manage': '管理治理',
  'approvals.approve': '审批变更',
  'diagnostics.read': '查看诊断',
  'settings.read': '查看设置',
  'settings.manage': '管理设置',
  'users.read': '查看用户',
  'users.manage': '管理用户',
  'api_clients.manage': '管理 API Client',
  'audits.read': '查看审计',
  'backups.read': '查看备份',
  'backups.manage': '管理保留任务',
  'integrations.publish': '推送集成事件',
  'system.upgrade': '检查升级',
}

const tabDefinitions: Array<{ id: SecurityTab; label: string; icon: typeof Users; permissions: Permission[] }> = [
  { id: 'users', label: '用户与角色', icon: Users, permissions: ['users.read'] },
  { id: 'clients', label: 'API Client', icon: KeyRound, permissions: ['api_clients.manage'] },
  { id: 'audits', label: '安全审计', icon: FileClock, permissions: ['audits.read'] },
  { id: 'operations', label: '数据与运维', icon: DatabaseBackup, permissions: ['backups.read', 'system.upgrade'] },
]

const delegableAPIClientPermissions: readonly Permission[] = [
  'dashboard.read',
  'instances.read',
  'resources.read',
  'usage.read',
  'reliability.read',
  'topology.read',
  'events.read',
  'tenants.read',
  'governance.read',
  'diagnostics.read',
  'integrations.publish',
]

export function SecurityOperationsPage() {
  const { can, canAny, principal } = useAuth()
  const visibleTabs = useMemo(
    () => tabDefinitions.filter((tab) => canAny(tab.permissions)),
    [canAny],
  )
  const [tab, setTab] = useState<SecurityTab>(visibleTabs[0]?.id || 'users')
  const [users, setUsers] = useState<SecurityUser[]>([])
  const [roles, setRoles] = useState<Role[]>([])
  const [clients, setClients] = useState<APIClient[]>([])
  const [audits, setAudits] = useState<SecurityAuditEvent[]>([])
  const [retention, setRetention] = useState<DataRetentionPolicy | null>(null)
  const [runs, setRuns] = useState<MaintenanceRun[]>([])
  const [upgrade, setUpgrade] = useState<UpgradeStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<Notice | null>(null)
  const [userDialog, setUserDialog] = useState<SecurityUser | null | undefined>(undefined)
  const [resetUser, setResetUser] = useState<SecurityUser | null>(null)
  const [clientDialog, setClientDialog] = useState<APIClient | null | undefined>(undefined)
  const [rotateClient, setRotateClient] = useState<APIClient | null>(null)
  const [clientSecret, setClientSecret] = useState<APIClientSecret | null>(null)
  const [retentionConfirm, setRetentionConfirm] = useState(false)

  useEffect(() => {
    if (!visibleTabs.some((candidate) => candidate.id === tab)) {
      setTab(visibleTabs[0]?.id || 'users')
    }
  }, [tab, visibleTabs])

  const load = async (manual = false) => {
    if (manual) setRefreshing(true)
    else setLoading(true)
    setError(null)
    const requests: Promise<void>[] = []
    if (can('users.read')) {
      requests.push(Promise.all([getUsers(), getRoles()]).then(([nextUsers, nextRoles]) => {
        setUsers(nextUsers)
        setRoles(nextRoles)
      }))
    }
    if (can('api_clients.manage')) requests.push(getAPIClients().then(setClients))
    if (can('audits.read')) requests.push(getSecurityAudits(100).then(setAudits))
    if (can('backups.read')) {
      requests.push(Promise.all([getRetentionPolicy(), getMaintenanceRuns()]).then(([policy, maintenanceRuns]) => {
        setRetention(policy)
        setRuns(maintenanceRuns)
      }))
    }
    if (can('system.upgrade')) requests.push(getUpgradeStatus().then(setUpgrade))
    try {
      const results = await Promise.allSettled(requests)
      const rejected = results.find((result): result is PromiseRejectedResult => result.status === 'rejected')
      if (rejected) throw rejected.reason
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '安全与运维数据加载失败')
    } finally {
      setLoading(false)
      setRefreshing(false)
    }
  }

  useEffect(() => {
    void load()
    // Permission methods are stable for the lifetime of the current principal.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [principal?.id])

  useEffect(() => {
    if (!notice) return
    const timeout = window.setTimeout(() => setNotice(null), 5_000)
    return () => window.clearTimeout(timeout)
  }, [notice])

  const refreshUsers = async (message: string) => {
    setUsers(await getUsers())
    setNotice({ tone: 'success', message })
  }
  const refreshClients = async (message: string) => {
    setClients(await getAPIClients())
    setNotice({ tone: 'success', message })
  }

  if (loading) return <SecurityRequestState loading />
  if (error && visibleTabs.length === 0) return <SecurityRequestState error={error} onRetry={() => void load()} />

  return (
    <div className="page-stack security-workspace">
      {notice ? <div className={`toast ${notice.tone === 'error' ? 'toast-error' : ''}`} role={notice.tone === 'error' ? 'alert' : 'status'}>{notice.message}</div> : null}
      {error ? <div className="inline-warning" role="alert"><AlertTriangle size={15} />{error}</div> : null}

      <SecuritySummary users={users} clients={clients} audits={audits} runs={runs} />

      <section className="security-tabbar" aria-label="安全与运维视图">
        <div className="segmented-control security-tabs" role="tablist">
          {visibleTabs.map(({ id, label, icon: Icon }) => (
            <button key={id} type="button" role="tab" aria-selected={tab === id} className={tab === id ? 'active' : ''} onClick={() => setTab(id)}>
              <Icon size={15} />{label}
            </button>
          ))}
        </div>
        <button className="secondary-button compact-button" type="button" onClick={() => void load(true)} disabled={refreshing}>
          <RefreshCw size={15} className={refreshing ? 'spin' : undefined} />刷新
        </button>
      </section>

      {tab === 'users' ? (
        <UsersAndRolesPanel
          users={users}
          roles={roles}
          canManage={can('users.manage')}
          onCreate={() => setUserDialog(null)}
          onEdit={setUserDialog}
          onReset={setResetUser}
        />
      ) : null}
      {tab === 'clients' ? (
        <APIClientsPanel clients={clients} onCreate={() => setClientDialog(null)} onEdit={setClientDialog} onRotate={setRotateClient} />
      ) : null}
      {tab === 'audits' ? <AuditPanel audits={audits} /> : null}
      {tab === 'operations' ? (
        <OperationsPanel
          retention={retention}
          runs={runs}
          upgrade={upgrade}
          canManageRetention={can('backups.manage')}
          canCheckUpgrade={can('system.upgrade')}
          onSaveRetention={async (policy) => {
            try {
              setRetention(await updateRetentionPolicy(policy))
              setNotice({ tone: 'success', message: '数据保留策略已更新' })
            } catch (requestError) {
              setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '保留策略更新失败' })
              throw requestError
            }
          }}
          onRunRetention={() => setRetentionConfirm(true)}
          onCheckUpgrade={async () => {
            try {
              setUpgrade(await checkForUpgrade())
              setNotice({ tone: 'success', message: '升级检查已完成' })
            } catch (requestError) {
              setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '升级检查失败' })
            }
          }}
        />
      ) : null}

      {userDialog !== undefined ? (
        <UserDialog
          user={userDialog || undefined}
          roles={roles}
          onClose={() => setUserDialog(undefined)}
          onSaved={async (message) => {
            setUserDialog(undefined)
            await refreshUsers(message)
          }}
        />
      ) : null}
      {resetUser ? <ResetPasswordDialog user={resetUser} onClose={() => setResetUser(null)} onSaved={async () => {
        setResetUser(null)
        await refreshUsers('用户密码已重置，原有会话已撤销')
      }} /> : null}
      {clientDialog !== undefined ? (
        <APIClientDialog
          client={clientDialog || undefined}
          availablePermissions={principal?.permissions || []}
          onClose={() => setClientDialog(undefined)}
          onSaved={async (result) => {
            setClientDialog(undefined)
            if (typeof result === 'string') {
              await refreshClients(result)
              return
            }
            setClientSecret(result)
            await refreshClients('API Client 已创建')
          }}
        />
      ) : null}
      {rotateClient ? (
        <APIClientRotateDialog
          client={rotateClient}
          onClose={() => setRotateClient(null)}
          onRotated={async (result) => {
            setRotateClient(null)
            setClientSecret(result)
            try {
              await refreshClients('API Client 密钥已轮换')
            } catch (requestError) {
              setNotice({ tone: 'error', message: requestError instanceof Error ? `密钥已轮换，但列表刷新失败：${requestError.message}` : '密钥已轮换，但列表刷新失败' })
            }
          }}
        />
      ) : null}
      {clientSecret ? <OneTimeSecretDialog secret={clientSecret} onClose={() => setClientSecret(null)} /> : null}
      {retentionConfirm && retention ? <RetentionRunDialog policy={retention} onClose={() => setRetentionConfirm(false)} onRun={async () => {
        try {
          const result = await runRetention()
          setRetentionConfirm(false)
          setRuns(await getMaintenanceRuns())
          setNotice({ tone: 'success', message: retentionResultSummary(result) })
        } catch (requestError) {
          setNotice({ tone: 'error', message: requestError instanceof Error ? requestError.message : '保留任务执行失败' })
          throw requestError
        }
      }} /> : null}
    </div>
  )
}

function SecuritySummary({ users, clients, audits, runs }: { users: SecurityUser[]; clients: APIClient[]; audits: SecurityAuditEvent[]; runs: MaintenanceRun[] }) {
  const values = [
    { label: '启用用户', value: users.filter((user) => user.enabled).length, icon: Users, tone: 'healthy' },
    { label: 'API Client', value: clients.filter((client) => client.enabled).length, icon: KeyRound, tone: 'edge' },
    { label: '失败审计', value: audits.filter((event) => event.outcome === 'failed').length, icon: ShieldEllipsis, tone: audits.some((event) => event.outcome === 'failed') ? 'warning' : 'neutral' },
    { label: '维护失败', value: runs.filter((run) => run.status === 'failed').length, icon: DatabaseBackup, tone: runs.some((run) => run.status === 'failed') ? 'danger' : 'neutral' },
  ]
  return <section className="security-summary" aria-label="安全运维摘要">{values.map(({ label, value, icon: Icon, tone }) => <div key={label} className={`tone-${tone}`}><span><Icon size={17} /></span><strong>{value}</strong><small>{label}</small></div>)}</section>
}

function UsersAndRolesPanel({ users, roles, canManage, onCreate, onEdit, onReset }: { users: SecurityUser[]; roles: Role[]; canManage: boolean; onCreate: () => void; onEdit: (user: SecurityUser) => void; onReset: (user: SecurityUser) => void }) {
  return <>
    <section className="panel security-panel">
      <div className="section-heading"><div><h2>本地用户</h2><p>登录会话、角色归属与账户状态</p></div>{canManage ? <button className="primary-button compact-button" type="button" onClick={onCreate}><Plus size={15} />添加用户</button> : <span className="section-count">{users.length}</span>}</div>
      {users.length ? <div className="security-list">{users.map((user) => <article className="security-user-row" key={user.id}>
        <span className={`security-row-icon ${user.enabled ? '' : 'disabled'}`}><UserCog size={17} /></span>
        <div className="security-row-main"><strong>{user.displayName}</strong><small>@{user.username} · {user.roleName || roleLabel(user.roleId)}</small></div>
        <span className={`security-state ${user.enabled ? 'enabled' : 'disabled'}`}>{user.enabled ? '启用' : '停用'}</span>
        <div className="security-row-meta"><span>{user.lastLoginAt ? formatRelative(user.lastLoginAt) : '从未登录'}</span>{user.mustChangePassword ? <small>需要改密</small> : null}</div>
        {canManage ? <div className="security-row-actions"><button className="icon-button" type="button" title="编辑用户" aria-label={`编辑 ${user.displayName}`} onClick={() => onEdit(user)}><Pencil size={15} /></button><button className="icon-button" type="button" title="重置密码" aria-label={`重置 ${user.displayName} 的密码`} onClick={() => onReset(user)}><RotateCcwKey size={15} /></button></div> : null}
      </article>)}</div> : <SecurityEmpty icon={Users} title="暂无用户" />}
    </section>
    <section className="panel security-panel">
      <div className="section-heading"><div><h2>角色权限</h2><p>内置角色由服务端维护，用户通过角色获得权限</p></div><span className="section-count">{roles.length}</span></div>
      <div className="role-list">{roles.map((role) => <article key={role.id}><header><span><ShieldCheck size={16} /></span><div><strong>{role.name}</strong><small>{role.description}</small></div>{role.builtIn ? <em>内置</em> : null}</header><div className="permission-chips">{role.permissions.map((permission) => <span key={permission}>{permissionLabels[permission] || permission}</span>)}</div></article>)}</div>
    </section>
  </>
}

function APIClientsPanel({ clients, onCreate, onEdit, onRotate }: { clients: APIClient[]; onCreate: () => void; onEdit: (client: APIClient) => void; onRotate: (client: APIClient) => void }) {
  return <section className="panel security-panel"><div className="section-heading"><div><h2>第三方 API Client</h2><p>用于 Webhook、SDK 和自动化系统的细粒度凭证</p></div><button className="primary-button compact-button" type="button" onClick={onCreate}><Plus size={15} />创建 Client</button></div>
    {clients.length ? <div className="security-list">{clients.map((client) => <article className="security-client-row" key={client.id}>
      <span className={`security-row-icon ${client.enabled ? '' : 'disabled'}`}><TerminalSquare size={17} /></span>
      <div className="security-row-main"><strong>{client.name}</strong><small><code>{client.tokenPrefix}...</code> · {client.permissions.length} 项权限</small></div>
      <span className={`security-state ${client.enabled ? 'enabled' : 'disabled'}`}>{client.enabled ? '启用' : '停用'}</span>
      <div className="security-row-meta"><span>{client.lastUsedAt ? `使用于 ${formatRelative(client.lastUsedAt)}` : '尚未使用'}</span><small>{client.expiresAt ? `到期 ${formatDateTime(client.expiresAt)}` : '永不过期'}</small></div>
      <div className="security-row-actions"><button className="icon-button" type="button" title="轮换 API Client 密钥" aria-label={`轮换 ${client.name} 的密钥`} onClick={() => onRotate(client)}><RotateCw size={15} /></button><button className="icon-button" type="button" title="编辑 API Client" aria-label={`编辑 ${client.name}`} onClick={() => onEdit(client)}><Pencil size={15} /></button></div>
    </article>)}</div> : <SecurityEmpty icon={KeyRound} title="暂无 API Client" />}
  </section>
}

function AuditPanel({ audits }: { audits: SecurityAuditEvent[] }) {
  const [query, setQuery] = useState('')
  const [outcome, setOutcome] = useState('')
  const filtered = useMemo(() => {
    const normalized = query.trim().toLowerCase()
    return audits.filter((event) => (!outcome || event.outcome === outcome) && (!normalized || [event.actorName, event.action, event.targetType, event.targetId].some((value) => value?.toLowerCase().includes(normalized))))
  }, [audits, outcome, query])
  return <section className="panel security-panel"><div className="section-heading"><div><h2>安全审计</h2><p>认证、权限与高风险配置变更的不可变时间线</p></div><span className="section-count">{filtered.length}</span></div>
    <div className="security-filterbar"><label><Search size={15} /><input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="搜索操作者、动作或目标" aria-label="搜索安全审计" /></label><select value={outcome} onChange={(event) => setOutcome(event.target.value)} aria-label="审计结果"><option value="">全部结果</option><option value="succeeded">成功</option><option value="failed">失败</option></select></div>
    {filtered.length ? <div className="audit-list">{filtered.map((event) => <article key={event.id}><span className={`audit-marker ${event.outcome}`} /> <div><header><strong>{auditActionLabel(event.action)}</strong><span className={`security-state ${event.outcome === 'succeeded' ? 'enabled' : 'failed'}`}>{event.outcome === 'succeeded' ? '成功' : '失败'}</span></header><p>{event.actorName || '匿名'}{event.targetType ? ` · ${event.targetType}${event.targetId ? ` / ${shortID(event.targetId)}` : ''}` : ''}</p>{Object.keys(event.details || {}).length ? <code>{compactDetails(event.details)}</code> : null}</div><time>{formatDateTime(event.occurredAt)}</time></article>)}</div> : <SecurityEmpty icon={FileClock} title="当前筛选下没有审计事件" />}
  </section>
}

function OperationsPanel({ retention, runs, upgrade, canManageRetention, canCheckUpgrade, onSaveRetention, onRunRetention, onCheckUpgrade }: { retention: DataRetentionPolicy | null; runs: MaintenanceRun[]; upgrade: UpgradeStatus | null; canManageRetention: boolean; canCheckUpgrade: boolean; onSaveRetention: (policy: DataRetentionPolicy) => Promise<void>; onRunRetention: () => void; onCheckUpgrade: () => Promise<void> }) {
  return <>
    <section className="panel security-panel">
      <div className="section-heading"><div><h2>数据保留与降采样</h2><p>控制原始数据、聚合、快照和审计的历史窗口</p></div>{canManageRetention ? <button className="secondary-button compact-button" type="button" onClick={onRunRetention} disabled={!retention}><DatabaseBackup size={15} />立即运行</button> : null}</div>
      {retention ? <RetentionForm policy={retention} editable={canManageRetention} onSave={onSaveRetention} /> : <SecurityEmpty icon={DatabaseBackup} title="保留策略不可用" />}
    </section>
    <section className="security-operation-grid">
      <div className="panel security-panel"><div className="section-heading"><div><h2>维护运行</h2><p>备份、恢复演练与保留任务历史</p></div><span className="section-count">{runs.length}</span></div>{runs.length ? <div className="maintenance-list">{runs.map((run) => <article key={run.id}><span className={`maintenance-icon status-${run.status}`}>{run.status === 'succeeded' ? <CheckCircle2 size={16} /> : run.status === 'running' ? <LoaderCircle className="spin" size={16} /> : <AlertTriangle size={16} />}</span><div><strong>{maintenanceTypeLabel(run.type)}</strong><small>{run.artifactName || shortID(run.id)}</small></div><span className={`security-state ${run.status === 'succeeded' ? 'enabled' : run.status === 'failed' ? 'failed' : 'pending'}`}>{maintenanceStatusLabel(run.status)}</span><time>{formatDateTime(run.startedAt)}</time></article>)}</div> : <SecurityEmpty icon={Clock3} title="暂无维护运行" />}</div>
      <div className="panel security-panel"><div className="section-heading"><div><h2>版本与升级</h2><p>只检查发布状态，不自动下载或覆盖当前服务</p></div>{canCheckUpgrade ? <button className="icon-button" type="button" title="立即检查升级" aria-label="立即检查升级" onClick={() => void onCheckUpgrade()}><RefreshCw size={15} /></button> : null}</div><UpgradePanel status={upgrade} /></div>
    </section>
  </>
}

function RetentionForm({ policy, editable, onSave }: { policy: DataRetentionPolicy; editable: boolean; onSave: (policy: DataRetentionPolicy) => Promise<void> }) {
  const [draft, setDraft] = useState(policy)
  const [busy, setBusy] = useState(false)
  useEffect(() => setDraft(policy), [policy])
  const fields: Array<{ key: keyof DataRetentionPolicy; label: string; min: number; max: number }> = [
    { key: 'rawRequestDays', label: '原始请求', min: 7, max: 365 },
    { key: 'rollupDays', label: '聚合数据', min: draft.rawRequestDays, max: 3650 },
    { key: 'collectionRunDays', label: '采集运行', min: 7, max: 730 },
    { key: 'configSnapshotDays', label: '配置快照', min: 30, max: 3650 },
    { key: 'securityAuditDays', label: '安全审计', min: 30, max: 3650 },
    { key: 'integrationEventDays', label: '集成事件', min: 7, max: 3650 },
  ]
  const save = async (event: FormEvent) => {
    event.preventDefault()
    setBusy(true)
    try { await onSave(draft) } finally { setBusy(false) }
  }
  return <form className="retention-form" onSubmit={save}><label className="retention-toggle"><input type="checkbox" checked={draft.enabled} disabled={!editable || busy} onChange={(event) => setDraft((current) => ({ ...current, enabled: event.target.checked }))} /><span><strong>启用周期性维护</strong><small>调度器按部署配置执行保留与降采样</small></span></label><div className="retention-fields">{fields.map((field) => <label key={field.key}><span>{field.label}</span><div><input type="number" min={field.min} max={field.max} value={String(draft[field.key])} disabled={!editable || busy} onChange={(event) => setDraft((current) => ({ ...current, [field.key]: Number(event.target.value) }))} /><em>天</em></div></label>)}</div>{editable ? <footer><small>更新于 {formatDateTime(policy.updatedAt)} · revision {policy.revision}</small><button className="primary-button compact-button" type="submit" disabled={busy}>{busy ? <LoaderCircle className="spin" size={15} /> : <Check size={15} />}保存策略</button></footer> : null}</form>
}

function UpgradePanel({ status }: { status: UpgradeStatus | null }) {
  if (!status) return <SecurityEmpty icon={RefreshCw} title="尚未获得升级检查结果" />
  const available = status.updateAvailable || status.state === 'available'
  return <div className={`upgrade-status ${available ? 'available' : ''}`}><span>{available ? <AlertTriangle size={20} /> : <CheckCircle2 size={20} />}</span><div><small>当前版本</small><strong>{status.currentVersion || '开发构建'}</strong><p>{available ? `可升级至 ${status.latestVersion || '最新版本'}` : status.error || '当前已是最新版本'}</p>{status.checkedAt ? <time>检查于 {formatDateTime(status.checkedAt)}</time> : null}</div>{available && status.releaseUrl ? <a className="secondary-button compact-button" href={status.releaseUrl} target="_blank" rel="noreferrer">查看发布</a> : null}</div>
}

function UserDialog({ user, roles, onClose, onSaved }: { user?: SecurityUser; roles: Role[]; onClose: () => void; onSaved: (message: string) => Promise<void> }) {
  const [username, setUsername] = useState(user?.username || '')
  const [displayName, setDisplayName] = useState(user?.displayName || '')
  const [password, setPassword] = useState('')
  const [roleId, setRoleID] = useState(user?.roleId || roles.find((role) => role.id === 'viewer')?.id || roles[0]?.id || '')
  const [enabled, setEnabled] = useState(user?.enabled ?? true)
  const [mustChange, setMustChange] = useState(user?.mustChangePassword ?? true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const submit = async (event: FormEvent) => {
    event.preventDefault(); setBusy(true); setError(null)
    try {
      if (user) await updateUser(user.id, { displayName: displayName.trim(), roleId, enabled, mustChangePassword: mustChange, revision: user.revision })
      else await createUser({ username: username.trim(), displayName: displayName.trim(), password, roleId, mustChangePassword: mustChange })
      await onSaved(user ? '用户设置已更新' : '用户已创建')
    } catch (requestError) { setError(requestError instanceof Error ? requestError.message : '用户保存失败') } finally { setBusy(false) }
  }
  return <div className="dialog-backdrop"><section className="dialog security-dialog" role="dialog" aria-modal="true" aria-labelledby="user-dialog-title"><header className="dialog-header"><div><h2 id="user-dialog-title">{user ? '编辑用户' : '添加用户'}</h2><p>{user ? `@${user.username} · revision ${user.revision}` : '创建本地登录账户并分配内置角色'}</p></div><button className="icon-button" type="button" onClick={onClose} title="关闭" aria-label="关闭用户表单" disabled={busy}><X size={16} /></button></header><form className="instance-form" onSubmit={submit}><div className="form-grid"><label className="form-field"><span>用户名</span><input value={username} onChange={(event) => setUsername(event.target.value)} disabled={Boolean(user) || busy} minLength={3} maxLength={64} required spellCheck={false} /></label><label className="form-field"><span>显示名称</span><input value={displayName} onChange={(event) => setDisplayName(event.target.value)} disabled={busy} maxLength={120} required /></label>{!user ? <label className="form-field form-field-wide"><span>初始密码</span><input type="password" value={password} onChange={(event) => setPassword(event.target.value)} disabled={busy} minLength={12} maxLength={128} autoComplete="new-password" required /><small>至少 12 位，包含大小写字母、数字和符号</small></label> : null}<label className="form-field form-field-wide"><span>角色</span><select value={roleId} onChange={(event) => setRoleID(event.target.value)} disabled={busy}>{roles.map((role) => <option key={role.id} value={role.id}>{role.name} · {role.description}</option>)}</select></label></div>{user ? <label className="check-field"><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} disabled={busy} /><span><strong>启用账户</strong><small>停用会撤销该用户现有会话</small></span></label> : null}<label className="check-field"><input type="checkbox" checked={mustChange} onChange={(event) => setMustChange(event.target.checked)} disabled={busy} /><span><strong>下次登录必须修改密码</strong><small>适合由管理员分发的临时初始密码</small></span></label>{error ? <div className="form-error" role="alert">{error}</div> : null}<footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="submit" disabled={busy || !username.trim() || !displayName.trim() || !roleId || (!user && !password)}>{busy ? <LoaderCircle className="spin" size={15} /> : <Check size={15} />}{user ? '保存用户' : '创建用户'}</button></footer></form></section></div>
}

function ResetPasswordDialog({ user, onClose, onSaved }: { user: SecurityUser; onClose: () => void; onSaved: () => Promise<void> }) {
  const [password, setPassword] = useState(''); const [mustChange, setMustChange] = useState(true); const [busy, setBusy] = useState(false); const [error, setError] = useState<string | null>(null)
  const submit = async (event: FormEvent) => { event.preventDefault(); setBusy(true); setError(null); try { await resetUserPassword(user.id, { password, mustChangePassword: mustChange, revision: user.revision }); await onSaved() } catch (requestError) { setError(requestError instanceof Error ? requestError.message : '密码重置失败') } finally { setBusy(false) } }
  return <div className="dialog-backdrop"><section className="dialog security-dialog compact" role="dialog" aria-modal="true" aria-labelledby="reset-password-title"><header className="dialog-header"><div><h2 id="reset-password-title">重置用户密码</h2><p>{user.displayName} · @{user.username}</p></div><button className="icon-button" type="button" onClick={onClose} aria-label="关闭密码重置" title="关闭" disabled={busy}><X size={16} /></button></header><form className="instance-form" onSubmit={submit}><label className="form-field"><span>新密码</span><input type="password" value={password} onChange={(event) => setPassword(event.target.value)} minLength={12} maxLength={128} autoComplete="new-password" required autoFocus disabled={busy} /><small>保存后撤销该用户除当前管理会话外的所有会话</small></label><label className="check-field"><input type="checkbox" checked={mustChange} onChange={(event) => setMustChange(event.target.checked)} disabled={busy} /><span><strong>下次登录再次修改</strong></span></label>{error ? <div className="form-error" role="alert">{error}</div> : null}<footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="submit" disabled={busy || !password}><RotateCcwKey size={15} />确认重置</button></footer></form></section></div>
}

function APIClientDialog({ client, availablePermissions, onClose, onSaved }: { client?: APIClient; availablePermissions: Permission[]; onClose: () => void; onSaved: (result: APIClientSecret | string) => Promise<void> }) {
  const delegablePermissions = delegableAPIClientPermissions.filter((permission) => availablePermissions.includes(permission))
  const [name, setName] = useState(client?.name || ''); const [permissions, setPermissions] = useState<Permission[]>(client?.permissions || ['dashboard.read']); const [enabled, setEnabled] = useState(client?.enabled ?? true); const [expiresAt, setExpiresAt] = useState(client?.expiresAt ? toLocalDateTime(client.expiresAt) : ''); const [busy, setBusy] = useState(false); const [error, setError] = useState<string | null>(null)
  const toggle = (permission: Permission) => setPermissions((current) => current.includes(permission) ? current.filter((value) => value !== permission) : [...current, permission])
  const submit = async (event: FormEvent) => { event.preventDefault(); setBusy(true); setError(null); const input = { name: name.trim(), permissions, enabled, expiresAt: expiresAt ? new Date(expiresAt).toISOString() : undefined }; try { if (client) { await updateAPIClient(client.id, { ...input, revision: client.revision }); await onSaved('API Client 已更新') } else { await onSaved(await createAPIClient(input)) } } catch (requestError) { setError(requestError instanceof Error ? requestError.message : 'API Client 保存失败') } finally { setBusy(false) } }
  return <div className="dialog-backdrop"><section className="dialog security-dialog client-dialog" role="dialog" aria-modal="true" aria-labelledby="client-dialog-title"><header className="dialog-header"><div><h2 id="client-dialog-title">{client ? '编辑 API Client' : '创建 API Client'}</h2><p>{client ? `${client.tokenPrefix}... · revision ${client.revision}` : '密钥只会在创建成功后显示一次'}</p></div><button className="icon-button" type="button" onClick={onClose} aria-label="关闭 API Client 表单" title="关闭" disabled={busy}><X size={16} /></button></header><form className="instance-form" onSubmit={submit}><div className="form-grid"><label className="form-field"><span>名称</span><input value={name} onChange={(event) => setName(event.target.value)} maxLength={120} required autoFocus disabled={busy} /></label><label className="form-field"><span>到期时间</span><input type="datetime-local" value={expiresAt} onChange={(event) => setExpiresAt(event.target.value)} disabled={busy} /></label></div><label className="check-field"><input type="checkbox" checked={enabled} onChange={(event) => setEnabled(event.target.checked)} disabled={busy} /><span><strong>启用 Client</strong><small>停用后现有密钥立即失效</small></span></label><fieldset className="permission-picker"><legend>细粒度权限</legend><p>API Client 仅可获得只读权限和事件发布权限，不能代替用户执行管理或审批。</p><div>{delegablePermissions.map((permission) => <label key={permission}><input type="checkbox" checked={permissions.includes(permission)} onChange={() => toggle(permission)} disabled={busy} /><span><strong>{permissionLabels[permission] || permission}</strong><small>{permission}</small></span></label>)}</div></fieldset>{error ? <div className="form-error" role="alert">{error}</div> : null}<footer className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="submit" disabled={busy || !name.trim() || permissions.length === 0}>{busy ? <LoaderCircle className="spin" size={15} /> : <KeyRound size={15} />}{client ? '保存 Client' : '创建并显示密钥'}</button></footer></form></section></div>
}

function APIClientRotateDialog({ client, onClose, onRotated }: { client: APIClient; onClose: () => void; onRotated: (result: APIClientSecret) => Promise<void> }) {
  const [confirmed, setConfirmed] = useState(false); const [busy, setBusy] = useState(false); const [error, setError] = useState<string | null>(null)
  const rotate = async () => { setBusy(true); setError(null); try { await onRotated(await rotateAPIClient(client.id, { revision: client.revision })) } catch (requestError) { setError(requestError instanceof Error ? requestError.message : 'API Client 密钥轮换失败') } finally { setBusy(false) } }
  return <div className="dialog-backdrop"><section className="dialog security-dialog compact" role="alertdialog" aria-modal="true" aria-labelledby="rotate-client-title"><header className="dialog-header"><div><h2 id="rotate-client-title">轮换 API Client 密钥</h2><p>{client.name} · {client.tokenPrefix}... · revision {client.revision}</p></div><button className="icon-button" type="button" onClick={onClose} aria-label="关闭密钥轮换确认" title="关闭" disabled={busy}><X size={16} /></button></header><div className="one-time-secret"><div className="secret-warning"><AlertTriangle size={17} /><span><strong>旧密钥会立即失效</strong><small>所有使用此 Client 的 SDK、Webhook 和自动化任务都必须更新为新密钥。</small></span></div><label className="check-field"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} disabled={busy} /><span><strong>我确认已准备好更新所有依赖连接</strong></span></label>{error ? <div className="form-error" role="alert">{error}</div> : null}</div><footer className="secret-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="button" disabled={!confirmed || busy} onClick={() => void rotate()}>{busy ? <LoaderCircle className="spin" size={15} /> : <RotateCw size={15} />}确认轮换</button></footer></section></div>
}

function OneTimeSecretDialog({ secret, onClose }: { secret: APIClientSecret; onClose: () => void }) {
  const [copied, setCopied] = useState(false); const [acknowledged, setAcknowledged] = useState(false)
  const copy = async () => { await navigator.clipboard.writeText(secret.oneTimeSecret); setCopied(true) }
  return <div className="dialog-backdrop"><section className="dialog security-dialog secret-dialog" role="dialog" aria-modal="true" aria-labelledby="one-time-secret-title"><header className="dialog-header"><div><h2 id="one-time-secret-title">保存一次性密钥</h2><p>{secret.client.name} · 关闭后无法再次查看</p></div></header><div className="one-time-secret"><div className="secret-warning"><AlertTriangle size={17} /><span><strong>这是唯一一次完整显示</strong><small>RelayCtl 只持久化不可逆哈希</small></span></div><div className="secret-value"><code>{secret.oneTimeSecret}</code><button className="icon-button" type="button" onClick={() => void copy()} title="复制密钥" aria-label="复制一次性密钥">{copied ? <Check size={16} /> : <Clipboard size={16} />}</button></div><label className="check-field"><input type="checkbox" checked={acknowledged} onChange={(event) => setAcknowledged(event.target.checked)} /><span><strong>我已安全保存此密钥</strong></span></label></div><footer className="secret-actions"><button className="primary-button" type="button" disabled={!acknowledged} onClick={onClose}>销毁显示并关闭</button></footer></section></div>
}

function RetentionRunDialog({ policy, onClose, onRun }: { policy: DataRetentionPolicy; onClose: () => void; onRun: () => Promise<void> }) {
  const [confirmed, setConfirmed] = useState(false); const [busy, setBusy] = useState(false); const [error, setError] = useState<string | null>(null)
  const run = async () => { setBusy(true); setError(null); try { await onRun() } catch (requestError) { setError(requestError instanceof Error ? requestError.message : '运行失败') } finally { setBusy(false) } }
  return <div className="dialog-backdrop"><section className="dialog security-dialog compact" role="alertdialog" aria-modal="true" aria-labelledby="retention-run-title"><header className="dialog-header"><div><h2 id="retention-run-title">立即运行保留任务</h2><p>先生成聚合数据，再清理超过保留窗口的历史记录</p></div><button className="icon-button" type="button" onClick={onClose} aria-label="关闭保留任务确认" title="关闭" disabled={busy}><X size={16} /></button></header><div className="retention-impact"><span><strong>{policy.rawRequestDays} 天</strong><small>原始请求保留</small></span><span><strong>{policy.rollupDays} 天</strong><small>聚合数据保留</small></span><span><strong>{policy.securityAuditDays} 天</strong><small>安全审计保留</small></span></div><div className="retention-confirm"><label className="check-field"><input type="checkbox" checked={confirmed} onChange={(event) => setConfirmed(event.target.checked)} disabled={busy} /><span><strong>我已核对当前保留窗口</strong><small>超过窗口的数据会被永久清理</small></span></label>{error ? <div className="form-error" role="alert">{error}</div> : null}</div><footer className="secret-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={busy}>取消</button><button className="primary-button" type="button" disabled={!confirmed || busy} onClick={() => void run()}>{busy ? <LoaderCircle className="spin" size={15} /> : <DatabaseBackup size={15} />}确认运行</button></footer></section></div>
}

function SecurityRequestState({ loading, error, onRetry }: { loading?: boolean; error?: string; onRetry?: () => void }) { return <section className="security-request-state">{loading ? <LoaderCircle className="spin" size={22} /> : <AlertTriangle size={22} />}<strong>{loading ? '加载安全与运维数据' : '无法加载安全与运维数据'}</strong>{error ? <span>{error}</span> : null}{onRetry ? <button className="secondary-button" type="button" onClick={onRetry}><RefreshCw size={15} />重试</button> : null}</section> }
function SecurityEmpty({ icon: Icon, title }: { icon: typeof Users; title: string }) { return <div className="security-empty"><Icon size={20} /><strong>{title}</strong></div> }
function roleLabel(value: string) { return ({ owner: '所有者', admin: '管理员', operator: '操作员', approver: '审批员', viewer: '只读用户', auditor: '审计员' } as Record<string, string>)[value] || value }
function auditActionLabel(value: string) { return ({ 'auth.login': '用户登录', 'auth.logout': '退出登录', 'auth.change_password': '修改密码', 'users.create': '创建用户', 'users.update': '更新用户', 'users.reset_password': '重置密码', 'api_clients.create': '创建 API Client', 'api_clients.update': '更新 API Client', 'api_clients.rotate': '轮换 API Client 密钥', 'retention.update': '更新保留策略', 'retention.run': '运行保留任务' } as Record<string, string>)[value] || value.replaceAll('_', ' ') }
function maintenanceTypeLabel(value: string) { return ({ backup: 'PostgreSQL 备份', restore_drill: '恢复演练', retention: '保留与降采样' } as Record<string, string>)[value] || value }
function maintenanceStatusLabel(value: string) { return ({ running: '运行中', succeeded: '已成功', failed: '失败', skipped: '已跳过' } as Record<string, string>)[value] || value }
function shortID(value: string) { return value.length > 12 ? `${value.slice(0, 8)}...` : value }
function compactDetails(details: Record<string, unknown>) { const value = JSON.stringify(details); return value.length > 180 ? `${value.slice(0, 177)}...` : value }
function toLocalDateTime(value: string) { const date = new Date(value); const local = new Date(date.getTime() - date.getTimezoneOffset() * 60_000); return local.toISOString().slice(0, 16) }
function retentionResultSummary(result: RetentionResult) { if (result.skipped) return '已有保留任务运行，本次已安全跳过'; const purged = result.requestObservationsPurged + result.rollupsPurged + result.collectionRunsPurged + result.configSnapshotsPurged + result.securityAuditsPurged + result.integrationEventsPurged; return `保留任务完成：写入 ${result.rollupsWritten} 条聚合，清理 ${purged} 条历史记录` }
