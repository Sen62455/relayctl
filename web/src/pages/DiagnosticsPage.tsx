import { useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  Check,
  CircleHelp,
  ExternalLink,
  Link2,
  LoaderCircle,
  PlugZap,
  RefreshCw,
  ServerCog,
  ShieldAlert,
  Stethoscope,
  X,
} from 'lucide-react'
import { getDiagnostics, linkCPAMPPlugin } from '../api'
import { useAuth } from '../auth/AuthContext'
import { formatDateTime, formatRelative } from '../lib/format'
import type {
  CPAMPLinkRequest,
  DiagnosticFinding,
  DiagnosticsReport,
  ExternalResource,
  Instance,
  InstanceCapability,
  InstanceDiagnostic,
} from '../types'
import './DiagnosticsPage.css'

interface DiagnosticsPageProps {
  refreshEpoch: number
}

export function DiagnosticsPage({ refreshEpoch }: DiagnosticsPageProps) {
	const { can } = useAuth()
	const canManageInstances = can('instances.manage')
  const [report, setReport] = useState<DiagnosticsReport | null>(null)
  const [selectedId, setSelectedId] = useState('')
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [linkPlugin, setLinkPlugin] = useState<ExternalResource | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const load = async (signal?: AbortSignal, quiet = false) => {
    if (quiet) setRefreshing(true)
    else setLoading(true)
    try {
      const data = await getDiagnostics('', signal)
      setReport(data)
      setError(null)
      setSelectedId((current) => current && data.instances.some((item) => item.instance.id === current)
        ? current
        : data.instances[0]?.instance.id || '')
    } catch (requestError) {
      if (requestError instanceof DOMException && requestError.name === 'AbortError') return
      setError(requestError instanceof Error ? requestError.message : '无法读取采集诊断')
    } finally {
      if (!signal?.aborted) {
        setLoading(false)
        setRefreshing(false)
      }
    }
  }

  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [refreshEpoch])

  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(null), 4600)
    return () => window.clearTimeout(timer)
  }, [notice])

  const diagnostic = report?.instances.find((item) => item.instance.id === selectedId) || null
  const cpampInstances = useMemo(
    () => report?.instances.map((item) => item.instance).filter((instance) => instance.kind === 'cpamp') || [],
    [report],
  )

  if (loading && !report) {
    return <div className="diagnostics-request-state"><LoaderCircle size={20} className="spin" /><span>正在建立实例能力矩阵</span></div>
  }
  if (error && !report) {
    return <div className="diagnostics-request-state error"><AlertTriangle size={20} /><strong>诊断数据加载失败</strong><span>{error}</span><button className="secondary-button" type="button" onClick={() => void load()}><RefreshCw size={15} />重试</button></div>
  }

  return (
    <div className="page-stack diagnostics-page">
      {notice ? <div className="toast" role="status">{notice}</div> : null}
      {report ? <DiagnosticSummary report={report} /> : null}

      <section className="diagnostics-toolbar panel">
        <label className="diagnostics-instance-filter">
          <span>诊断实例</span>
          <select value={selectedId} onChange={(event) => setSelectedId(event.target.value)}>
            {report?.instances.map((item) => <option key={item.instance.id} value={item.instance.id}>{item.instance.name} · {platformLabel(item.instance.kind)}</option>)}
          </select>
        </label>
        <span className="diagnostics-generated">生成于 {formatDateTime(report?.generatedAt)}</span>
        <button className="icon-button" type="button" title="刷新诊断" aria-label="刷新诊断" onClick={() => void load(undefined, true)} disabled={refreshing}>
          <RefreshCw size={16} className={refreshing ? 'spin' : undefined} />
        </button>
      </section>

      {diagnostic ? (
        <>
          <InstanceDiagnosticHeader diagnostic={diagnostic} />
          <StreamDiagnostics diagnostic={diagnostic} />
          {diagnostic.instance.kind === 'cliproxyapi' && diagnostic.cpaUsage ? <CPAUsagePanel diagnostic={diagnostic} /> : null}
          <CapabilityMatrix capabilities={diagnostic.capabilities} />
		{diagnostic.instance.kind === 'cliproxyapi' ? <PluginInventory diagnostic={diagnostic} onLink={canManageInstances ? setLinkPlugin : undefined} /> : null}
          <FindingList findings={diagnostic.findings} />
        </>
      ) : null}

      {linkPlugin && diagnostic ? (
        <CPAMPLinkDialog
          plugin={linkPlugin}
          cpaInstance={diagnostic.instance}
          cpampInstances={cpampInstances}
          onClose={() => setLinkPlugin(null)}
          onLinked={async (message) => {
            setLinkPlugin(null)
            setNotice(message)
            await load(undefined, true)
          }}
        />
      ) : null}
    </div>
  )
}

