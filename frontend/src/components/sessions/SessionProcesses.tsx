import { usePageEffect } from '../../page-activity'
import { useRef, useState } from 'react'
import { App as AntApp, Drawer, Spin } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { pollWhileVisible } from '../../visible-poll'
import { useCurrentNodeId } from '../cluster/node-url'
import MobileSubPage from '../MobileSubPage'
import { humanBytes } from './session-memory'
import { refreshSessionLists } from './native-session-list'
import './session-processes.css'

export type SessionProcess = {
  pid: number; ppid: number; name: string; command: string; state: string
  rss: number; swap: number; start: string; protected: boolean; readOnly?: boolean
}

type ProcessUsage = {
  memoryBytes: number
  memoryEstimated?: boolean
  swapBytes?: number
  sampledAt: number
  cpu?: { id: string; microseconds: number }[]
}

type ProcessSnapshot = { processes: SessionProcess[]; usage?: ProcessUsage; partial?: boolean }

function sampledCPU(previous: ProcessUsage | undefined, current: ProcessUsage | undefined) {
  if (!previous?.cpu?.length || !current?.cpu?.length) return undefined
  const interval = (current.sampledAt - previous.sampledAt) * 1000
  if (interval <= 0) return undefined
  const counters = new Map(previous.cpu.map(counter => [counter.id, counter.microseconds]))
  let elapsed = 0, matched = 0
  for (const counter of current.cpu) {
    const prior = counters.get(counter.id)
    if (prior === undefined || counter.microseconds < prior) continue
    elapsed += counter.microseconds - prior
    matched++
  }
  return matched > 0 ? elapsed / interval : undefined
}

export function processTree(processes: SessionProcess[]) {
  const byParent = new Map<number, SessionProcess[]>(), ids = new Set(processes.map(p => p.pid))
  for (const p of processes) {
    const parent = ids.has(p.ppid) ? p.ppid : 0
    const siblings = byParent.get(parent)
    if (siblings) siblings.push(p)
    else byParent.set(parent, [p])
  }
  const rows: { process: SessionProcess; depth: number }[] = [], seen = new Set<number>()
  const visit = (p: SessionProcess, depth: number) => {
    if (seen.has(p.pid)) return
    seen.add(p.pid); rows.push({ process: p, depth })
    for (const child of (byParent.get(p.pid) || []).sort((a, b) => b.rss - a.rss)) visit(child, depth + 1)
  }
  for (const root of (byParent.get(0) || []).sort((a, b) => b.rss - a.rss)) visit(root, 0)
  for (const p of processes) visit(p, 0)
  return rows
}

