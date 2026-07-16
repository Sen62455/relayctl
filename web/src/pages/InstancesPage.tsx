import { useEffect, useState } from 'react'
import { Plus, ShieldCheck, Stethoscope, Unplug } from 'lucide-react'
import { Link } from 'react-router-dom'
import { deleteInstance, probeInstance } from '../api'
import { syncInstance } from '../api'
import { AddInstanceDialog } from '../components/AddInstanceDialog'
import { InstanceTable } from '../components/InstanceTable'
import { useAuth } from '../auth/AuthContext'
import type { Instance } from '../types'

interface InstancesPageProps {
  instances: Instance[]
  onChanged: () => Promise<unknown>
}

export function InstancesPage({ instances, onChanged }: InstancesPageProps) {
	const { can } = useAuth()
	const canManage = can('instances.manage')
  const [dialogOpen, setDialogOpen] = useState(false)
  const [busy, setBusy] = useState<{ id: string; action: 'probe' | 'sync' | 'delete' } | null>(null)
  const [notice, setNotice] = useState<string | null>(null)

  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(null), 4200)
    return () => window.clearTimeout(timer)
  }, [notice])

  const handleProbe = async (instance: Instance) => {
    setBusy({ id: instance.id, action: 'probe' })
    try {
      const result = await probeInstance(instance.id)
      setNotice(result.status === 'healthy' ? `${instance.name} 连接正常` : `${instance.name}：${result.message}`)
      await onChanged()
    } catch (error) {
      setNotice(error instanceof Error ? error.message : '连接测试失败')
    } finally {
      setBusy(null)
    }
  }

  const handleSync = async (instance: Instance) => {
    setBusy({ id: instance.id, action: 'sync' })
    try {
      const request = await syncInstance(instance.id)
      const labels = request.streams.map((stream) => ({ health: '健康', resources: '资源', usage: '用量', requests: '请求' })[stream] || stream)
      setNotice(`${instance.name} 已安排${labels.join('、')}采集`)
      await onChanged()
    } catch (error) {
      setNotice(error instanceof Error ? error.message : '同步失败')
    } finally {
      setBusy(null)
    }
  }

  const handleDelete = async (instance: Instance) => {
    if (!window.confirm(`确认删除“${instance.name}”？`)) return
    setBusy({ id: instance.id, action: 'delete' })
    try {
      await deleteInstance(instance.id)
      setNotice(`${instance.name} 已删除`)
      await onChanged()
    } catch (error) {
      setNotice(error instanceof Error ? error.message : '删除失败')
    } finally {
      setBusy(null)
    }
  }

  const handleCreated = async (message: string) => {
    setNotice(message)
    await onChanged()
  }

  return (
    <div className="page-stack">
      {notice ? <div className="toast" role="status">{notice}</div> : null}
      <section className="instance-summary-band">
        <div>
          <span className="summary-icon"><ShieldCheck size={20} /></span>
          <span><strong>{instances.filter((instance) => instance.status === 'healthy').length}</strong> 健康实例</span>
        </div>
        <div>
          <span className="summary-icon neutral"><Unplug size={20} /></span>
          <span><strong>{instances.filter((instance) => instance.status !== 'healthy').length}</strong> 需检查</span>
        </div>
        <Link className="secondary-button instance-diagnostics-link" to="/diagnostics">
          <Stethoscope size={16} />
          采集诊断
        </Link>
		{canManage ? <button className="primary-button page-add-button" type="button" onClick={() => setDialogOpen(true)}>
          <Plus size={17} />
          添加实例
		</button> : null}
      </section>

      <InstanceTable
        instances={instances}
        busy={busy}
        onSync={handleSync}
        onProbe={handleProbe}
        onDelete={handleDelete}
		readOnly={!canManage}
      />

		{canManage ? <AddInstanceDialog
        open={dialogOpen}
        onClose={() => setDialogOpen(false)}
        onCreated={(message) => void handleCreated(message)}
		/> : null}
    </div>
  )
}