function DiagnosticSummary({ report }: { report: DiagnosticsReport }) {
  const items = [
    { label: '实例', value: report.summary.instances, tone: 'neutral' },
    { label: '严重问题', value: report.summary.criticalFindings, tone: report.summary.criticalFindings ? 'danger' : 'success' },
    { label: '警告', value: report.summary.warningFindings, tone: report.summary.warningFindings ? 'warning' : 'success' },
    { label: '不可用能力', value: report.summary.unsupportedCapabilities, tone: report.summary.unsupportedCapabilities ? 'warning' : 'success' },
    { label: 'CPA 插件', value: `${report.summary.cpampPlugins}/${report.summary.plugins}`, tone: report.summary.cpampPlugins ? 'active' : 'neutral' },
  ]
  return <section className="diagnostics-summary-band">{items.map((item) => <div key={item.label} className={`diagnostics-summary-item tone-${item.tone}`}><span>{item.label}</span><strong>{item.value}</strong></div>)}</section>
}

function InstanceDiagnosticHeader({ diagnostic }: { diagnostic: InstanceDiagnostic }) {
  const supported = diagnostic.capabilities.filter((capability) => capability.state === 'supported').length
  return (
    <section className="diagnostics-instance-band">
      <div className={`diagnostics-instance-mark status-${diagnostic.instance.status}`}><ServerCog size={20} /></div>
      <div><strong>{diagnostic.instance.name}</strong><span>{platformLabel(diagnostic.instance.kind)} · {diagnostic.instance.version || '版本未知'} · {diagnostic.instance.baseUrl}</span></div>
      <div className="diagnostics-instance-facts"><span><strong>{supported}</strong> 已支持</span><span><strong>{diagnostic.capabilities.length - supported}</strong> 未确认</span><span><strong>{diagnostic.findings.length}</strong> 诊断项</span></div>
    </section>
  )
}

function StreamDiagnostics({ diagnostic }: { diagnostic: InstanceDiagnostic }) {
  return (
    <section className="panel diagnostics-stream-panel">
      <div className="section-heading"><div><h2>采集流</h2><p>最近运行、写入结果与数据新鲜度</p></div><span className="section-count">{diagnostic.streams.length}</span></div>
      <div className="diagnostics-stream-grid">
        {diagnostic.streams.map((stream) => (
          <div className="diagnostics-stream-row" key={stream.stream}>
            <span className={`diagnostics-state-dot state-${stream.state}`} />
            <div><strong>{streamLabel(stream.stream)}</strong><small>{stream.latestRun ? runExplanation(stream.latestRun.status, stream.latestRun.rowsWritten) : '尚无采集运行'}</small></div>
            <span className={`diagnostics-chip state-${stream.state}`}>{streamStateLabel(stream.state)}</span>
            <span>{stream.latestRun ? `${stream.latestRun.durationMs || 0} ms` : '—'}</span>
            <span>{stream.latestRun ? `${stream.latestRun.rowsWritten} 行` : '—'}</span>
            <span>{formatRelative(stream.lastSuccessAt)}</span>
          </div>
        ))}
      </div>
    </section>
  )
}

function CPAUsagePanel({ diagnostic }: { diagnostic: InstanceDiagnostic }) {
  const usage = diagnostic.cpaUsage!
  return (
    <section className={`panel cpa-usage-diagnostic state-${usage.state}`}>
      <div className="section-heading"><div><h2>CLIProxyAPI 用量 0 行专项诊断</h2><p>{usage.summary}</p></div><Stethoscope size={19} /></div>
      <div className="diagnostic-check-grid">
        {usage.checks.map((check) => (
          <div className="diagnostic-check" key={check.id}>
            <span className={`check-icon state-${check.state}`}>{check.state === 'pass' ? <Check size={14} /> : check.state === 'fail' ? <X size={14} /> : <CircleHelp size={14} />}</span>
            <span><strong>{check.label}</strong><small>{check.detail}</small></span>
          </div>
        ))}
      </div>
    </section>
  )
}

function CapabilityMatrix({ capabilities }: { capabilities: InstanceCapability[] }) {
  return (
    <section className="panel capability-panel">
      <div className="section-heading"><div><h2>实例能力矩阵</h2><p>只读端点实测与写能力推导证据</p></div><span className="section-count">{capabilities.length}</span></div>
      {capabilities.length ? (
        <div className="capability-table-wrap">
          <table className="capability-table">
            <thead><tr><th>能力</th><th>访问</th><th>端点</th><th>最低版本</th><th>状态</th><th>依据</th></tr></thead>
            <tbody>{capabilities.map((capability) => (
              <tr key={capability.id}>
                <td><strong>{capability.label}</strong><small>{capability.id}</small></td>
                <td><span className="capability-method">{capability.method || '—'}</span>{accessLabel(capability.access)}</td>
                <td><code>{capability.endpoint || '连接器基础探测'}</code></td>
                <td>{capability.minimumVersion || '—'}</td>
                <td><CapabilityState capability={capability} /></td>
                <td><span className="capability-reason">{capability.reason || capability.evidence || '尚无证据'}</span></td>
              </tr>
            ))}</tbody>
          </table>
        </div>
      ) : <div className="diagnostics-empty"><CircleHelp size={20} /><strong>尚无详细能力记录</strong><span>对实例执行一次连接探测后会生成矩阵</span></div>}
    </section>
  )
}

