import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  BellRing,
  BadgeDollarSign,
  Activity,
  Boxes,
  ChartNoAxesCombined,
  GitBranch,
  LayoutDashboard,
  ListChecks,
  Stethoscope,
  RefreshCw,
  Server,
  Settings2,
  Waypoints,
	ShieldCheck,
	KeyRound,
	LogOut,
	UserRound,
	UsersRound,
	X,
} from 'lucide-react'
import { NavLink, useLocation, useNavigate } from 'react-router-dom'
import { formatClock } from '../lib/format'
import { formatRuntimeSummary, isRuntimeHealthy } from '../lib/runtime'
import type { DashboardOverview, RuntimeStatus } from '../types'
import type { Permission } from '../types'
import { useAuth } from '../auth/AuthContext'
import { ChangePasswordDialog } from './ChangePasswordDialog'

const navigation = [
  { to: '/', label: '统一总览', icon: LayoutDashboard, permissions: ['dashboard.read'] },
  { to: '/instances', label: '实例', icon: Server, permissions: ['instances.read'] },
  { to: '/resources', label: '资源', icon: Boxes, permissions: ['resources.read'] },
  { to: '/management', label: '深度管理', icon: ListChecks, permissions: ['resources.manage'] },
  { to: '/tenant-operations', label: '租户与计费', icon: BadgeDollarSign, permissions: ['tenants.read'] },
  { to: '/governance', label: '配置治理', icon: ShieldCheck, permissions: ['governance.read'] },
  { to: '/usage', label: '用量与成本', icon: ChartNoAxesCombined, permissions: ['usage.read'] },
  { to: '/reliability', label: '请求与 SLO', icon: Activity, permissions: ['reliability.read'] },
  { to: '/topology', label: '拓扑归因', icon: GitBranch, permissions: ['topology.read'] },
  { to: '/events', label: '事件', icon: BellRing, permissions: ['events.read'] },
  { to: '/diagnostics', label: '采集诊断', icon: Stethoscope, permissions: ['diagnostics.read'], desktopOnly: true },
	{ to: '/security', label: '安全与运维', icon: UsersRound, permissions: ['users.read', 'api_clients.manage', 'audits.read', 'backups.read', 'system.upgrade'] },
  { to: '/settings', label: '设置', icon: Settings2, permissions: ['settings.read'], desktopOnly: true },
]

const pageTitles: Record<string, { title: string; subtitle: string }> = {
  '/': { title: '统一总览', subtitle: '跨平台健康、流量与成本' },
  '/instances': { title: '实例', subtitle: '管理平台连接与采集状态' },
  '/resources': { title: '资源', subtitle: '统一查看账号池与调度状态' },
  '/management': { title: '深度管理', subtitle: '预览、执行与审计跨平台批量操作' },
  '/tenant-operations': { title: '租户、令牌与计费运营', subtitle: '统一额度、订阅、成本、预算和审批' },
  '/governance': { title: '配置治理与自动化', subtitle: '快照、漂移、期望状态、审批与可回滚执行' },
  '/usage': { title: '用量与成本', subtitle: '分层查看边缘请求与上游尝试' },
  '/reliability': { title: '统一请求分析与 SLO', subtitle: '性能、错误、关联、燃尽与容量预测' },
  '/topology': { title: '拓扑与成本归因', subtitle: '关系、链路质量、故障与容量' },
  '/events': { title: '告警与事件', subtitle: '规则、处置时间线与通知投递' },
  '/diagnostics': { title: '能力发现与采集诊断', subtitle: '端点证据、插件关系与空数据定位' },
  '/settings': { title: '设置', subtitle: '运行参数与安全状态' },
	'/security': { title: '安全与运维', subtitle: '用户、角色、API Client、审计、保留与升级' },
}

interface AppShellProps {
  children: ReactNode
  overview: DashboardOverview | null
  runtime: RuntimeStatus | null
  runtimeError: string | null
  refreshing: boolean
  onRefresh: () => void | Promise<void>
}

