import { useCallback, useMemo, useRef, useState } from 'react'
import { Alert, App as AntApp, Progress, Spin, Tooltip } from 'antd'
import { api } from '../../api'
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  OpenInIcon,
  PauseIcon,
  PlayIcon,
  RefreshIcon,
  ShieldIcon,
  StopIcon,
  Swatch,
  TrashIcon,
} from '../../icons'
import { usePageEffect } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'

export type HistoryDot = {
  t: number
  cpu: number
  mem: number
  swap?: number
  gpu: number
  rx: number
  tx: number
}

export type Snapshot = {
  time: string
  host: {
    hostname: string
    os?: string
    kernel?: string
    arch?: string
    uptimeSec?: number
    load1: number
    load5: number
    load15: number
  }
  cpu: {
    model?: string
    cores: number
    usagePercent: number
    perCore?: number[]
    tempC?: number
  }
  memory: {
    total: number
    used: number
    available: number
    usagePercent: number
    swapTotal: number
    swapUsed: number
  }
  disks: {
    device: string
    mount: string
    fsType: string
    total: number
    used: number
    free: number
    usagePercent: number
  }[] | null
  gpus: {
    index: number
    name: string
    utilPercent: number
    memUsed: number
    memTotal: number
    tempC: number
    powerW: number
    powerLimitW: number
    fanPercent: number
    memUsagePercent: number
  }[] | null
  network: { rxBytesPerSec: number; txBytesPerSec: number }
  history: HistoryDot[] | null
}

export type BreakdownSnapshot = {
  time: string
  zram: {
    active: boolean
    diskSize: number
    origDataSize: number
    comprDataSize: number
    memUsedTotal: number
    ratio: number
    algorithm?: string
  }
  diskSwap: {
    total: number
    used: number
    usagePercent: number
    devices?: string[]
  }
  psi: {
    available: boolean
    cpuSomeAvg10: number
    cpuSomeAvg60: number
    memSomeAvg10: number
    memFullAvg10: number
  }
  summary: {
    category: string
    count: number
    cpuPercent: number
    rssBytes: number
    swapBytes: number
    totalBytes: number
  }[]
  sessions: {
    scope: string
    sessionHint?: string
    agent?: string
    pids: number[]
    mainPid: number
    cpuPercent: number
    rssBytes: number
    swapBytes: number
    memHighBytes?: number
    memLimitBytes?: number
    limitPercent?: number
    throttled?: boolean
    frozen?: boolean
    cmdline?: string
  }[]
  processes: {
    pid: number
    ppid: number
    startTime?: number
    name: string
    cmdline?: string
    category: string
    cpuPercent: number
    rssBytes: number
    swapBytes: number
    nice: number
    orphan?: boolean
    protected?: boolean
    protectReason?: string
    unhealthy?: boolean
    scope?: string
  }[]
  containers: {
    id: string
    name: string
    image?: string
    status: string
    unhealthy?: boolean
    cpuPercent: number
    memBytes: number
    swapBytes?: number
  }[]
  termHosts: {
    pid: number
    label: string
    cmdline?: string
    rssBytes: number
    swapBytes: number
    panes: number
    draining?: boolean
    orphan?: boolean
  }[]
  orphans: {
    count: number
    totalBytes: number
    items?: {
      pid: number
      name: string
      cmdline: string
      rssBytes: number
      swapBytes: number
      reason: string
    }[]
  }
}

type RosterSession = {
  name?: string
  id?: string
  label?: string
  agent?: string
  attached?: number
  last_activity?: string
  state?: string
  mem?: { cur?: number; limit?: number; paused?: boolean }
  pid?: number
  scope?: string
}

type RangeKey = '15m' | '1h' | '6h' | '24h' | '48h'
type GovTab = 'sessions' | 'procs' | 'patrol'
type SortKey = 'total' | 'rss' | 'swap' | 'cpu'
type AttribMetric = 'mem' | 'cpu'

const RANGES: RangeKey[] = ['15m', '1h', '6h', '24h', '48h']
const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
const TWO_GIB = 2 * 1024 * 1024 * 1024

const CAT_COLORS: Record<string, string> = {
  all: 'var(--text-dim)',
  agent: 'var(--accent)',
  chrome: 'var(--swarm)',
  docker: 'var(--hl-number)',
  term: 'var(--ok)',
  orphan: 'var(--warn)',
  other: 'var(--text-dimmer)',
}

function fmtBytes(n: number, perSec = false): string {
  let v = Math.max(0, n || 0)
  let u = 0
  while (v >= 1024 && u < UNITS.length - 1) {
    v /= 1024
    u++
  }
  return `${v >= 100 || u === 0 ? Math.round(v) : v.toFixed(1)} ${UNITS[u]}${perSec ? '/s' : ''}`
}

function usageColor(p: number): string {
  if (p >= 90) return 'var(--danger)'
  if (p >= 70) return 'var(--warn)'
  return 'var(--ok)'
}

function psiTone(avg10: number): string {
  if (avg10 >= 25) return 'danger'
  if (avg10 >= 10) return 'warn'
  return 'ok'
}

function parseLastActivitySec(raw?: string): number {
  if (!raw) return 0
  const trimmed = raw.trim()
  if (!trimmed) return 0
  if (/^\d+(\.\d+)?$/.test(trimmed)) {
    const n = Number(trimmed)
    return Number.isFinite(n) ? n : 0
  }
  const parsedMs = Date.parse(trimmed)
  return Number.isFinite(parsedMs) ? Math.floor(parsedMs / 1000) : 0
}

function formatAgo(tsSec: number, nowSec: number, nowLabel: string): string {
  const diffSec = Math.max(0, Math.round(nowSec - tsSec))
  if (diffSec < 30) return nowLabel
  const mins = Math.round(diffSec / 60)
  if (mins >= 60) return `-${(mins / 60).toFixed(1)}h`
  return `-${mins}m`
}

// Interactive SVG history chart with hover crosshair and readout (zero chart library).
function HistoryChart({
  points,
  primaryKey,
  secondaryKey,
  primaryColor,
  secondaryColor,
  primaryLabel,
  secondaryLabel,
  nowLabel,
}: {
  points: HistoryDot[]
  primaryKey: 'cpu' | 'mem'
  secondaryKey?: 'swap'
  primaryColor: string
  secondaryColor?: string
  primaryLabel: string
  secondaryLabel?: string
  nowLabel: string
}) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null)
  const W = 320
  const H = 54

  if (points.length < 2) {
    return <div className="hm-chart-box" />
  }

  const toCoords = (vals: number[]) =>
    vals.map((v, i) => {
      const x = (i / (vals.length - 1)) * W
      const y = H - (Math.min(100, Math.max(0, v)) / 100) * (H - 8) - 4
      return [x, y] as const
    })

  const pVals = points.map((p) => p[primaryKey] ?? 0)
  const pCoords = toCoords(pVals)
  const pLine = pCoords.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ')
  const pArea = `0,${H} ${pLine} ${W},${H}`

  const hasSecondary = Boolean(secondaryKey && points.some((p) => (p[secondaryKey] ?? 0) > 0))
  const sVals = hasSecondary && secondaryKey ? points.map((p) => p[secondaryKey] ?? 0) : null
  const sCoords = sVals ? toCoords(sVals) : null
  const sLine = sCoords ? sCoords.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ') : ''

  const onMove = (e: React.MouseEvent<HTMLDivElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    if (rect.width <= 0) return
    const ratio = Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width))
    setHoverIdx(Math.round(ratio * (points.length - 1)))
  }

  const focus = hoverIdx !== null && points[hoverIdx] ? points[hoverIdx] : null
  const focusPt = hoverIdx !== null && pCoords[hoverIdx] ? pCoords[hoverIdx] : null
  const latestT = points[points.length - 1]?.t ?? 0

  return (
    <div className="hm-chart-box" onMouseMove={onMove} onMouseLeave={() => setHoverIdx(null)}>
      <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" style={{ width: '100%', height: '100%', display: 'block' }}>
        <line x1="0" y1={H * 0.5} x2={W} y2={H * 0.5} stroke="var(--border-subtle)" strokeDasharray="2 3" strokeWidth="1" />
        <polygon points={pArea} fill={primaryColor} opacity={0.16} />
        <polyline points={pLine} fill="none" stroke={primaryColor} strokeWidth={1.7} />
        {hasSecondary && secondaryColor && (
          <polyline points={sLine} fill="none" stroke={secondaryColor} strokeWidth={1.3} strokeDasharray="4 3" opacity={0.9} />
        )}
        {focusPt && (
          <>
            <line x1={focusPt[0]} y1={0} x2={focusPt[0]} y2={H} stroke="var(--text-dim)" strokeWidth={1} strokeDasharray="2 2" />
            <circle cx={focusPt[0]} cy={focusPt[1]} r={3} fill={primaryColor} />
          </>
        )}
      </svg>
      {focus && (
        <div className="hm-chart-tip hm-mono">
          {formatAgo(focus.t, latestT, nowLabel)} · {primaryLabel} {Math.round(focus[primaryKey] ?? 0)}%
          {hasSecondary && secondaryKey && secondaryLabel ? ` · ${secondaryLabel} ${Math.round(focus[secondaryKey] ?? 0)}%` : ''}
        </div>
      )}
    </div>
  )
}