export function SessionProcesses({ name, onClose }: { name: string; onClose: () => void }) {
  const { t, locale } = useI18n(), { phone } = useLayout(), { modal, message } = AntApp.useApp()
  const node = useCurrentNodeId()
  const [snapshot, setSnapshot] = useState<ProcessSnapshot>()
  const previousUsage = useRef<ProcessUsage | undefined>(undefined)
  const [cpu, setCPU] = useState<number | undefined>(undefined)
  const [loaded, setLoaded] = useState(false), [error, setError] = useState(false)
  const [busy, setBusy] = useState<number | null>(null)
  const confirmation = useRef<ReturnType<typeof modal.confirm> | null>(null)
  const refresh = useRef<() => Promise<unknown>>(async () => {})
  usePageEffect(() => {
    setSnapshot(undefined); setCPU(undefined); setLoaded(false); setError(false)
    previousUsage.current = undefined
    const poll = pollWhileVisible(async signal => {
      try {
        const result: ProcessSnapshot = await api('GET', `/sessions/${encodeURIComponent(name)}/processes`, undefined, { signal })
        if (!signal.aborted) {
          setCPU(sampledCPU(previousUsage.current, result.usage))
          previousUsage.current = result.usage
          setSnapshot(result); setLoaded(true); setError(false)
        }
      } catch (err) {
        if (!signal.aborted) { setError(true); setLoaded(true) }
        throw err
      }
    }, 5000)
    refresh.current = poll.refresh
    return () => { confirmation.current?.destroy(); poll.stop(); refresh.current = async () => {} }
  }, [name, node])
  const stop = (p: SessionProcess, force: boolean) => { confirmation.current = modal.confirm({
    title: t(force ? 'session.process.forceTitle' : 'session.process.stopTitle', { name: p.name, pid: String(p.pid) }),
    content: t(force ? 'session.process.forceHint' : 'session.process.stopHint'),
    okText: t(force ? 'session.process.force' : 'session.process.stop'), cancelText: t('common.cancel'), okButtonProps: { danger: true },
    onOk: async () => {
      setBusy(p.pid)
      try {
        await api('POST', `/sessions/${encodeURIComponent(name)}/processes/${p.pid}/stop`, { start: p.start, force })
        message.success(t('session.process.signalled'))
        await refresh.current(); refreshSessionLists()
      } catch (err: any) {
        message.error(t(err?.apiError?.code === 'SESSION_PROCESS_STALE' ? 'session.process.stale' : 'session.process.stopFailed'))
        await refresh.current()
      } finally { setBusy(null) }
    },
  }) }
  const processes = snapshot?.processes || []
  const usage = snapshot?.usage
  const bytes = (value: number | undefined) => value === undefined
    ? t('session.process.metricUnavailable')
    : value === 0 ? '0 B' : humanBytes(value)
  const cpuLabel = cpu !== undefined
    ? new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 }).format(cpu)
    : t(usage?.cpu?.length ? 'session.process.sampling' : 'session.process.metricUnavailable')
  const content = <div className="tt-session-processes">
    {usage && <dl className="tt-process-summary" aria-label={t('session.process.usage')}>
      <div><dt>{t('session.process.cpu')}</dt><dd>{cpuLabel}</dd></div>
      <div><dt>{t(usage.memoryEstimated ? 'session.process.memoryEstimate' : 'session.process.memoryTotal')}</dt><dd>{bytes(usage.memoryBytes)}</dd></div>
      <div><dt>{t('session.process.swapTotal')}</dt><dd>{bytes(usage.swapBytes)}</dd></div>
      <div><dt>{t('session.process.count')}</dt><dd>{new Intl.NumberFormat(locale).format(processes.length)}</dd></div>
    </dl>}
    {snapshot?.partial && <p className="tt-process-note">{t('session.process.activePaneOnly')}</p>}
    {error && <div role="alert" className="tt-process-error">{t('session.process.loadFailed')} <button type="button" className="tt-act" onClick={() => void refresh.current()}>{t('session.process.retry')}</button></div>}
    {!loaded ? <div className="tt-process-note"><Spin /></div> : !error && processes.length === 0 ? <p className="tt-process-note">{t('session.process.empty')}</p> : null}
    <div role="list" aria-label={t('session.process.title')}>
      {processTree(processes).map(({ process: p, depth }) => <div className="tt-process-row" role="listitem" key={`${p.pid}:${p.start}`} style={{ paddingInlineStart: `calc(var(--sp-4) + var(--sp-3) * ${Math.min(depth, 6)})` }}>
        <div className="tt-process-identity"><strong>{p.name}</strong><span>{t('session.process.pid', { pid: new Intl.NumberFormat(locale, { useGrouping: false }).format(p.pid), parent: String(p.ppid) })}</span></div>
        <div className="tt-process-memory"><span>{t('session.process.rss', { bytes: humanBytes(p.rss) })}</span>{p.swap > 0 && <span>{t('session.process.swap', { bytes: humanBytes(p.swap) })}</span>}</div>
        <div className="tt-process-actions">{p.protected ? <span>{t('session.process.protected')}</span> : p.readOnly ? null : <>
          <button type="button" className="tt-act danger" disabled={busy !== null || error} onClick={() => stop(p, false)}>{t('session.process.stop')}</button>
          <button type="button" className="tt-act danger" disabled={busy !== null || error} onClick={() => stop(p, true)}>{t('session.process.force')}</button>
        </>}</div>
        <details><summary>{t('session.process.details')}</summary><pre>{p.command || p.name}</pre><span>{t('session.process.state', { state: p.state })}</span></details>
      </div>)}
    </div>
  </div>
  return phone
    ? <MobileSubPage title={t('session.process.title')} layer="session" search={false} onBack={onClose}>{content}</MobileSubPage>
    : <Drawer open title={t('session.process.title')} onClose={onClose} width="min(100%, calc(var(--sp-5) * 40))" styles={{ body: { padding: 0, overflow: 'hidden', display: 'flex', flexDirection: 'column' } }}>{content}</Drawer>
}