function CapabilityState({ capability }: { capability: InstanceCapability }) {
  return <span className={`capability-state state-${capability.state}`}>{capabilityStateLabel(capability.state)}</span>
}

function PluginInventory({ diagnostic, onLink }: { diagnostic: InstanceDiagnostic; onLink?: (plugin: ExternalResource) => void }) {
  const linked = diagnostic.managementLinks?.[0]
  return (
    <section className="panel plugin-panel">
      <div className="section-heading"><div><h2>CLIProxyAPI 插件</h2><p>{linked ? `已由 ${linked.sourceInstanceName} 管理` : '安全元数据与 CPAMP 识别结果'}</p></div><span className="section-count">{diagnostic.plugins.length}</span></div>
      {diagnostic.plugins.length ? <div className="plugin-list">{diagnostic.plugins.map((plugin) => {
        const cpamp = plugin.attributes.recognizedCPAMP === true
        return (
          <div className="plugin-row" key={plugin.id}>
            <span className={`plugin-icon ${cpamp ? 'cpamp' : ''}`}><PlugZap size={17} /></span>
            <span className="plugin-copy"><strong>{plugin.displayName}</strong><small>{String(plugin.attributes.version || '版本未知')} · {String(plugin.attributes.author || plugin.externalId)}</small></span>
            <span className={`capability-state state-${plugin.status === 'active' ? 'supported' : 'unknown'}`}>{plugin.status === 'active' ? '已启用' : '未启用'}</span>
            {cpamp ? <span className="cpamp-badge">CPAMP</span> : null}
            {plugin.attributes.repository ? <a className="icon-button" href={String(plugin.attributes.repository)} target="_blank" rel="noreferrer" title="打开插件仓库" aria-label="打开插件仓库"><ExternalLink size={14} /></a> : null}
			{cpamp && onLink ? <button className="secondary-button" type="button" onClick={() => onLink(plugin)}><Link2 size={15} />{linked ? '检查关联' : '创建或关联'}</button> : null}
          </div>
        )
      })}</div> : <div className="diagnostics-empty"><PlugZap size={20} /><strong>没有插件记录</strong><span>能力矩阵会说明插件端点是否受支持</span></div>}
    </section>
  )
}

function FindingList({ findings }: { findings: DiagnosticFinding[] }) {
  return (
    <section className="panel finding-panel">
      <div className="section-heading"><div><h2>诊断结论</h2><p>采集器可以直接解释的异常与空结果</p></div><span className="section-count">{findings.length}</span></div>
      {findings.length ? <div className="finding-list">{findings.map((finding, index) => (
        <div className={`finding-row severity-${finding.severity}`} key={`${finding.code}-${finding.stream || ''}-${index}`}>
          <span className="finding-icon">{finding.severity === 'critical' ? <ShieldAlert size={17} /> : <AlertTriangle size={17} />}</span>
          <span><strong>{finding.title}</strong><small>{finding.detail}</small>{finding.recommendation ? <em>{finding.recommendation}</em> : null}</span>
          {finding.stream ? <span className="diagnostics-chip">{streamLabel(finding.stream)}</span> : null}
        </div>
      ))}</div> : <div className="diagnostics-empty"><Check size={20} /><strong>没有待处理诊断项</strong><span>当前采集流、能力和字段检查均正常</span></div>}
    </section>
  )
}

