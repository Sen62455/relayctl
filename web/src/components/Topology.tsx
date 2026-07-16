import { ArrowRight, Router, ServerCog } from 'lucide-react'
import { Link } from 'react-router-dom'
import { providerMeta } from '../lib/providers'
import type { Instance, TopologyRelation } from '../types'
import { StatusLabel } from './Status'

function TopologyNode({ instance, detail }: { instance: Instance; detail?: string }) {
  const provider = providerMeta[instance.kind]
  return (
    <div className="topology-node">
      <span className="provider-symbol" style={{ '--provider-color': provider.color } as React.CSSProperties}>
        {provider.shortLabel}
      </span>
      <span className="topology-copy">
        <strong>{instance.name}</strong>
        <small>
          {detail || `${instance.latencyMs ? `${instance.latencyMs} ms` : '--'} · ${provider.label}`}
        </small>
      </span>
      <StatusLabel status={instance.status} />
    </div>
  )
}

export function Topology({ instances, relations }: { instances: Instance[]; relations: TopologyRelation[] }) {
  const routes = relations.filter((relation) => relation.enabled && relation.type === 'routes_to')
  const edgeIds = new Set(routes.map((relation) => relation.sourceInstanceId))
  const upstreamIds = new Set(routes.map((relation) => relation.targetInstanceId))
  const edge = instances.filter((instance) => edgeIds.has(instance.id))
  const upstream = instances.filter((instance) => upstreamIds.has(instance.id))
  return (
    <section className="panel topology-panel">
      <div className="section-heading">
        <div>
          <h2>路由拓扑</h2>
          <p>{routes.length} 条启用关系 · {new Set(routes.map((route) => route.sourceResourceId).filter(Boolean)).size} 个渠道</p>
        </div>
        <Link className="text-button" to="/topology">查看归因</Link>
      </div>
      <div className="topology-flow">
        <div className="topology-group edge-group">
          <div className="topology-group-label">
            <Router size={16} />
            <span>NewAPI 边缘</span>
          </div>
          <div className="topology-list">
            {edge.length > 0 ? edge.map((instance) => <TopologyNode key={instance.id} instance={instance} detail={`${routes.filter((route) => route.sourceInstanceId === instance.id).length} 条 routes_to`} />) : <EmptyNode label="未配置 NewAPI 路由" />}
          </div>
        </div>
        <div className="topology-connector" aria-hidden="true">
          <ArrowRight size={22} />
          <span>routes_to</span>
        </div>
        <div className="topology-group upstream-group">
          <div className="topology-group-label">
            <ServerCog size={16} />
            <span>上游代理</span>
          </div>
          <div className="topology-list upstream-list">
            {upstream.length > 0 ? upstream.map((instance) => <TopologyNode key={instance.id} instance={instance} detail={`${routes.filter((route) => route.targetInstanceId === instance.id).length} 条入口关系`} />) : <EmptyNode label="未配置上游关系" />}
          </div>
        </div>
      </div>
    </section>
  )
}

function EmptyNode({ label }: { label: string }) {
  return <div className="topology-empty">{label}</div>
}