export function AppShell({ children, overview, runtime, runtimeError, refreshing, onRefresh }: AppShellProps) {
  const location = useLocation()
  const navigate = useNavigate()
	const { principal, canAny, forbidden, dismissForbidden, signOut } = useAuth()
	const [accountMenuOpen, setAccountMenuOpen] = useState(false)
	const [passwordDialogOpen, setPasswordDialogOpen] = useState(false)
	const [passwordNotice, setPasswordNotice] = useState(false)
	const activeMobileNavigation = useRef<HTMLAnchorElement | null>(null)
  const page = pageTitles[location.pathname] || pageTitles['/']
	const visibleNavigation = navigation.filter((item) => canAny(item.permissions as Permission[]))
	const hasSettings = canAny(['settings.read'])

	useEffect(() => setAccountMenuOpen(false), [location.pathname])
	useEffect(() => {
		activeMobileNavigation.current?.scrollIntoView({ block: 'nearest', inline: 'center' })
	}, [location.pathname])
	useEffect(() => {
		if (!passwordNotice) return
		const timeout = window.setTimeout(() => setPasswordNotice(false), 4_200)
		return () => window.clearTimeout(timeout)
	}, [passwordNotice])

  return (
    <div className="app-shell">
      <aside className="side-rail">
        <button className="brand" type="button" onClick={() => navigate('/')}>
          <span className="brand-mark" aria-hidden="true">
            <Waypoints size={20} />
          </span>
          <span>
            <strong>RelayCtl</strong>
            <small>Control Plane</small>
          </span>
        </button>

        <nav className="side-nav" aria-label="主导航">
			{visibleNavigation.map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              end={to === '/'}
              className={({ isActive }) => (isActive ? 'nav-item active' : 'nav-item')}
            >
              <Icon size={19} />
              <span>{label}</span>
            </NavLink>
          ))}
        </nav>

        <div className="rail-runtime">
          <span
            className={`runtime-dot ${runtime && isRuntimeHealthy(runtime) && !runtimeError ? '' : 'runtime-unavailable'}`}
          />
          <span>
            {runtime
              ? formatRuntimeSummary(runtime)
              : runtimeError
                ? '运行状态不可用'
                : '读取运行状态'}
          </span>
        </div>
      </aside>

      <div className="app-main">
        <header className="topbar">
          <div className="mobile-brand" aria-label="RelayCtl">
            <span className="brand-mark" aria-hidden="true">
              <Waypoints size={18} />
            </span>
          </div>
          <div className="page-heading">
            <h1>{page.title}</h1>
            <p>{page.subtitle}</p>
          </div>
          <div className="topbar-actions">
            <div className="sync-state">
              <span>最后同步</span>
              <strong>{formatClock(overview?.generatedAt)}</strong>
            </div>
			{hasSettings ? <button
              className="icon-button mobile-settings"
              type="button"
              title="设置"
              aria-label="设置"
              onClick={() => navigate('/settings')}
            >
              <Settings2 size={18} />
			</button> : null}
            <button
              className="secondary-button refresh-button"
              type="button"
              title="立即刷新"
              aria-label="立即刷新"
              onClick={() => void onRefresh()}
              disabled={refreshing}
            >
              <RefreshCw size={17} className={refreshing ? 'spin' : undefined} />
              <span>立即刷新</span>
            </button>
			<div className="account-menu">
				<button className="account-menu-trigger" type="button" aria-haspopup="menu" aria-expanded={accountMenuOpen} onClick={() => setAccountMenuOpen((value) => !value)}>
					<span><UserRound size={16} /></span><span><strong>{principal?.displayName || principal?.name}</strong><small>{principal?.roleId || principal?.type}</small></span>
				</button>
				{accountMenuOpen ? <div className="account-menu-popover" role="menu"><button type="button" role="menuitem" onClick={() => { setAccountMenuOpen(false); setPasswordDialogOpen(true) }}><KeyRound size={15} />修改密码</button><button type="button" role="menuitem" onClick={() => void signOut()}><LogOut size={15} />退出登录</button></div> : null}
			</div>
          </div>
        </header>

        <main className="content">{children}</main>
      </div>

      <nav className="bottom-nav" aria-label="移动端主导航">
		{visibleNavigation
          .filter((item) => !item.desktopOnly)
          .map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              end={to === '/'}
				ref={location.pathname === to ? activeMobileNavigation : undefined}
              className={({ isActive }) => (isActive ? 'bottom-nav-item active' : 'bottom-nav-item')}
            >
              <Icon size={19} />
				<span>{label === '用量与成本' ? '用量' : label === '请求与 SLO' ? '请求' : label === '拓扑归因' ? '拓扑' : label === '深度管理' ? '管理' : label === '租户与计费' ? '租户' : label === '配置治理' ? '治理' : label === '安全与运维' ? '安全' : label}</span>
            </NavLink>
          ))}
      </nav>

		{forbidden ? <div className="permission-toast" role="alert"><ShieldCheck size={16} /><span><strong>权限不足</strong><small>{forbidden.message}</small></span><button type="button" title="关闭" aria-label="关闭权限提示" onClick={dismissForbidden}><X size={14} /></button></div> : null}
		{passwordNotice ? <div className="toast" role="status">密码已更新，其他会话已撤销</div> : null}
		<ChangePasswordDialog open={passwordDialogOpen} onClose={() => setPasswordDialogOpen(false)} onSaved={() => setPasswordNotice(true)} />
    </div>
  )
}