function CPAMPLinkDialog({ plugin, cpaInstance, cpampInstances, onClose, onLinked }: {
  plugin: ExternalResource
  cpaInstance: Instance
  cpampInstances: Instance[]
  onClose: () => void
  onLinked: (message: string) => Promise<void>
}) {
  const [mode, setMode] = useState<'create' | 'link'>(cpampInstances.length ? 'link' : 'create')
  const [instanceId, setInstanceId] = useState(cpampInstances[0]?.id || '')
  const [name, setName] = useState(`${plugin.displayName} CPAMP`)
  const [baseUrl, setBaseUrl] = useState(cpaInstance.baseUrl)
  const [adminKey, setAdminKey] = useState('')
  const [verifyTls, setVerifyTls] = useState(true)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const submit = async () => {
    const input: CPAMPLinkRequest = mode === 'link'
      ? { mode, instanceId }
      : { mode, name, baseUrl, adminKey, verifyTls, timeoutMs: 10000, collectionIntervalSeconds: 300 }
    setSubmitting(true)
    setError(null)
    try {
      const result = await linkCPAMPPlugin(plugin.id, input)
      setAdminKey('')
      await onLinked(result.created ? `已创建 ${result.cpampInstance.name} 并建立父子关系` : `已关联 ${result.cpampInstance.name}`)
    } catch (requestError) {
      setError(requestError instanceof Error ? requestError.message : 'CPAMP 关联失败')
    } finally {
      setSubmitting(false)
    }
  }
  const valid = mode === 'link' ? Boolean(instanceId) : Boolean(name.trim() && baseUrl.trim() && adminKey.trim())
  return (
    <div className="dialog-backdrop" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget && !submitting) onClose() }}>
      <div className="dialog cpamp-link-dialog" role="dialog" aria-modal="true" aria-labelledby="cpamp-link-title">
        <div className="dialog-header"><div><h2 id="cpamp-link-title">{plugin.displayName}</h2><p>CLIProxyAPI 插件与 CPA Manager Plus 实例</p></div><button className="icon-button" type="button" title="关闭" aria-label="关闭" onClick={onClose} disabled={submitting}><X size={16} /></button></div>
        <div className="cpamp-link-form">
          <div className="cpamp-mode-control" role="group" aria-label="关联方式">
            <button type="button" className={mode === 'link' ? 'active' : ''} onClick={() => setMode('link')} disabled={!cpampInstances.length || submitting}>关联已有</button>
            <button type="button" className={mode === 'create' ? 'active' : ''} onClick={() => setMode('create')} disabled={submitting}>创建实例</button>
          </div>
          {mode === 'link' ? (
            <label className="form-field"><span>CPA Manager Plus 实例</span><select value={instanceId} onChange={(event) => setInstanceId(event.target.value)} disabled={submitting}>{cpampInstances.map((instance) => <option value={instance.id} key={instance.id}>{instance.name} · {instance.baseUrl}</option>)}</select></label>
          ) : (
            <div className="form-grid">
              <label className="form-field"><span>实例名称</span><input value={name} onChange={(event) => setName(event.target.value)} disabled={submitting} /></label>
              <label className="form-field"><span>CPAMP 地址</span><input type="url" value={baseUrl} onChange={(event) => setBaseUrl(event.target.value)} disabled={submitting} /></label>
              <label className="form-field cpamp-key-field"><span>CPAMP 管理密钥</span><input type="password" autoComplete="new-password" value={adminKey} onChange={(event) => setAdminKey(event.target.value)} disabled={submitting} /></label>
              <label className="check-field"><input type="checkbox" checked={verifyTls} onChange={(event) => setVerifyTls(event.target.checked)} disabled={submitting} /><span><strong>验证 TLS 证书</strong><small>仅在自签名证书环境关闭</small></span></label>
            </div>
          )}
          {error ? <div className="form-error"><AlertTriangle size={15} /><span>{error}</span></div> : null}
          <div className="dialog-actions"><button className="secondary-button" type="button" onClick={onClose} disabled={submitting}>取消</button><button className="primary-button" type="button" onClick={() => void submit()} disabled={!valid || submitting}>{submitting ? <LoaderCircle size={15} className="spin" /> : <Link2 size={15} />}{mode === 'create' ? '创建并关联' : '建立关联'}</button></div>
        </div>
      </div>
    </div>
  )
}

function runExplanation(status: string, rows: number) {
  if (status === 'not_modified') return '304 Not Modified，沿用上次快照'
  if (status === 'failed') return '采集失败，没有更新本地数据'
  if (rows === 0) return '请求成功，当前结果写入 0 行'
  return `请求成功并写入 ${rows} 行`
}

function streamLabel(stream: string) {
  return ({ health: '健康', resources: '资源', usage: '用量', requests: '请求' } as Record<string, string>)[stream] || stream
}

function streamStateLabel(state: string) {
  return ({ fresh: '新鲜', stale: '陈旧', retrying: '重试中', never: '未采集', disabled: '已停用', running: '运行中' } as Record<string, string>)[state] || state
}

function capabilityStateLabel(state: string) {
  return ({ supported: '支持', missing: '无端点', denied: '无权限', blocked: '版本阻止', unknown: '待确认' } as Record<string, string>)[state] || state
}

function accessLabel(access: string) {
  return ({ read: '读取', write: '写入', read_write: '读写', execute: '执行' } as Record<string, string>)[access] || access
}

function platformLabel(kind: string) {
  return ({ cliproxyapi: 'CLIProxyAPI', cpamp: 'CPAMP', newapi: 'NewAPI', sub2api: 'Sub2API' } as Record<string, string>)[kind] || kind
}
