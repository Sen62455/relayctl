import { MoreHorizontal, PlugZap, RefreshCw, Trash2 } from 'lucide-react'
import { formatRelative } from '../lib/format'
import { providerMeta } from '../lib/providers'
import type { Instance } from '../types'
import { StatusLabel } from './Status'

interface InstanceTableProps {
  instances: Instance[]
  busy?: { id: string; action: 'probe' | 'sync' | 'delete' } | null
  onSync?: (instance: Instance) => void
  onProbe?: (instance: Instance) => void
  onDelete?: (instance: Instance) => void
  compact?: boolean
	readOnly?: boolean
}

export function InstanceTable({ instances, busy, onSync, onProbe, onDelete, compact = false, readOnly = false }: InstanceTableProps) {
	const showActions = !compact && !readOnly
  return (
    <section className={`panel instance-panel ${compact ? 'compact' : ''}`}>
      <div className="section-heading">
        <div>
          <h2>实例健康</h2>
          <p>{instances.length} 个已配置管理端点</p>
        </div>
        {compact ? <MoreHorizontal size={19} aria-hidden="true" /> : null}
      </div>
      {instances.length === 0 ? (
        <div className="empty-state">
          <strong>还没有实例</strong>
          <span>添加第一个管理端点后会显示健康状态</span>
        </div>
      ) : (
        <>
          <div className="instance-table-wrap">
            <table className="instance-table">
              <thead>
                <tr>
                  <th>实例</th>
                  <th>平台</th>
                  <th>状态</th>
                  <th>延迟</th>
                  <th>版本</th>
                  <th>最后同步</th>
				{showActions ? <th aria-label="操作" /> : null}
                </tr>
              </thead>
              <tbody>
                {instances.map((instance) => {
                  const provider = providerMeta[instance.kind]
                  return (
                    <tr key={instance.id}>
                      <td>
                        <div className="instance-name-cell">
                          <span className="provider-line" style={{ background: provider.color }} />
                          <span>
                            <strong>{instance.name}</strong>
                            <small title={instance.baseUrl}>{instance.baseUrl}</small>
                          </span>
                        </div>
                      </td>
                      <td>{provider.label}</td>
                      <td><StatusLabel status={instance.status} /></td>
                      <td>{instance.latencyMs ? `${instance.latencyMs} ms` : '--'}</td>
                      <td>{instance.version || '--'}</td>
                      <td>{formatRelative(instance.lastSeenAt)}</td>
					{showActions ? (
                        <td>
                          <div className="row-actions">
                            <button
                              className="icon-button"
                              type="button"
                              title="同步数据"
                              aria-label={`同步 ${instance.name} 数据`}
                              disabled={busy?.id === instance.id}
                              onClick={() => onSync?.(instance)}
                            >
                              <RefreshCw size={16} className={busy?.id === instance.id && busy.action === 'sync' ? 'spin' : undefined} />
                            </button>
                            <button
                              className="icon-button"
                              type="button"
                              title="测试连接"
                              aria-label={`测试 ${instance.name} 连接`}
                              disabled={busy?.id === instance.id}
                              onClick={() => onProbe?.(instance)}
                            >
                              <PlugZap size={16} />
                            </button>
                            <button
                              className="icon-button danger-button"
                              type="button"
                              title="删除实例"
                              aria-label={`删除 ${instance.name}`}
                              disabled={busy?.id === instance.id}
                              onClick={() => onDelete?.(instance)}
                            >
                              <Trash2 size={16} />
                            </button>
                          </div>
                        </td>
                      ) : null}
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>

          <div className="instance-mobile-list">
            {instances.map((instance) => {
              const provider = providerMeta[instance.kind]
              return (
                <article className="instance-mobile-row" key={instance.id}>
                  <span className="provider-symbol" style={{ '--provider-color': provider.color } as React.CSSProperties}>
                    {provider.shortLabel}
                  </span>
                  <div className="mobile-instance-copy">
                    <strong>{instance.name}</strong>
                    <span>{provider.label} · {instance.latencyMs ? `${instance.latencyMs} ms` : '--'}</span>
                    <small>{formatRelative(instance.lastSeenAt)}</small>
                  </div>
                  <StatusLabel status={instance.status} />
				{showActions ? (
                    <div className="mobile-instance-actions">
                      <button
                        className="icon-button"
                        type="button"
                        title="同步数据"
                        aria-label={`同步 ${instance.name} 数据`}
                        disabled={busy?.id === instance.id}
                        onClick={() => onSync?.(instance)}
                      >
                        <RefreshCw size={16} className={busy?.id === instance.id && busy.action === 'sync' ? 'spin' : undefined} />
                      </button>
                      <button
                        className="icon-button"
                        type="button"
                        title="测试连接"
                        aria-label={`测试 ${instance.name} 连接`}
                        disabled={busy?.id === instance.id}
                        onClick={() => onProbe?.(instance)}
                      >
                        <PlugZap size={16} />
                      </button>
                    </div>
                  ) : null}
                </article>
              )
            })}
          </div>
        </>
      )}
    </section>
  )
}