function MiniSparkline({ series, color, height = 24 }: { series: number[]; color: string; height?: number }) {
  const W = 300
  const H = 36
  if (series.length < 2) return <div style={{ height }} />
  const top = Math.max(...series, 1e-9) * 1.1
  const pts = series.map((v, i) => {
    const x = (i / (series.length - 1)) * W
    const y = H - (Math.min(v, top) / top) * (H - 4) - 2
    return `${x.toFixed(1)},${y.toFixed(1)}`
  })
  return (
    <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" style={{ width: '100%', height, display: 'block' }}>
      <polygon points={`0,${H} ${pts.join(' ')} ${W},${H}`} fill={color} opacity={0.14} />
      <polyline points={pts.join(' ')} fill="none" stroke={color} strokeWidth={1.5} />
    </svg>
  )
}

function SwapBar({
  label,
  used,
  total,
  t,
  onClear,
  clearDisabled,
  clearDisabledReason,
  job,
}: {
  label: string
  used: number
  total: number
  t: (k: string, vars?: Record<string, string | number>) => string
  onClear?: () => void
  clearDisabled?: boolean
  clearDisabledReason?: string
  job?: { state: string; startSwap: number; swapUsed: number } | null
}) {
  const pct = total > 0 ? Math.round((used / total) * 100) : 0
  const running = job?.state === 'running'
  const hintId = 'hm-swap-disabled-reason'
  return (
    <div className="hm-mem-subrow">
      <div className="hm-mem-subhead">
        <span>{label}</span>
        <span className="hm-mono" style={{ color: pct >= 70 ? usageColor(pct) : 'var(--text-bright)' }}>
          {fmtBytes(used)} / {fmtBytes(total)}
        </span>
        {running ? (
          <span className="hm-mono" style={{ color: 'var(--accent)' }}>
            {t('plugins.monitor.swapRunning', { left: fmtBytes(job?.swapUsed ?? used) })}
          </span>
        ) : (
          onClear &&
          used > 0 && (
            <button
              type="button"
              className="tt-act"
              disabled={clearDisabled}
              aria-describedby={clearDisabled && clearDisabledReason ? hintId : undefined}
              onClick={onClear}
            >
              {t('plugins.monitor.swapClear')}
            </button>
          )
        )}
      </div>
      <Progress percent={pct} showInfo={false} size="small" strokeColor={usageColor(pct)} />
      {clearDisabled && clearDisabledReason && (
        <div id={hintId} className="hm-card-sub">
          {clearDisabledReason}
        </div>
      )}
      {pct >= 90 && <div className="hm-swap-critical">{t('plugins.monitor.swapCritical')}</div>}
    </div>
  )
}

