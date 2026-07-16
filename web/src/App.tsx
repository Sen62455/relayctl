import { lazy, Suspense, useCallback, useState, type ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { AuthProvider, useAuth } from './auth/AuthContext'
import { AppShell } from './components/AppShell'
import { useOverview } from './hooks/useOverview'
import { useRuntimeStatus } from './hooks/useRuntimeStatus'
import { OverviewPage } from './pages/OverviewPage'
import { AuthLoadingPage, AuthPage, RequiredPasswordChangePage } from './pages/AuthPage'
import type { Permission } from './types'
import './App.css'

const InstancesPage = lazy(() => import('./pages/InstancesPage').then((module) => ({ default: module.InstancesPage })))
const ResourcesPage = lazy(() => import('./pages/ResourcesPage').then((module) => ({ default: module.ResourcesPage })))
const UsagePage = lazy(() => import('./pages/UsagePage').then((module) => ({ default: module.UsagePage })))
const EventsPage = lazy(() => import('./pages/EventsPage').then((module) => ({ default: module.EventsPage })))
const DeepManagementPage = lazy(() => import('./pages/DeepManagementPage').then((module) => ({ default: module.DeepManagementPage })))
const TopologyPage = lazy(() => import('./pages/TopologyPage').then((module) => ({ default: module.TopologyPage })))
const SettingsPage = lazy(() => import('./pages/SettingsPage').then((module) => ({ default: module.SettingsPage })))
const DiagnosticsPage = lazy(() => import('./pages/DiagnosticsPage').then((module) => ({ default: module.DiagnosticsPage })))
const ReliabilityPage = lazy(() => import('./pages/ReliabilityPage').then((module) => ({ default: module.ReliabilityPage })))
const TenantOperationsPage = lazy(() => import('./pages/TenantOperationsPage').then((module) => ({ default: module.TenantOperationsPage })))
const GovernancePage = lazy(() => import('./pages/GovernancePage').then((module) => ({ default: module.GovernancePage })))
const SecurityOperationsPage = lazy(() => import('./pages/SecurityOperationsPage').then((module) => ({ default: module.SecurityOperationsPage })))

function App() {
	return (
		<BrowserRouter>
			<AuthProvider>
				<AuthGate />
			</AuthProvider>
		</BrowserRouter>
	)
}

function AuthGate() {
	const { loading, setupRequired, authenticated, principal } = useAuth()
	if (loading) return <AuthLoadingPage />
	if (!authenticated) {
		const path = setupRequired ? '/setup' : '/login'
		return <Routes><Route path={path} element={<AuthPage />} /><Route path="*" element={<Navigate to={path} replace />} /></Routes>
	}
	if (principal?.mustChangePassword) {
		return <Routes><Route path="/change-password" element={<RequiredPasswordChangePage />} /><Route path="*" element={<Navigate to="/change-password" replace />} /></Routes>
	}
	return <AuthenticatedApp />
}

function AuthenticatedApp() {
  const { can, canAny } = useAuth()
  const [refreshEpoch, setRefreshEpoch] = useState(0)
  const {
    overview,
    loading,
    refreshing: overviewRefreshing,
    error: overviewError,
    refresh: refreshOverview,
  } = useOverview(can('dashboard.read'))
  const {
    runtime,
    refreshing: runtimeRefreshing,
    error: runtimeError,
    refresh: refreshRuntime,
  } = useRuntimeStatus()
  const refresh = useCallback(async () => {
    await Promise.all([refreshOverview(), refreshRuntime()])
    setRefreshEpoch((value) => value + 1)
  }, [refreshOverview, refreshRuntime])

  const securityPermissions: Permission[] = ['users.read', 'api_clients.manage', 'audits.read', 'backups.read', 'system.upgrade']
  const fallback = can('dashboard.read') ? '/' : canAny(securityPermissions) ? '/security' : can('settings.read') ? '/settings' : '/login'

  return (
      <AppShell
        overview={overview}
        runtime={runtime}
        runtimeError={runtimeError}
        refreshing={overviewRefreshing || runtimeRefreshing}
        onRefresh={refresh}
      >
        <Suspense fallback={<div className="route-skeleton" aria-label="页面加载中" />}>
          <Routes>
			<Route path="/" element={<PermissionRoute permission="dashboard.read"><OverviewPage overview={overview} loading={loading} error={overviewError} onRetry={() => void refreshOverview()} /></PermissionRoute>} />
			<Route path="/instances" element={<PermissionRoute permission="instances.read"><InstancesPage instances={overview?.instances || []} onChanged={refresh} /></PermissionRoute>} />
			<Route path="/resources" element={<PermissionRoute permission="resources.read"><ResourcesPage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/management" element={<PermissionRoute permission="resources.manage"><DeepManagementPage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/tenant-operations" element={<PermissionRoute permission="tenants.read"><TenantOperationsPage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/governance" element={<PermissionRoute permission="governance.read"><GovernancePage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/usage" element={<PermissionRoute permission="usage.read"><UsagePage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/reliability" element={<PermissionRoute permission="reliability.read"><ReliabilityPage instances={overview?.instances || []} refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/topology" element={<PermissionRoute permission="topology.read"><TopologyPage refreshEpoch={refreshEpoch} onChanged={refresh} /></PermissionRoute>} />
			<Route path="/events" element={<PermissionRoute permission="events.read"><EventsPage instances={overview?.instances || []} refreshEpoch={refreshEpoch} onChanged={refresh} /></PermissionRoute>} />
			<Route path="/diagnostics" element={<PermissionRoute permission="diagnostics.read"><DiagnosticsPage refreshEpoch={refreshEpoch} /></PermissionRoute>} />
			<Route path="/settings" element={<PermissionRoute permission="settings.read"><SettingsPage runtime={runtime} runtimeError={runtimeError} /></PermissionRoute>} />
			<Route path="/security" element={<PermissionRoute any={securityPermissions}><SecurityOperationsPage /></PermissionRoute>} />
			<Route path="*" element={<Navigate to={fallback} replace />} />
          </Routes>
        </Suspense>
      </AppShell>
  )
}

function PermissionRoute({ permission, any, children }: { permission?: Permission; any?: Permission[]; children: ReactNode }) {
	const { can, canAny } = useAuth()
	const allowed = permission ? can(permission) : any ? canAny(any) : true
	return allowed ? children : <PermissionDenied />
}

function PermissionDenied() {
	return <section className="load-error"><h2>没有访问权限</h2><p>当前角色未获得此页面所需的细粒度权限。</p></section>
}

export default App
