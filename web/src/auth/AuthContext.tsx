import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'

/* oxlint-disable react/only-export-components -- The provider and its context hook are one public auth boundary. */
import {
  changePassword,
  getAuthStatus,
  login,
  logout,
  setupOwner,
  subscribeAPIAuthFailures,
  type APIAuthFailure,
} from '../api'
import type { AuthStatus, Permission, Principal } from '../types'

interface AuthContextValue {
  loading: boolean
  error: string | null
  setupRequired: boolean
  authenticated: boolean
  principal: Principal | null
  forbidden: APIAuthFailure | null
  can: (permission: Permission) => boolean
  canAny: (permissions: readonly Permission[]) => boolean
  refresh: () => Promise<void>
  signIn: (username: string, password: string) => Promise<void>
  initializeOwner: (input: { username: string; displayName: string; password: string }) => Promise<void>
  signOut: () => Promise<void>
  updatePassword: (currentPassword: string, newPassword: string) => Promise<void>
  dismissForbidden: () => void
}

const AuthContext = createContext<AuthContextValue | null>(null)

const unauthenticatedStatus: AuthStatus = {
  setupRequired: false,
  authenticated: false,
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [forbidden, setForbidden] = useState<APIAuthFailure | null>(null)

  const refresh = useCallback(async () => {
    setLoading(true)
    try {
      setStatus(await getAuthStatus())
      setError(null)
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : '无法确认登录状态')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => subscribeAPIAuthFailures((failure) => {
    if (failure.status === 401) {
      setStatus(unauthenticatedStatus)
      setForbidden(null)
      return
    }
    setForbidden(failure)
  }), [])

  useEffect(() => {
    void refresh()
  }, [refresh])

  const signIn = useCallback(async (username: string, password: string) => {
    const result = await login({ username, password })
    setStatus({ setupRequired: false, authenticated: true, principal: result.principal })
    setError(null)
    setForbidden(null)
  }, [])

  const initializeOwner = useCallback(async (input: { username: string; displayName: string; password: string }) => {
    const result = await setupOwner(input)
    setStatus({ setupRequired: false, authenticated: true, principal: result.principal })
    setError(null)
    setForbidden(null)
  }, [])

  const signOut = useCallback(async () => {
    try {
      await logout()
    } finally {
      setStatus(unauthenticatedStatus)
      setForbidden(null)
    }
  }, [])

  const updatePassword = useCallback(async (currentPassword: string, newPassword: string) => {
    await changePassword({ currentPassword, newPassword })
    setStatus((current) => current?.principal ? {
      ...current,
      principal: { ...current.principal, mustChangePassword: false },
    } : current)
    setError(null)
  }, [])

  const permissionSet = useMemo(
    () => new Set<Permission>(status?.principal?.permissions || []),
    [status?.principal?.permissions],
  )
  const can = useCallback((permission: Permission) => permissionSet.has(permission), [permissionSet])
  const canAny = useCallback(
    (permissions: readonly Permission[]) => permissions.some((permission) => permissionSet.has(permission)),
    [permissionSet],
  )
  const dismissForbidden = useCallback(() => setForbidden(null), [])

  const value = useMemo<AuthContextValue>(() => ({
    loading,
    error,
    setupRequired: status?.setupRequired || false,
    authenticated: status?.authenticated || false,
    principal: status?.principal || null,
    forbidden,
    can,
    canAny,
    refresh,
    signIn,
    initializeOwner,
    signOut,
    updatePassword,
    dismissForbidden,
  }), [
    can,
    canAny,
    dismissForbidden,
    error,
    forbidden,
    initializeOwner,
    loading,
    refresh,
    signIn,
    signOut,
    status,
    updatePassword,
  ])

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  const context = useContext(AuthContext)
  if (!context) throw new Error('useAuth must be used inside AuthProvider')
  return context
}
