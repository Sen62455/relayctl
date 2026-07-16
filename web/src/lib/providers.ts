import type { PlatformKind } from '../types'

export interface ProviderMeta {
  label: string
  shortLabel: string
  role: 'edge' | 'upstream'
  color: string
  description: string
  credentials: Array<{
    key: string
    label: string
    placeholder: string
    type?: 'password' | 'text'
  }>
}

export const providerMeta: Record<PlatformKind, ProviderMeta> = {
  newapi: {
    label: 'NewAPI',
    shortLabel: 'NEW',
    role: 'edge',
    color: 'var(--edge)',
    description: '边缘网关与渠道统计',
    credentials: [
      {
        key: 'access_token',
        label: '管理员访问令牌',
        placeholder: '输入 NewAPI access token',
        type: 'password',
      },
      {
        key: 'user_id',
        label: '管理员用户 ID',
        placeholder: '例如 1',
        type: 'text',
      },
    ],
  },
  cpamp: {
    label: 'CPA Manager Plus',
    shortLabel: 'CPAMP',
    role: 'upstream',
    color: 'var(--cpa)',
    description: 'CPA 持久化管理与分析',
    credentials: [
      {
        key: 'admin_key',
        label: 'Admin Key',
        placeholder: '输入 CPAMP 独立管理员密钥',
        type: 'password',
      },
    ],
  },
  cliproxyapi: {
    label: 'CLIProxyAPI',
    shortLabel: 'CPA',
    role: 'upstream',
    color: 'var(--cpa)',
    description: '核心代理管理端点',
    credentials: [
      {
        key: 'management_key',
        label: 'Management Key',
        placeholder: '输入 CPA 管理密钥',
        type: 'password',
      },
    ],
  },
  sub2api: {
    label: 'Sub2API',
    shortLabel: 'SUB2',
    role: 'upstream',
    color: 'var(--sub2api)',
    description: '账号池与使用量快照',
    credentials: [
      {
        key: 'api_key',
        label: 'Admin API Key',
        placeholder: '输入 Sub2API 管理密钥',
        type: 'password',
      },
    ],
  },
}

export const platformKinds = Object.keys(providerMeta) as PlatformKind[]