export default function HostMonitorPanel({
  pluginId,
  enabled,
  active = true,
  t,
  fetchSnapshot,
  onOpenSession,
}: {
  pluginId: string
  enabled: boolean
  active?: boolean
  t: (k: string, vars?: Record<string, string | number>) => string
  fetchSnapshot?: () => Promise<Snapshot>
  onOpenSession?: (sessionName: string) => void
}) {
  const { message, modal } = AntApp.useApp()
  const [snap, setSnap] = useState<Snapshot | null>(null)
  const [historyOverride, setHistoryOverride] = useState<HistoryDot[] | null>(null)
  const [breakdown, setBreakdown] = useState<BreakdownSnapshot | null>(null)
  const [roster, setRoster] = useState<RosterSession[]>([])
  const [error, setError] = useState('')
  const [intervalSec, setIntervalSec] = useState(3)
  const [range, setRange] = useState<RangeKey>('15m')
  const [attribMetric, setAttribMetric] = useState<AttribMetric>('mem')
  const [selectedCat, setSelectedCat] = useState<string>('all')
  const [govTab, setGovTab] = useState<GovTab>('sessions')
  const [sortBy, setSortBy] = useState<SortKey>('total')
  const [query, setQuery] = useState('')
  const [busyAction, setBusyAction] = useState<string>('')
  const [swapJob, setSwapJob] = useState<{ state: string; startSwap: number; swapUsed: number; err?: string } | null>(null)

  const rangeRef = useRef<RangeKey>(range)
  rangeRef.current = range

  const runPlugin = useCallback(
    async (command: string, args: Record<string, string> = {}, signal?: AbortSignal) => {
      const res = await api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, { command, args }, { signal })
      return res?.data ?? res
    },
    [pluginId],
  )

  const loadStats = useCallback(
    async (signal?: AbortSignal) => {
      try {
        // Keep 3s stats lightweight: always fetch default 15m fine window here;
        // longer windows (1h-48h) are fetched via low-frequency host-monitor.history.
        const data = fetchSnapshot
          ? await fetchSnapshot()
          : ((await runPlugin('host-monitor.stats', {}, signal)) as Snapshot)
        setSnap(data)
        if (rangeRef.current === '15m') {
          setHistoryOverride(null)
        }
        setError('')
      } catch (e: any) {
        if (signal?.aborted) return
        setError(e?.message || String(e))
      }
    },
    [fetchSnapshot, runPlugin],
  )

  const loadHistoryRange = useCallback(
    async (targetRange: RangeKey, signal?: AbortSignal) => {
      if (fetchSnapshot || targetRange === '15m') {
        setHistoryOverride(null)
        return
      }
      try {
        const res = await runPlugin('host-monitor.history', { range: targetRange }, signal)
        if (!signal?.aborted && Array.isArray(res?.points)) {
          setHistoryOverride(res.points)
        }
      } catch {
        // Non-fatal: keep previous series until next low-frequency refresh.
      }
    },
    [fetchSnapshot, runPlugin],
  )

  const loadBreakdown = useCallback(
    async (signal?: AbortSignal) => {
      if (fetchSnapshot) return
      try {
        const [bd, sessList] = await Promise.all([
          runPlugin('host-monitor.breakdown', {}, signal) as Promise<BreakdownSnapshot>,
          api('GET', '/sessions', undefined, { signal }).catch(() => null),
        ])
        if (signal?.aborted) return
        if (bd && typeof bd === 'object') setBreakdown(bd)
        const list = Array.isArray(sessList) ? sessList : Array.isArray(sessList?.data) ? sessList.data : []
        setRoster(list)
      } catch {
        // Breakdown is best-effort; never block main stats display.
      }
    },
    [fetchSnapshot, runPlugin],
  )

  // Fast stats poll (3s/5s/10s), automatically paused when tab is hidden or inactive.
  usePageEffect(() => {
    if (!enabled || !active) return
    const p = pollWhileVisible((signal) => loadStats(signal), intervalSec * 1000)
    return () => p.stop()
  }, [enabled, active, intervalSec, loadStats])

  // Low-frequency 60s history poll when viewing 1h-48h windows (keeps 3s stats lightweight).
  usePageEffect(() => {
    if (!enabled || !active || fetchSnapshot || range === '15m') return
    const p = pollWhileVisible((signal) => loadHistoryRange(range, signal), 60_000)
    return () => p.stop()
  }, [enabled, active, fetchSnapshot, range, loadHistoryRange])

  // Throttled 10s breakdown poll (local plugin mode only), paused when hidden or inactive.
  usePageEffect(() => {
    if (!enabled || !active || fetchSnapshot) return
    const p = pollWhileVisible((signal) => loadBreakdown(signal), 10_000)
    return () => p.stop()
  }, [enabled, active, fetchSnapshot, loadBreakdown])

  // Switch history range immediately.
  const handleRangeChange = (next: RangeKey) => {
    setRange(next)
    if (next === '15m') {
      setHistoryOverride(null)
    }
  }

  // Background swap-clear job polling (only while running).
  usePageEffect(() => {
    if (swapJob?.state !== 'running') return
    const p = pollWhileVisible(async (signal) => {
      const st = await runPlugin('host-monitor.swap-clear', { status: '1' }, signal)
      setSwapJob({
        state: st?.state || 'idle',
        startSwap: st?.startSwap || 0,
        swapUsed: st?.swapUsed || 0,
        err: st?.err,
      })
      if (st?.state === 'done') {
        message.success(t('plugins.monitor.swapCleared'))
        void loadStats()
        void loadBreakdown()
      } else if (st?.state === 'failed') {
        message.error(String(st?.err).includes('need-sudo') ? t('plugins.monitor.swapNeedSudo') : st?.err || '')
      }
    }, 2000)
    return () => p.stop()
  }, [swapJob?.state, runPlugin, loadStats, loadBreakdown, message, t])

  const clearSwap = async () => {
    let plan: any
    try {
      plan = await runPlugin('host-monitor.swap-clear', {})
    } catch (e: any) {
      message.error(e.message)
      return
    }
    if (!plan?.ok) {
      message.warning(
        t('plugins.monitor.swapRefuse.' + (plan?.reason || 'wont-fit'), {
          used: fmtBytes(plan?.swapUsed || 0),
          avail: fmtBytes(plan?.available || 0),
        }),
      )
      return
    }
    modal.confirm({
      title: t('plugins.monitor.swapConfirmTitle'),
      content: t('plugins.monitor.swapConfirmBody', {
        used: fmtBytes(plan.swapUsed),
        avail: fmtBytes(plan.available),
        left: fmtBytes(plan.headroom),
      }),
      okText: t('plugins.monitor.swapClear'),
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          const st = await runPlugin('host-monitor.swap-clear', { apply: '1' })
          setSwapJob({
            state: st?.state || 'running',
            startSwap: st?.startSwap || plan.swapUsed,
            swapUsed: st?.swapUsed || plan.swapUsed,
          })
        } catch (e: any) {
          message.error(String(e.message).includes('need-sudo') ? t('plugins.monitor.swapNeedSudo') : e.message)
        }
      },
    })
  }

  // Merge breakdown sessions with real /sessions roster metadata.
  // Primary match key is SessionHint (from /proc/<pid>/environ ROAMI_SESSION),
  // falling back to scope/pid if provided.
  const mergedSessions = useMemo(() => {
    const raw = breakdown?.sessions || []
    const byName = new Map<string, RosterSession>()
    const byPid = new Map<number, RosterSession>()
    const byScope = new Map<string, RosterSession>()
    for (const r of roster) {
      if (r.name) byName.set(r.name, r)
      if (r.id) byName.set(r.id, r)
      if (r.pid) byPid.set(r.pid, r)
      if (r.scope) byScope.set(r.scope, r)
    }
    const nowSec = Math.floor(Date.now() / 1000)
    return raw.map((s) => {
      let matched = s.sessionHint ? byName.get(s.sessionHint) : undefined
      if (!matched) matched = byScope.get(s.scope)
      if (!matched) {
        for (const pid of s.pids || []) {
          if (byPid.has(pid)) {
            matched = byPid.get(pid)
            break
          }
        }
      }
      const sessionId = matched?.name || matched?.id || s.sessionHint || ''
      const displayName = matched?.label || sessionId || s.scope.replace(/^roami-native-pane-/, '').replace(/\.scope$/, '')
      const agent = matched?.agent || s.agent || 'shell'
      const compactable = agent === 'claude' || agent === 'codex'
      const lastActSec = parseLastActivitySec(matched?.last_activity)
      const idleMin = lastActSec > 0 ? Math.max(0, Math.floor((nowSec - lastActSec) / 60)) : 0
      const memLimit = s.memLimitBytes || matched?.mem?.limit || 0
      const limitPercent =
        s.limitPercent || (memLimit > 0 ? Math.round((s.rssBytes / memLimit) * 100) : 0)
      return {
        ...s,
        sessionId,
        displayName,
        agent,
        rosterMatched: Boolean(matched),
        attached: matched?.attached,
        idleMin,
        limitPercent,
        compactable,
      }
    })
  }, [breakdown?.sessions, roster])

  // Session governance actions (reusing host APIs).
  const runSessionAction = async (sessionId: string, kind: 'reclaim' | 'compact' | 'pause' | 'resume', displayName: string) => {
    if (!sessionId) {
      message.warning(t('plugins.monitor.sessionNotMapped'))
      return
    }
    const key = `${kind}:${sessionId}`
    setBusyAction(key)
    try {
      await api('POST', `/sessions/${encodeURIComponent(sessionId)}/${kind}`)
      message.success(t(`plugins.monitor.actionDone.${kind}`, { name: displayName }))
      void loadBreakdown()
      void loadStats()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusyAction('')
    }
  }

  const handleBatchReclaim = async () => {
    // Only compress sessions explicitly matched in the live roster as detached (attached === 0),
    // non-frozen, and non-shell Agents. Unknown/unmatched sessions are skipped conservatively.
    const targets = mergedSessions.filter(
      (s) =>
        s.rosterMatched &&
        s.sessionId &&
        !s.frozen &&
        s.attached === 0 &&
        s.agent !== 'shell' &&
        s.rssBytes >= 200 * 1024 * 1024,
    )
    if (targets.length === 0) {
      message.info(t('plugins.monitor.batchReclaimEmpty'))
      return
    }
    setBusyAction('batch-reclaim')
    let okCount = 0
    try {
      for (const s of targets) {
        try {
          await api('POST', `/sessions/${encodeURIComponent(s.sessionId)}/reclaim`)
          okCount++
        } catch {
          // Continue with remaining sessions.
        }
      }
      if (okCount === 0) {
        message.error(t('plugins.monitor.batchReclaimFailed'))
      } else {
        message.success(t('plugins.monitor.batchReclaimDone', { count: okCount }))
      }
      void loadBreakdown()
      void loadStats()
    } finally {
      setBusyAction('')
    }
  }

  const handleProcessAction = (
    pid: number,
    name: string,
    action: 'renice' | 'terminate',
    totalBytes: number,
    startTime?: number,
  ) => {
    const exec = async () => {
      setBusyAction(`proc:${action}:${pid}`)
      try {
        const args: Record<string, string> = { pid: String(pid), action }
        if (startTime) args.startTime = String(startTime)
        await runPlugin('host-monitor.process-action', args)
        message.success(t(`plugins.monitor.procDone.${action}`, { name, pid }))
        void loadBreakdown()
      } catch (e: any) {
        message.error(e?.message || String(e))
      } finally {
        setBusyAction('')
      }
    }
    if (action === 'renice') {
      void exec()
      return
    }
    modal.confirm({
      title: t('plugins.monitor.confirmTerminateTitle', { name }),
      content: t('plugins.monitor.confirmTerminateBody', { pid, size: fmtBytes(totalBytes) }),
      okText: t('plugins.monitor.terminate'),
      okButtonProps: { danger: true },
      onOk: exec,
    })
  }

  const handleStopContainer = (name: string, memBytes: number) => {
    modal.confirm({
      title: t('plugins.monitor.confirmStopContainerTitle', { name }),
      content: t('plugins.monitor.confirmStopContainerBody', { name, size: fmtBytes(memBytes) }),
      okText: t('plugins.monitor.stopContainer'),
      okButtonProps: { danger: true },
      onOk: async () => {
        setBusyAction(`docker:${name}`)
        try {
          await runPlugin('host-monitor.container-stop', { name })
          message.success(t('plugins.monitor.containerStopped', { name }))
          void loadBreakdown()
        } catch (e: any) {
          message.error(e?.message || String(e))
        } finally {
          setBusyAction('')
        }
      },
    })
  }

  const handleCleanOrphans = async () => {
    setBusyAction('clean-orphans')
    try {
      const preview = await runPlugin('host-monitor.clean-orphans', {})
      if (!preview?.matched) {
        message.info(t('plugins.monitor.noOrphans'))
        setBusyAction('')
        return
      }
      const items: NonNullable<BreakdownSnapshot['orphans']['items']> = Array.isArray(preview.items) ? preview.items : []
      modal.confirm({
        title: t('plugins.monitor.confirmCleanOrphansTitle', { count: preview.matched }),
        content: (
          <div>
            <div>
              {t('plugins.monitor.confirmCleanOrphansBody', {
                count: preview.matched,
                size: fmtBytes(preview.totalBytes || 0),
              })}
            </div>
            {items.length > 0 && (
              <div className="hm-orphan-list hm-mono">
                {items.map((it) => (
                  <div key={it.pid} className="hm-orphan-row">
                    <span>
                      {t('plugins.monitor.pidSub', { pid: it.pid })} · {it.name}
                    </span>
                    <span>{fmtBytes((it.rssBytes || 0) + (it.swapBytes || 0))}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        ),
        okText: t('plugins.monitor.cleanOrphans'),
        okButtonProps: { danger: true },
        onCancel: () => setBusyAction(''),
        onOk: async () => {
          try {
            const res = await runPlugin('host-monitor.clean-orphans', { apply: '1' })
            message.success(
              t('plugins.monitor.orphansCleaned', {
                count: res?.terminated ?? 0,
                size: fmtBytes(res?.totalBytes || 0),
              }),
            )
            void loadBreakdown()
          } catch (e: any) {
            message.error(t('plugins.monitor.cleanOrphansFailed', { err: e?.message || String(e) }))
          } finally {
            setBusyAction('')
          }
        },
      })
    } catch (e: any) {
      message.error(e?.message || String(e))
      setBusyAction('')
    }
  }

  // Filtered & sorted rows for Sessions and Processes/Containers tabs.
  const filteredSessions = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = mergedSessions.filter((s) => {
      if (selectedCat !== 'all' && selectedCat !== 'agent') return false
      if (!q) return true
      return (
        s.displayName.toLowerCase().includes(q) ||
        s.agent.toLowerCase().includes(q) ||
        s.scope.toLowerCase().includes(q) ||
        s.sessionId.toLowerCase().includes(q)
      )
    })
    return [...list].sort((a, b) => {
      if (sortBy === 'rss') return b.rssBytes - a.rssBytes
      if (sortBy === 'swap') return b.swapBytes - a.swapBytes
      if (sortBy === 'cpu') return b.cpuPercent - a.cpuPercent
      return b.rssBytes + b.swapBytes - (a.rssBytes + a.swapBytes)
    })
  }, [mergedSessions, query, selectedCat, sortBy])

  const filteredProcsAndContainers = useMemo(() => {
    const q = query.trim().toLowerCase()
    type Row = {
      key: string
      kind: 'docker' | 'proc'
      name: string
      sub: string
      category: string
      cpuPercent: number
      rssBytes: number
      swapBytes: number
      pid?: number
      startTime?: number
      nice?: number
      protected?: boolean
      protectReason?: string
      unhealthy?: boolean
      orphan?: boolean
    }
    const rows: Row[] = []
    for (const c of breakdown?.containers || []) {
      rows.push({
        key: `docker:${c.name}`,
        kind: 'docker',
        name: c.name,
        sub: `${t('plugins.monitor.dockerSub', { status: c.status })}${c.image ? ` · ${c.image}` : ''}`,
        category: 'docker',
        cpuPercent: c.cpuPercent,
        rssBytes: c.memBytes,
        swapBytes: c.swapBytes || 0,
        unhealthy: c.unhealthy,
      })
    }
    for (const p of breakdown?.processes || []) {
      rows.push({
        key: `pid:${p.pid}`,
        kind: 'proc',
        name: p.name,
        sub: `${t('plugins.monitor.pidSub', { pid: p.pid })}${p.cmdline ? ` · ${p.cmdline}` : ''}`,
        category: p.category,
        cpuPercent: p.cpuPercent,
        rssBytes: p.rssBytes,
        swapBytes: p.swapBytes,
        pid: p.pid,
        startTime: p.startTime,
        nice: p.nice,
        protected: p.protected,
        protectReason: p.protectReason,
        unhealthy: p.unhealthy,
        orphan: p.orphan,
      })
    }
    const filtered = rows.filter((r) => {
      if (selectedCat !== 'all' && r.category !== selectedCat) return false
      if (!q) return true
      return r.name.toLowerCase().includes(q) || r.sub.toLowerCase().includes(q)
    })
    return filtered.sort((a, b) => {
      if (sortBy === 'rss') return b.rssBytes - a.rssBytes
      if (sortBy === 'swap') return b.swapBytes - a.swapBytes
      if (sortBy === 'cpu') return b.cpuPercent - a.cpuPercent
      return b.rssBytes + b.swapBytes - (a.rssBytes + a.swapBytes)
    })
  }, [breakdown?.containers, breakdown?.processes, query, selectedCat, sortBy])

  if (!enabled) return <Alert type="warning" showIcon message={t('plugins.monitor.enableHint')} />
  if (error && !snap) return <Alert type="error" showIcon message={t('plugins.monitor.loadFailed')} description={error} />
  if (!snap) {
    return (
      <div style={{ padding: 'var(--sp-5)', textAlign: 'center' }}>
        <Spin />
      </div>
    )
  }

  const { host, cpu, memory, disks, gpus, network } = snap
  const history = historyOverride ?? snap.history ?? []
  const uptime = host.uptimeSec
    ? t('plugins.monitor.uptimeDH', {
        d: Math.floor(host.uptimeSec / 86400),
        h: Math.floor((host.uptimeSec % 86400) / 3600),
      })
    : ''

  const cpuVals = history.map((h) => h.cpu)
  const cpuPeak = cpuVals.length ? Math.round(Math.max(...cpuVals)) : Math.round(cpu.usagePercent)
  const cpuAvg = cpuVals.length ? Math.round(cpuVals.reduce((a, b) => a + b, 0) / cpuVals.length) : Math.round(cpu.usagePercent)

  const memVals = history.map((h) => h.mem)
  const memPeak = memVals.length ? Math.round(Math.max(...memVals)) : Math.round(memory.usagePercent)

  const zram = breakdown?.zram
  const diskSwap = breakdown?.diskSwap
  const psi = breakdown?.psi
  const hasDiskSwapSplit = Boolean(zram?.active)
  const effectiveDiskSwapUsed = hasDiskSwapSplit ? (diskSwap?.used ?? 0) : memory.swapUsed
  const swapClearUnsafe = effectiveDiskSwapUsed > 0 && memory.available < effectiveDiskSwapUsed + TWO_GIB

  const summaryItems = breakdown?.summary || []
  const totalAttribMem = summaryItems.reduce((acc, s) => acc + s.totalBytes, 0)
  const totalAttribCpu = summaryItems.reduce((acc, s) => acc + s.cpuPercent, 0)
  const throttledCount = mergedSessions.filter((s) => s.throttled).length

  const selectCategory = (cat: string) => {
    const next = selectedCat === cat ? 'all' : cat
    setSelectedCat(next)
    if (next === 'chrome' || next === 'docker' || next === 'orphan') {
      setGovTab('procs')
    } else if (next === 'agent') {
      setGovTab('sessions')
    }
  }

  const hasSideCardContent = Boolean((gpus && gpus.length > 0) || (disks && disks.length > 0) || history.length > 0 || network)

  return (
    <div className="hm-root">
      {/* Host meta bar + range & interval controls */}
      <div className="hm-meta-bar">
        <span className="hm-host-name">{host.hostname}</span>
        {host.os && <span className="hm-pill">{host.os}</span>}
        {host.kernel && (
          <span className="hm-pill hm-mono">
            {host.kernel}
            {host.arch ? ` · ${host.arch}` : ''}
          </span>
        )}
        {uptime && (
          <span className="hm-pill">
            {t('plugins.monitor.uptime')} {uptime}
          </span>
        )}
        <Tooltip title={t('plugins.monitor.loadTip')}>
          <span className="hm-pill hm-mono">
            {t('plugins.monitor.load')} {host.load1} / {host.load5} / {host.load15}
          </span>
        </Tooltip>
        {error && <span className="hm-pill danger">{t('plugins.monitor.pollFailed')}</span>}
        <div className="hm-meta-controls">
          {!fetchSnapshot && (
            <div className="hm-seg" role="group" aria-label={t('plugins.monitor.historyRange')}>
              {RANGES.map((r) => (
                <button
                  key={r}
                  type="button"
                  className={`hm-seg-btn${range === r ? ' active' : ''}`}
                  onClick={() => void handleRangeChange(r)}
                >
                  {r}
                </button>
              ))}
            </div>
          )}
          <div className="hm-seg" role="group" aria-label={t('plugins.monitor.refreshInterval')}>
            {[3, 5, 10].map((s) => (
              <button
                key={s}
                type="button"
                className={`hm-seg-btn${intervalSec === s ? ' active' : ''}`}
                onClick={() => setIntervalSec(s)}
              >
                {s}s
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* Row 1: Compact Overview Grid (no dead whitespace) */}
      <section className={`hm-overview-grid${hasSideCardContent ? '' : ' two-col'}`}>
        {/* CPU Card */}
        <div className="hm-card">
          <div className="hm-card-head">
            <div className="hm-card-title">
              <span>{t('plugins.monitor.cpu')}</span>
              <span className="hm-card-sub">
                {cpu.model ? `${cpu.model} · ` : ''}
                {t('plugins.monitor.cores', { n: cpu.cores })}
              </span>
            </div>
            <div className="hm-card-actions">
              {Boolean(cpu.tempC) && <span className="hm-pill hm-mono">{cpu.tempC}°C</span>}
              {psi?.available && (
                <Tooltip title={t('plugins.monitor.psiCpuTip')}>
                  <span className={`hm-pill hm-mono ${psiTone(psi.cpuSomeAvg10)}`}>
                    {t('plugins.monitor.psiBadge', { val: psi.cpuSomeAvg10 })}
                  </span>
                </Tooltip>
              )}
            </div>
          </div>

          <div className="hm-kpi-row">
            <span className="hm-kpi-num hm-mono" style={{ color: usageColor(cpu.usagePercent) }}>
              {Math.round(cpu.usagePercent)}%
            </span>
            <span className="hm-kpi-detail hm-mono">
              {t('plugins.monitor.peakAvg', { peak: cpuPeak, avg: cpuAvg })}
            </span>
          </div>

          {Boolean(cpu.perCore?.length) && (
            <div className="hm-cores">
              {cpu.perCore!.map((p, i) => (
                <Tooltip key={i} title={t('plugins.monitor.coreTip', { i, p })}>
                  <div
                    className="hm-core-bar"
                    style={{ height: `${Math.max(10, Math.min(100, p))}%`, background: usageColor(p) }}
                  />
                </Tooltip>
              ))}
            </div>
          )}

          <div className="hm-chart-wrap">
            <div className="hm-chart-meta">
              <span>
                {t('plugins.monitor.historyLabel')} ({range})
              </span>
              <span className="hm-mono">{t('plugins.monitor.peakAvg', { peak: cpuPeak, avg: cpuAvg })}</span>
            </div>
            <HistoryChart
              points={history}
              primaryKey="cpu"
              primaryColor="var(--accent)"
              primaryLabel={t('plugins.monitor.cpu')}
              nowLabel={t('plugins.monitor.now')}
            />
          </div>
        </div>

        {/* Memory + zram + Disk Swap Card */}
        <div className="hm-card">
          <div className="hm-card-head">
            <div className="hm-card-title">
              <span>{t('plugins.monitor.memoryAndSwap')}</span>
              {psi?.available && psi.memSomeAvg10 > 0 && (
                <Tooltip title={t('plugins.monitor.psiMemTip')}>
                  <span className={`hm-pill hm-mono ${psiTone(psi.memSomeAvg10)}`}>
                    {t('plugins.monitor.psiBadge', { val: psi.memSomeAvg10 })}
                  </span>
                </Tooltip>
              )}
            </div>
            {!fetchSnapshot && (
              <div className="hm-card-actions">
                <button
                  type="button"
                  className="tt-act hm-primary"
                  disabled={busyAction === 'batch-reclaim'}
                  onClick={() => void handleBatchReclaim()}
                >
                  <RefreshIcon size={12} />
                  <span>{t('plugins.monitor.compressIdle')}</span>
                </button>
              </div>
            )}
          </div>

          <div className="hm-kpi-row">
            <span className="hm-kpi-num hm-mono" style={{ color: usageColor(memory.usagePercent) }}>
              {Math.round(memory.usagePercent)}%
            </span>
            <span className="hm-kpi-detail hm-mono">
              {t('plugins.monitor.memUsedAvail', {
                used: fmtBytes(memory.used),
                total: fmtBytes(memory.total),
                avail: fmtBytes(memory.available),
              })}
            </span>
          </div>

          <div className="hm-bar-track">
            <div
              className="hm-bar-fill"
              style={{ width: `${Math.min(100, Math.round(memory.usagePercent))}%`, background: usageColor(memory.usagePercent) }}
            />
          </div>

          <div className="hm-chart-wrap">
            <div className="hm-chart-meta">
              <span className="hm-chart-legend">
                <span>
                  {t('plugins.monitor.historyLabel')} ({range})
                </span>
                <span style={{ color: 'var(--swarm)' }}>
                  <Swatch color="var(--swarm)" /> {t('plugins.monitor.ramShort')}
                </span>
                <span style={{ color: 'var(--warn)' }}>
                  <Swatch color="var(--warn)" /> {t('plugins.monitor.diskSwapShort')}
                </span>
              </span>
              <span className="hm-mono">
                {t('plugins.monitor.peakCur', { peak: memPeak, cur: Math.round(memory.usagePercent) })}
              </span>
            </div>
            <HistoryChart
              points={history}
              primaryKey="mem"
              secondaryKey="swap"
              primaryColor="var(--swarm)"
              secondaryColor="var(--warn)"
              primaryLabel={t('plugins.monitor.ramShort')}
              secondaryLabel={t('plugins.monitor.diskSwapShort')}
              nowLabel={t('plugins.monitor.now')}
            />
          </div>

          <div className="hm-mem-rows">
            {hasDiskSwapSplit && zram && (
              <div className="hm-mem-subrow">
                <div className="hm-mem-subhead">
                  <span>
                    {t('plugins.monitor.zramLabel', { alg: zram.algorithm || 'zram' })}
                  </span>
                  <span className="hm-zram-val hm-mono">
                    <span>{fmtBytes(zram.origDataSize)}</span>
                    <ArrowRight size={11} />
                    <span>{t('plugins.monitor.ramWithUnit', { val: fmtBytes(zram.memUsedTotal) })}</span>
                    {zram.ratio > 0 && <span>· {zram.ratio}x</span>}
                  </span>
                </div>
                <div className="hm-bar-track">
                  <div
                    className="hm-bar-fill"
                    style={{
                      width: `${zram.diskSize > 0 ? Math.min(100, Math.round((zram.origDataSize / zram.diskSize) * 100)) : 0}%`,
                      background: 'var(--accent)',
                    }}
                  />
                </div>
              </div>
            )}

            {hasDiskSwapSplit && diskSwap && diskSwap.total > 0 ? (
              <SwapBar
                label={t('plugins.monitor.diskSwapLabel', { dev: diskSwap.devices?.[0] || 'disk' })}
                used={diskSwap.used}
                total={diskSwap.total}
                t={t}
                onClear={fetchSnapshot ? undefined : clearSwap}
                clearDisabled={swapClearUnsafe}
                clearDisabledReason={t('plugins.monitor.swapHeadroomHint')}
                job={swapJob}
              />
            ) : (
              memory.swapTotal > 0 && (
                <SwapBar
                  label={t('plugins.monitor.swapUsedTotal', {
                    used: fmtBytes(memory.swapUsed),
                    total: fmtBytes(memory.swapTotal),
                  })}
                  used={memory.swapUsed}
                  total={memory.swapTotal}
                  t={t}
                  onClear={fetchSnapshot ? undefined : clearSwap}
                  clearDisabled={swapClearUnsafe}
                  clearDisabledReason={t('plugins.monitor.swapHeadroomHint')}
                  job={swapJob}
                />
              )
            )}
          </div>
        </div>

        {/* GPU + Network + Disk Compact Side Card */}
        {hasSideCardContent && (
          <div className="hm-card hm-card-side">
            <div className="hm-side-stack">
              {Boolean(gpus && gpus.length > 0) &&
                gpus!.map((g) => (
                  <div key={g.index} className="hm-mini-sec">
                    <div className="hm-card-head">
                      <span className="hm-card-title">
                        <span>{t('plugins.monitor.gpu')}</span>
                        <span className="hm-card-sub">{g.name}</span>
                      </span>
                      <span className="hm-mono hm-card-sub">
                        {Math.round(g.utilPercent)}% · {g.tempC}°C{g.powerLimitW > 0 ? ` · ${g.powerW}W` : ''}
                      </span>
                    </div>
                    <div className="hm-mem-subhead">
                      <span>{t('plugins.monitor.vram')}</span>
                      <span className="hm-mono">
                        {fmtBytes(g.memUsed)} / {fmtBytes(g.memTotal)}
                      </span>
                    </div>
                    <div className="hm-bar-track">
                      <div
                        className="hm-bar-fill"
                        style={{
                          width: `${Math.min(100, Math.round(g.memUsagePercent))}%`,
                          background: usageColor(g.memUsagePercent),
                        }}
                      />
                    </div>
                  </div>
                ))}

              <div className="hm-mini-sec">
                <div className="hm-card-head">
                  <span className="hm-card-title">{t('plugins.monitor.network')}</span>
                  <span className="hm-mono hm-card-sub" style={{ display: 'inline-flex', alignItems: 'center', gap: 'var(--sp-1)' }}>
                    <ArrowDown size={11} />
                    {fmtBytes(network.rxBytesPerSec, true)} · <ArrowUp size={11} />
                    {fmtBytes(network.txBytesPerSec, true)}
                  </span>
                </div>
                <MiniSparkline series={history.map((h) => h.rx)} color="var(--accent)" height={24} />
                <div className="hm-mem-subhead">
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 'var(--sp-1)' }}>
                    <Swatch color="var(--accent)" /> {t('plugins.monitor.rx')}
                  </span>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 'var(--sp-1)' }}>
                    <Swatch color="var(--warn)" /> {t('plugins.monitor.tx')}
                  </span>
                </div>
              </div>

              {Boolean(disks && disks.length > 0) && (
                <div className="hm-mini-sec">
                  <div className="hm-card-head">
                    <span className="hm-card-title">{t('plugins.monitor.disk')}</span>
                  </div>
                  {disks!.slice(0, 3).map((d) => (
                    <div key={d.device + d.mount} className="hm-disk-row">
                      <div className="hm-mem-subhead">
                        <span className="hm-mono" title={`${d.device} (${d.fsType})`}>
                          {d.mount}
                        </span>
                        <span className="hm-mono">
                          {fmtBytes(d.used)} / {fmtBytes(d.total)} · {Math.round(d.usagePercent)}%
                        </span>
                      </div>
                      <div className="hm-bar-track">
                        <div
                          className="hm-bar-fill"
                          style={{
                            width: `${Math.min(100, Math.round(d.usagePercent))}%`,
                            background: usageColor(d.usagePercent),
                          }}
                        />
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </section>

      {/* Row 2: Resource Attribution Bar (local plugin mode with breakdown) */}
      {!fetchSnapshot && breakdown && (
        <section className="hm-card">
          <div className="hm-card-head">
            <div className="hm-card-title">
              <span>{t('plugins.monitor.attributionTitle')}</span>
              <span className="hm-card-sub">
                {attribMetric === 'mem'
                  ? t('plugins.monitor.attributionMemHint', { total: fmtBytes(totalAttribMem) })
                  : t('plugins.monitor.attributionCpuHint', { total: totalAttribCpu.toFixed(1) })}
              </span>
            </div>
            <div className="hm-seg" role="group">
              <button
                type="button"
                className={`hm-seg-btn${attribMetric === 'mem' ? ' active' : ''}`}
                onClick={() => setAttribMetric('mem')}
              >
                {t('plugins.monitor.byMemory')}
              </button>
              <button
                type="button"
                className={`hm-seg-btn${attribMetric === 'cpu' ? ' active' : ''}`}
                onClick={() => setAttribMetric('cpu')}
              >
                {t('plugins.monitor.byCpu')}
              </button>
            </div>
          </div>

          <div className="hm-stacked-bar">
            {summaryItems.map((c) => {
              const val = attribMetric === 'mem' ? c.totalBytes : c.cpuPercent
              if (val <= 0) return null
              const total = attribMetric === 'mem' ? totalAttribMem : totalAttribCpu
              const pct = total > 0 ? ((val / total) * 100).toFixed(1) : '0'
              const dimmed = selectedCat !== 'all' && selectedCat !== c.category
              return (
                <button
                  key={c.category}
                  type="button"
                  className={`hm-stacked-seg${dimmed ? ' dimmed' : ''}`}
                  style={{ flex: val, background: CAT_COLORS[c.category] || 'var(--text-dimmer)' }}
                  aria-label={`${t('plugins.monitor.cat.' + c.category)} ${pct}%`}
                  title={`${t('plugins.monitor.cat.' + c.category)}: ${
                    attribMetric === 'mem' ? fmtBytes(c.totalBytes) : `${c.cpuPercent.toFixed(1)}%`
                  } (${pct}%)`}
                  onClick={() => selectCategory(c.category)}
                />
              )
            })}
          </div>

          <div className="hm-chip-row">
            <button
              type="button"
              className={`hm-cat-chip${selectedCat === 'all' ? ' active' : ''}`}
              onClick={() => setSelectedCat('all')}
            >
              <span className="hm-dot" style={{ background: CAT_COLORS.all }} />
              <span>{t('plugins.monitor.cat.all')}</span>
              <span className="hm-cat-val hm-mono">
                {attribMetric === 'mem' ? fmtBytes(totalAttribMem) : `${totalAttribCpu.toFixed(1)}%`}
              </span>
            </button>
            {summaryItems.map((c) => (
              <button
                key={c.category}
                type="button"
                className={`hm-cat-chip${selectedCat === c.category ? ' active' : ''}`}
                onClick={() => selectCategory(c.category)}
              >
                <span className="hm-dot" style={{ background: CAT_COLORS[c.category] || 'var(--text-dimmer)' }} />
                <span>{t('plugins.monitor.cat.' + c.category)}</span>
                <span className="hm-cat-val hm-mono">
                  {attribMetric === 'mem' ? fmtBytes(c.totalBytes) : `${c.cpuPercent.toFixed(1)}%`}
                </span>
              </button>
            ))}
          </div>
        </section>
      )}

      {/* Row 3: Actionable 3-View Governance Panel */}
      {!fetchSnapshot && breakdown && (
        <section className="hm-panel">
          <div className="hm-panel-toolbar">
            <div className="hm-tabs" role="tablist">
              <button
                type="button"
                role="tab"
                aria-selected={govTab === 'sessions'}
                className={`hm-tab-btn${govTab === 'sessions' ? ' active' : ''}`}
                onClick={() => setGovTab('sessions')}
              >
                {t('plugins.monitor.tabSessions', { n: mergedSessions.length })}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={govTab === 'procs'}
                className={`hm-tab-btn${govTab === 'procs' ? ' active' : ''}`}
                onClick={() => setGovTab('procs')}
              >
                {t('plugins.monitor.tabProcs', {
                  n: (breakdown.processes?.length || 0) + (breakdown.containers?.length || 0),
                })}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={govTab === 'patrol'}
                className={`hm-tab-btn${govTab === 'patrol' ? ' active' : ''}`}
                onClick={() => setGovTab('patrol')}
              >
                {t('plugins.monitor.tabPatrol')}
              </button>
            </div>

            {govTab !== 'patrol' && (
              <div className="hm-toolbar-controls">
                <input
                  className="hm-search"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder={t('plugins.monitor.searchPlaceholder')}
                  aria-label={t('plugins.monitor.searchPlaceholder')}
                />
                <div className="hm-seg" role="group">
                  {(['total', 'rss', 'swap', 'cpu'] as SortKey[]).map((sk) => (
                    <button
                      key={sk}
                      type="button"
                      className={`hm-seg-btn${sortBy === sk ? ' active' : ''}`}
                      onClick={() => setSortBy(sk)}
                    >
                      {t('plugins.monitor.sort.' + sk)}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>

          {/* Tab 1: Sessions */}
          {govTab === 'sessions' && (
            <div className="hm-table-wrap">
              <table className="hm-table">
                <thead>
                  <tr>
                    <th>{t('plugins.monitor.colSession')}</th>
                    <th>{t('plugins.monitor.colStatus')}</th>
                    <th className="hm-num">{t('plugins.monitor.colCpu')}</th>
                    <th className="hm-num">{t('plugins.monitor.colRam')}</th>
                    <th className="hm-num">{t('plugins.monitor.colSwap')}</th>
                    <th className="hm-num">{t('plugins.monitor.colSessionActions')}</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredSessions.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="hm-empty-cell">
                        {t('plugins.monitor.emptySessions')}
                      </td>
                    </tr>
                  ) : (
                    filteredSessions.map((s) => (
                      <tr key={s.scope}>
                        <td>
                          <div className="hm-item-title">
                            <span>{s.displayName}</span>
                            <span className="hm-pill hm-mono">{s.agent}</span>
                          </div>
                          <div className="hm-item-sub hm-mono">{s.sessionId || s.scope}</div>
                        </td>
                        <td>
                          {s.frozen ? (
                            <span className="hm-pill warn">{t('plugins.monitor.statusFrozen')}</span>
                          ) : s.throttled ? (
                            <span className="hm-pill warn">{t('plugins.monitor.statusThrottled')}</span>
                          ) : (s.attached ?? 0) > 0 ? (
                            <span className="hm-pill ok">{t('plugins.monitor.statusActive')}</span>
                          ) : s.idleMin >= 60 ? (
                            <span className="hm-pill">{t('plugins.monitor.idleHour', { h: Math.floor(s.idleMin / 60) })}</span>
                          ) : s.idleMin > 0 ? (
                            <span className="hm-pill">{t('plugins.monitor.idleMin', { m: s.idleMin })}</span>
                          ) : (
                            <span className="hm-pill">{t('plugins.monitor.statusBackground')}</span>
                          )}
                        </td>
                        <td className="hm-num hm-mono">{s.frozen ? '0.0%' : `${s.cpuPercent.toFixed(1)}%`}</td>
                        <td
                          className="hm-num hm-mono"
                          style={{ color: s.rssBytes >= 500 * 1024 * 1024 ? 'var(--warn)' : 'var(--text-bright)' }}
                        >
                          <div>{fmtBytes(s.rssBytes)}</div>
                          {s.limitPercent > 0 && (
                            <div className="hm-card-sub">{t('plugins.monitor.limitRatio', { pct: s.limitPercent })}</div>
                          )}
                        </td>
                        <td className="hm-num hm-mono" style={{ color: 'var(--text-dim)' }}>
                          {fmtBytes(s.swapBytes)}
                        </td>
                        <td>
                          <div className="hm-row-actions">
                            <button
                              type="button"
                              className="tt-act hm-primary"
                              disabled={!s.sessionId || s.rssBytes < 128 * 1024 * 1024 || busyAction === `reclaim:${s.sessionId}`}
                              onClick={() => void runSessionAction(s.sessionId, 'reclaim', s.displayName)}
                            >
                              {t('plugins.monitor.reclaim')}
                            </button>
                            {s.compactable && (
                              <button
                                type="button"
                                className="tt-act"
                                disabled={!s.sessionId || busyAction === `compact:${s.sessionId}`}
                                onClick={() => void runSessionAction(s.sessionId, 'compact', s.displayName)}
                              >
                                /compact
                              </button>
                            )}
                            <button
                              type="button"
                              className={`tt-act ${s.frozen ? 'ok' : 'hm-warn'}`}
                              disabled={!s.sessionId || busyAction === `${s.frozen ? 'resume' : 'pause'}:${s.sessionId}`}
                              onClick={() =>
                                void runSessionAction(s.sessionId, s.frozen ? 'resume' : 'pause', s.displayName)
                              }
                            >
                              {s.frozen ? <PlayIcon size={11} /> : <PauseIcon size={11} />}
                              <span>{s.frozen ? t('plugins.monitor.resume') : t('plugins.monitor.freeze')}</span>
                            </button>
                            {onOpenSession && s.sessionId && (
                              <button
                                type="button"
                                className="tt-act ico"
                                aria-label={t('plugins.monitor.openSession')}
                                title={t('plugins.monitor.openSession')}
                                onClick={() => onOpenSession(s.sessionId)}
                              >
                                <OpenInIcon size={12} />
                              </button>
                            )}
                          </div>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {/* Tab 2: Processes & Containers */}
          {govTab === 'procs' && (
            <div className="hm-table-wrap">
              <table className="hm-table">
                <thead>
                  <tr>
                    <th>{t('plugins.monitor.colProc')}</th>
                    <th>{t('plugins.monitor.colCategory')}</th>
                    <th className="hm-num">{t('plugins.monitor.colCpu')}</th>
                    <th className="hm-num">{t('plugins.monitor.colRam')}</th>
                    <th className="hm-num">{t('plugins.monitor.colSwap')}</th>
                    <th className="hm-num">{t('plugins.monitor.colProcActions')}</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredProcsAndContainers.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="hm-empty-cell">
                        {t('plugins.monitor.emptyProcs')}
                      </td>
                    </tr>
                  ) : (
                    filteredProcsAndContainers.map((row) => (
                      <tr key={row.key}>
                        <td>
                          <div className="hm-item-title">{row.name}</div>
                          <div className="hm-item-sub hm-mono" title={row.sub}>
                            {row.sub}
                          </div>
                        </td>
                        <td>
                          {row.unhealthy ? (
                            <span className="hm-pill danger">{t('plugins.monitor.statusUnhealthy')}</span>
                          ) : row.protected ? (
                            <span className="hm-pill ok">
                              <ShieldIcon size={11} />
                              <span>{t('plugins.monitor.statusProtected')}</span>
                            </span>
                          ) : row.orphan ? (
                            <span className="hm-pill warn">{t('plugins.monitor.cat.orphan')}</span>
                          ) : (row.nice ?? 0) >= 10 ? (
                            <span className="hm-pill accent">{t('plugins.monitor.niceBadge', { n: row.nice ?? 10 })}</span>
                          ) : (
                            <span className="hm-pill">{t('plugins.monitor.cat.' + row.category)}</span>
                          )}
                        </td>
                        <td className="hm-num hm-mono">{row.cpuPercent.toFixed(1)}%</td>
                        <td className="hm-num hm-mono">{fmtBytes(row.rssBytes)}</td>
                        <td className="hm-num hm-mono" style={{ color: 'var(--text-dim)' }}>
                          {fmtBytes(row.swapBytes)}
                        </td>
                        <td>
                          <div className="hm-row-actions">
                            {row.protected ? (
                              <span className="hm-card-sub">{t('plugins.monitor.protectedLock')}</span>
                            ) : row.kind === 'docker' ? (
                              <button
                                type="button"
                                className="tt-act danger"
                                disabled={busyAction === `docker:${row.name}`}
                                onClick={() => handleStopContainer(row.name, row.rssBytes + row.swapBytes)}
                              >
                                <StopIcon size={11} />
                                <span>{t('plugins.monitor.stopContainer')}</span>
                              </button>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  className="tt-act"
                                  disabled={(row.nice ?? 0) >= 10 || busyAction === `proc:renice:${row.pid}`}
                                  onClick={() =>
                                    row.pid &&
                                    handleProcessAction(
                                      row.pid,
                                      row.name,
                                      'renice',
                                      row.rssBytes + row.swapBytes,
                                      row.startTime,
                                    )
                                  }
                                >
                                  {t('plugins.monitor.renice')}
                                </button>
                                <button
                                  type="button"
                                  className="tt-act danger"
                                  disabled={busyAction === `proc:terminate:${row.pid}`}
                                  onClick={() =>
                                    row.pid &&
                                    handleProcessAction(
                                      row.pid,
                                      row.name,
                                      'terminate',
                                      row.rssBytes + row.swapBytes,
                                      row.startTime,
                                    )
                                  }
                                >
                                  {t('plugins.monitor.terminate')}
                                </button>
                              </>
                            )}
                          </div>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {/* Tab 3: Auto Patrol & Hosts */}
          {govTab === 'patrol' && (
            <div>
              <div className="hm-patrol-grid">
                <div className="hm-patrol-box">
                  <div className="hm-card-head">
                    <span className="hm-card-title">{t('plugins.monitor.patrolTitle')}</span>
                    <span className="hm-pill ok">{t('plugins.monitor.patrolRunning')}</span>
                  </div>
                  <div className="hm-card-sub">{t('plugins.monitor.patrolDesc')}</div>
                  <div className="hm-mono" style={{ fontSize: 'var(--fs-meta)', color: 'var(--text-bright)' }}>
                    {t('plugins.monitor.patrolSummary', {
                      sessions: mergedSessions.length,
                      throttled: throttledCount,
                    })}
                  </div>
                </div>

                <div className="hm-patrol-box">
                  <div className="hm-card-head">
                    <span className="hm-card-title">{t('plugins.monitor.orphansTitle')}</span>
                    <span className={`hm-pill ${(breakdown.orphans?.count || 0) > 0 ? 'warn' : 'ok'}`}>
                      {t('plugins.monitor.orphansBadge', {
                        count: breakdown.orphans?.count || 0,
                        size: fmtBytes(breakdown.orphans?.totalBytes || 0),
                      })}
                    </span>
                  </div>
                  <div className="hm-card-sub">{t('plugins.monitor.orphansDesc')}</div>
                  <div>
                    <button
                      type="button"
                      className="tt-act hm-warn"
                      disabled={(breakdown.orphans?.count || 0) === 0 || busyAction === 'clean-orphans'}
                      onClick={() => void handleCleanOrphans()}
                    >
                      <TrashIcon size={12} />
                      <span>{t('plugins.monitor.cleanOrphans')}</span>
                    </button>
                  </div>
                </div>

                <div className="hm-patrol-box">
                  <div className="hm-card-head">
                    <span className="hm-card-title">{t('plugins.monitor.retentionTitle')}</span>
                    <span className="hm-pill accent">{t('plugins.monitor.dailyCleanupBadge')}</span>
                  </div>
                  <div className="hm-card-sub hm-mono" style={{ lineHeight: 1.65 }}>
                    {t('plugins.monitor.retentionDetail')}
                  </div>
                </div>
              </div>

              {Boolean(breakdown.termHosts?.length) && (
                <div className="hm-host-list">
                  <div className="hm-card-sub" style={{ fontWeight: 600 }}>
                    {t('plugins.monitor.termHostsTitle')}
                  </div>
                  {breakdown.termHosts.map((h) => (
                    <div key={h.pid} className="hm-host-row">
                      <div>
                        <div className="hm-item-title">
                          <span>{h.label}</span>
                          {h.orphan ? (
                            <span className="hm-pill warn">{t('plugins.monitor.hostOrphan')}</span>
                          ) : h.draining ? (
                            <span className="hm-pill">{t('plugins.monitor.hostDraining')}</span>
                          ) : (
                            <span className="hm-pill ok">{t('plugins.monitor.hostActive')}</span>
                          )}
                        </div>
                        <div className="hm-item-sub hm-mono">
                          {t('plugins.monitor.pidSub', { pid: h.pid })}
                          {h.cmdline ? ` · ${h.cmdline}` : ''}
                        </div>
                      </div>
                      <div className="hm-mono" style={{ fontSize: 'var(--fs-sm)' }}>
                        {t('plugins.monitor.ramWithUnit', { val: fmtBytes(h.rssBytes) })} · {t('plugins.monitor.panesCount', { n: h.panes })}
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </section>
      )}
    </div>
  )
}
