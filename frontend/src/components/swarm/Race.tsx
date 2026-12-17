import { usePageEffect } from '../../page-activity'
import { useRegisteredAgents } from '../../agent-registry'
import { agentLaunch } from '../../agent-command'
import { agentName, useAgentKinds } from '../../agent-kind'
// 竞赛（设计 docs/design/web/07-worktree.md §3 W5/W6）：
// W5 创建弹窗 = 一个 prompt 分发给 N 个选手，提交一次调 POST /races（后端逐选手编排）。
// W6 对比台 = 全屏浮层，横排选手 lane + 下半屏 diff；「选为赢家」走 crown 状态机。
import { useEffect, useMemo, useRef, useState } from 'react'
import { App as AntApp, AutoComplete, Button, Checkbox, Drawer, Dropdown, Empty, Input, Modal, Select, Spin, Tooltip } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { usePreferences } from '../../preferences'
import { pollWhileVisible } from '../../visible-poll'
import { useSessionOverview } from '../../session-overview'
import { recentDirs } from '../sessions/DirPicker'
import DiffView from '../files/DiffView'
import { CloseIcon, MinusIcon, PlusIcon, StarIcon, TrashIcon } from '../../icons'
import { BranchIcon } from '../git/parts'
import { branchNames } from '../git/local-branches'
import './race.css'

export type RaceContestant = {
  // session 会话名(= 会话 id)：打开终端的 handle；label 展示名 `<竞赛>-<字母>`
  session: string; label?: string; agent: string; branch: string; path: string
  status: string; error?: string
}
export type Race = {
  id: string; name: string; dir: string; base: string; prompt: string
  createdAt: string; status: string; winner?: string; contestants: RaceContestant[]
}

type LaneFile = { path: string; adds: number; dels: number }
type Lane = {
  ct: RaceContestant
  wt: any | null       // /git/worktrees 里的实况行
  diff: any | null     // /git/worktree/diff 统计
  alive: boolean       // 会话还在
  running: boolean     // agent 进程仍在跑
}

const enc = encodeURIComponent
const MAX_CONTESTANTS = 5
const modalWidth = (phone: boolean) => phone ? '100%' : 'min(90vw, calc(var(--tap) * 13))'

function laneSlug(name: string): string {
  const s = name.trim().toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '')
  return s || 'task'
}

function laneFiles(diff: any): LaneFile[] {
  const m = new Map<string, LaneFile>()
  for (const part of [diff?.committed, diff?.workingTree]) {
    for (const f of part?.files || []) {
      const cur = m.get(f.path) || { path: f.path, adds: 0, dels: 0 }
      cur.adds += f.adds; cur.dels += f.dels
      m.set(f.path, cur)
    }
  }
  return Array.from(m.values())
}

// ── W5 竞赛创建弹窗 ──────────────────────────────────────
export function RaceCreateModal({ open, onClose, onDone }: {
  open: boolean; onClose: () => void; onDone: (race: Race) => void
}) {
  const [name, setName] = useState('')
  const [dir, setDir] = useState('')
  const [isGitRepo, setIsGitRepo] = useState(false)
  const [base, setBase] = useState('')
  const [branches, setBranches] = useState<string[]>([])
  const [defBranch, setDefBranch] = useState('')
  const [prompt, setPrompt] = useState('')
  const registered = useRegisteredAgents(open).filter(agent => agent.driverMode !== 'api' && agent.kind !== 'native' && agent.kind !== 'mcode')
  const [agents, setAgents] = useState<string[]>(['claude', 'codex'])
  const [creating, setCreating] = useState(false)
  const { message } = AntApp.useApp()
  const { t } = useI18n()
  const { phone } = useLayout()
  const [prefs] = usePreferences()
  useEffect(() => {
    if (open) { setName(''); setDir(''); setIsGitRepo(false); setBase(''); setBranches([]); setDefBranch(''); setPrompt(''); setAgents(['claude', 'codex']); setCreating(false) }
  }, [open])
  useEffect(() => {
    const d = dir.trim()
    if (!d) { setIsGitRepo(false); return }
    let cancelled = false
    api('GET', `/git/is-repo?path=${enc(d)}`).then((r) => { if (!cancelled) setIsGitRepo(!!r?.data?.repo) })
      .catch(() => { if (!cancelled) setIsGitRepo(false) })
    return () => { cancelled = true }
  }, [dir])
  useEffect(() => {
    if (!isGitRepo || !dir.trim()) return
    let cancelled = false
    api('GET', `/git/branches?dir=${enc(dir.trim())}`).then((r) => {
      if (cancelled) return
      const bs = branchNames(r?.data?.branches)
      const def: string = r?.data?.default || ''
      setBranches(bs); setDefBranch(def)
      setBase((prev) => (prev && bs.includes(prev) ? prev : def))
    }).catch(() => {})
    return () => { cancelled = true }
  }, [isGitRepo, dir])

  const ok = async () => {
    if (!name.trim()) return message.error(t('race.nameRequired'))
    if (!isGitRepo || !dir.trim()) return message.error(t('race.needRepo'))
    if (!prompt.trim()) return message.error(t('race.promptRequired'))
    try {
      setCreating(true)
      const res = await api('POST', '/races', {
        name: name.trim(), dir: dir.trim(), prompt: prompt.trim(),
        ...(base ? { base } : {}),
        contestants: agents.map((a) => ({
          agent: a,
          cmd: agentLaunch(a, prefs),
        })),
      })
      const race: Race = res.data
      const failed = (race.contestants || []).filter((c) => c.status === 'failed').length
      if (failed > 0) message.warning(t('race.someFailed', { count: failed }))
      else message.success(t('race.created'))
      onClose(); onDone(race)
    } catch (error: any) {
      message.error(t(error.apiError?.code === 'RACE_MCODE_UNAVAILABLE' ? 'race.mcodeUnavailable' : 'race.createFailed'))
    }
    finally { setCreating(false) }
  }

  const slug = laneSlug(name)
  const agentLabel = (kind: string) => kind === 'claude' ? t('race.agent.claude') : kind === 'codex' ? t('race.agent.codex') : agentName(kind)
  const agentClass = (kind: string) => kind === 'codex' ? 'race-agent-codex' : kind === 'claude' ? 'race-agent-claude' : ''
  return (
    <Modal rootClassName="race-modal" open={open} onCancel={onClose} onOk={ok} okText={t('race.start')} title={t('race.title')} destroyOnClose
      confirmLoading={creating} width={modalWidth(phone)}>
      <div className="race-form">
        <Input placeholder={t('race.namePlaceholder')} value={name} autoFocus onChange={(e) => setName(e.target.value)} />
        <AutoComplete value={dir} onChange={setDir}
          options={recentDirs().map((d) => ({ value: d }))}
          filterOption={(input, opt) => String(opt?.value).toLowerCase().includes(input.toLowerCase())}
          placeholder={t('race.repoPlaceholder')} />
        {!isGitRepo && dir.trim() && <p className="race-hint">{t('race.needRepo')}</p>}
        {isGitRepo && (
          <div className="race-base-row">
            <span className="race-field-label">{t('session.wt.base')}</span>
            <Select size="small" showSearch optionFilterProp="label"
              value={base || undefined} onChange={(v) => setBase(v)} placeholder={t('session.wt.basePlaceholder')}
              options={[
                ...(defBranch ? [{ value: defBranch, label: t('session.wt.defaultBranch', { name: defBranch }) }] : []),
                ...branches.filter((b) => b !== defBranch).map((b) => ({ value: b, label: b })),
              ]} />
          </div>
        )}
        <div>
          <div className="race-field-label">{t('race.contestants', { max: MAX_CONTESTANTS })}</div>
          <div className="race-contestants">
            {agents.map((a, i) => (
              <div className="race-contestant" key={`${a}-${i}`}>
                <button type="button" className="race-remove" aria-label={t('race.removeContestant', { name: agentLabel(a) })}
                  onClick={() => setAgents((xs) => xs.filter((_, j) => j !== i))}><CloseIcon size={14} /></button>
                <span className={`race-agent ${agentClass(a)}`}>{agentLabel(a)}</span>
                <span className="race-slug">{slug}-{String.fromCharCode(97 + i)}</span>
              </div>
            ))}
            {agents.length < MAX_CONTESTANTS && (
              <Dropdown trigger={['click']} menu={{
                items: registered.map(agent => ({ key: agent.kind, label: agent.displayName })),
                onClick: ({ key }) => setAgents((xs) => [...xs, key]),
              }}>
                <button type="button" className="race-add"><PlusIcon size={14} />{t('race.addContestant')}</button>
              </Dropdown>
            )}
          </div>
        </div>
        <Input.TextArea placeholder={t('race.promptPlaceholder')} value={prompt}
          onChange={(e) => setPrompt(e.target.value)} autoSize={{ minRows: 4, maxRows: 10 }} />
        {agents.length > 0 && <p className="race-hint">{t('race.estimate', { count: agents.length })}</p>}
      </div>
    </Modal>
  )
}

// ── W6 竞赛对比台 ────────────────────────────────────────
export function RaceComparePanel({ race, onClose, openTerm, onChanged }: {
  race: Race | null
  onClose: () => void
  openTerm: (n: string) => void
  onChanged: () => void
}) {
  const [lanes, setLanes] = useState<Lane[]>([])
  const [sel, setSel] = useState('')
  const [file, setFile] = useState('')
  const [fileDiff, setFileDiff] = useState('')
  const [fileLoading, setFileLoading] = useState(false)
  const [loadFailed, setLoadFailed] = useState(false)
  const [crowning, setCrowning] = useState<Lane | null>(null)
  const [strategy, setStrategy] = useState<'squash' | 'merge' | 'rebase'>('squash')
  const [cleanup, setCleanup] = useState(true)
  const [busy, setBusy] = useState(false)
  const { message, modal } = AntApp.useApp()
  const { t } = useI18n()
  const { phone } = useLayout()
  const overview = useSessionOverview(Boolean(race)), sessionKinds = useAgentKinds(Boolean(race))
  const latestSessions = useRef(overview); latestSessions.current = overview
  const raceRef = useRef(race)
  const laneRef = useRef('')
  const fileRef = useRef('')
  const pollRef = useRef<ReturnType<typeof pollWhileVisible> | null>(null)
  const fileRequest = useRef(0)
  raceRef.current = race
  const loadFileDiff = async (lanePath: string, path: string, signal?: AbortSignal) => {
    const request = ++fileRequest.current
    setFileLoading(true)
    try {
      const res = await api('GET', `/git/worktree/diff?path=${enc(lanePath)}&file=${enc(path)}`, undefined, signal ? { signal } : undefined)
      if (request === fileRequest.current && !signal?.aborted) setFileDiff(res?.data?.diff || '')
    } catch { if (request === fileRequest.current) setFileDiff('') }
    finally { if (request === fileRequest.current) setFileLoading(false) }
  }

  usePageEffect(() => {
    const r = raceRef.current
    if (!r) {
      fileRequest.current++
      setLanes([]); setSel(''); setFile(''); setFileDiff(''); setFileLoading(false); setLoadFailed(false)
      laneRef.current = ''; fileRef.current = ''
      return
    }
    const dir = r.dir
    const load = async (signal: AbortSignal) => {
      try {
        const currentRace = raceRef.current
        if (!currentRace) return
        const wtsR = await api('GET', `/git/worktrees?dir=${enc(dir)}`, undefined, { signal })
        if (signal.aborted) return
        if (!Array.isArray(wtsR?.data)) throw new Error('BAD_WORKTREE_RESPONSE')
        const wts: any[] = wtsR.data
        const sessions = latestSessions.current.failed ? [] : latestSessions.current.value
        const sessionByName = new Map(sessions.map(session => [session.name, session]))
        const next = await Promise.all(currentRace.contestants.map(async (ct): Promise<Lane> => {
          const wt = wts.find((w) => w.path === ct.path) || null
          let diff: any = null
          if (wt) {
            try { diff = (await api('GET', `/git/worktree/diff?path=${enc(ct.path)}`, undefined, { signal }))?.data || null } catch {}
          }
          const session = sessionByName.get(ct.session)
          return { ct, wt, diff, alive: Boolean(session), running: Boolean(session?.running) }
        }))
        if (signal.aborted) return
        setLanes(next)
        setLoadFailed(false)
        const prevLane = laneRef.current
        const nextLane = prevLane && next.some((l) => l.ct.session === prevLane)
          ? prevLane
          : (next.find((l) => l.diff)?.ct.session || next[0]?.ct.session || '')
        if (nextLane !== prevLane) { laneRef.current = nextLane; fileRef.current = ''; setSel(nextLane); setFile('') }
        const available = new Set(laneFiles(next.find((l) => l.ct.session === nextLane)?.diff).map((f) => f.path))
        const nextFile = fileRef.current && available.has(fileRef.current) ? fileRef.current : (available.values().next().value || '')
        if (nextFile !== fileRef.current) { fileRef.current = nextFile; setFile(nextFile) }
        if (nextFile) {
          const lane = next.find((l) => l.ct.session === nextLane)!
          await loadFileDiff(lane.ct.path, nextFile, signal)
        } else if (!signal.aborted) setFileDiff('')
      } catch (error) {
        if (signal.aborted) return
        setLoadFailed(true)
        throw error
      }
    }
    const poll = pollWhileVisible(load, 5000)
    pollRef.current = poll
    return () => { fileRequest.current++; poll.stop(); if (pollRef.current === poll) pollRef.current = null }
  }, [race?.id, race?.dir])

  const selLane = lanes.find((l) => l.ct.session === sel) || null
  const files = useMemo(() => laneFiles(selLane?.diff), [selLane?.diff])
  const selectFile = (path: string) => {
    fileRef.current = path; setFile(path); setFileDiff('')
    if (selLane) void loadFileDiff(selLane.ct.path, path)
  }
  const selectLane = (lane: Lane) => {
    fileRequest.current++
    laneRef.current = lane.ct.session; setSel(lane.ct.session); fileRef.current = ''; setFile(''); setFileDiff(''); setFileLoading(false)
    const first = laneFiles(lane.diff)[0]?.path || ''
    if (first) { fileRef.current = first; setFile(first); void loadFileDiff(lane.ct.path, first) }
  }
  const agentLabel = (kind: string) => kind === 'claude' ? t('race.agent.claude') : kind === 'codex' ? t('race.agent.codex') : agentName(kind)
  const agentClass = (kind: string) => kind === 'codex' ? 'race-agent-codex' : kind === 'claude' ? 'race-agent-claude' : ''
  const laneStatus = (l: Lane) => {
    if (l.ct.status === 'failed') return <span className="race-status failed">{t('race.status.failed')}</span>
    if (race?.winner === l.ct.session && race?.status === 'crowned') return <span className="race-status winner">{t('race.status.winner')}</span>
    if (!l.alive) return <span className="race-status gone">{t('race.status.gone')}</span>
    if (l.running) return <span className="race-status running">{t('race.status.running')}</span>
    return <span className="race-status idle">{t('race.status.idle')}</span>
  }

  const doCrown = async () => {
    const r = raceRef.current
    if (!r || !crowning) return
    try {
      setBusy(true)
      await api('POST', `/races/${enc(r.id)}/crown`, {
        winner: crowning.ct.session, strategy, cleanup,
        ...(crowning.wt?.head ? { expectedHead: crowning.wt.head } : {}),
      })
      message.success(t('race.crowned', { base: r.base || 'base' }))
      setCrowning(null); onChanged()
    } catch { message.error(t('race.crownFailed')) }
    finally { setBusy(false) }
  }

  const doCleanAll = () => {
    const r = raceRef.current
    if (!r) return
    modal.confirm({
      title: t('race.cleanAllTitle'),
      content: t('race.cleanAllDesc', { count: r.contestants.length }),
      okText: t('race.cleanAll'), okButtonProps: { danger: true },
      onOk: async () => {
        try {
          await api('POST', `/races/${enc(r.id)}/cleanup`)
          await api('DELETE', `/races/${enc(r.id)}`).catch(() => {})
          message.success(t('race.cleaned'))
          onClose(); onChanged()
        } catch { message.error(t('race.cleanupFailed')) }
      },
    })
  }

  const runningOthers = crowning ? lanes.filter((l) => l.ct.session !== crowning.ct.session && l.running).map((l) => l.ct.session) : []

  return (
    <Drawer rootClassName="race-drawer" open={!!race} onClose={onClose} placement="bottom" height="100%" destroyOnClose
      title={race && (
        <div className="race-head">
          <span className="race-badge">{t('race.badge')}</span>
          <b className="race-title">{race.name}</b>
          <span className="race-head-meta">{t('race.headMeta', { base: race.base || '?', count: race.contestants.length })}</span>
          <span className="race-head-prompt" title={race.prompt}>{race.prompt}</span>
          <span className="race-head-spacer" />
          <Button className="race-clean-btn" size="small" danger icon={<TrashIcon />} onClick={doCleanAll}>{t('race.cleanAll')}</Button>
        </div>
      )}>
      {race && <div className="race-panel">
        {loadFailed && <div className="race-load-error" role="alert">
          <span>{t('race.loadFailed')}</span>
          <button type="button" className="tt-act" onClick={() => void pollRef.current?.refresh()}>{t('race.retry')}</button>
        </div>}
        <div className="race-lanes">
          {lanes.map((l) => {
            const isSel = sel === l.ct.session
            const committed = l.diff?.committed
            const working = l.diff?.workingTree
            const adds = (committed?.adds || 0) + (working?.adds || 0)
            const dels = (committed?.dels || 0) + (working?.dels || 0)
            const laneFileCount = new Set([...(committed?.files || []), ...(working?.files || [])].map((f: any) => f.path)).size
            const dirtyCount = (l.wt?.dirty || 0) + (l.wt?.untracked || 0)
            const kind = sessionKinds[l.ct.session] || l.ct.agent
            return (
              <div className={`race-lane${isSel ? ' selected' : ''}`} key={l.ct.session}>
                <button type="button" className="race-lane-main" aria-pressed={isSel}
                  aria-label={t('race.selectLane', { name: l.ct.label || l.ct.session })}
                  onClick={() => selectLane(l)}>
                  <span className="race-lane-top">
                    <span className={`race-agent ${agentClass(kind)}`}>{agentLabel(kind)}</span>
                    <span className="race-lane-name">{l.ct.label || l.ct.session}</span>
                    <span className="race-lane-status">{laneStatus(l)}</span>
                  </span>
                  <span className="race-branch"><BranchIcon size={14} />{l.ct.branch}</span>
                </button>
                {l.ct.status === 'failed' ? (
                  l.ct.error && <details className="race-error">
                    <summary>{t('race.errorDetails')}</summary>
                    <pre>{l.ct.error}</pre>
                  </details>
                ) : (<>
                  <div className="race-lane-stats">
                    <span><b>{laneFileCount}</b><small>{t('race.stat.files')}</small></span>
                    <span aria-label={t('race.diffStats', { adds, dels })}>
                      <b><span className="race-diff-add">+{adds}</span><MinusIcon size={12} /><span className="race-diff-del">{dels}</span></b>
                      <small>{t('race.stat.lines')}</small>
                    </span>
                    <span><b>{l.wt?.committedAhead ?? 0}</b><small>{t('race.stat.commits')}</small></span>
                  </div>
                  <p className="race-lane-note">{dirtyCount > 0 ? t('race.uncommitted', { count: dirtyCount }) : t('race.clean')}</p>
                </>)}
                <div className="race-lane-acts">
                  {l.alive && <Button size="small" onClick={() => { openTerm(l.ct.session); onClose() }}>{t('race.enterSession')}</Button>}
                  {race.status !== 'crowned' && l.wt && !!race.base && (
                    <Tooltip title={l.running ? t('race.crownRunningTip') : ''}>
                      <Button size="small" icon={<StarIcon />} aria-label={t('race.crown')}
                        onClick={() => { setStrategy('squash'); setCleanup(true); setCrowning(l) }}>
                        {t('race.crown')}
                      </Button>
                    </Tooltip>
                  )}
                </div>
              </div>
            )
          })}
          {!lanes.length && <Empty className="race-empty" description={t('race.pickLane')} />}
        </div>

        <div className="race-diff">
          <div className="race-filebar" role="group" aria-label={t('race.diffFiles')}>
            {selLane && <span className="race-filelane">{selLane.ct.label || selLane.ct.session}</span>}
            <span className="race-filebar-spacer" />
            {files.map((f) => (
              <button type="button" key={f.path} className="race-filetab" aria-pressed={file === f.path}
                aria-label={t('race.selectFile', { name: f.path })}
                onClick={() => selectFile(f.path)}>
                {f.path.split('/').pop()}
              </button>
            ))}
          </div>
          <div className="race-diffbody">
            {fileLoading
              ? <Spin />
              : fileDiff.trim()
                ? <DiffView text={fileDiff} />
                : <Empty className="race-empty" description={selLane ? t('race.noDiff') : t('race.pickLane')} />}
          </div>
        </div>
      </div>}

      <Modal rootClassName="race-modal" open={!!crowning} onCancel={() => setCrowning(null)} onOk={doCrown} confirmLoading={busy}
        okText={t('race.crownOk')} title={crowning ? t('race.crownTitle', { name: crowning.ct.label || crowning.ct.session }) : ''} width={modalWidth(phone)} destroyOnClose>
        {crowning && (
          <div className="race-form">
            <div className="race-crown-desc">
              <span>{t('race.crownDesc', { branch: crowning.ct.branch, base: race?.base || '?' })}</span>
              <Select className="race-strategy" size="small" value={strategy} onChange={(v) => setStrategy(v)}
                options={(['squash', 'merge', 'rebase'] as const).map((v) => ({ value: v, label: t(`race.strategy.${v}`) }))} />
            </div>
            <Checkbox checked={cleanup} onChange={(e) => setCleanup(e.target.checked)}>
              {t('race.crownCleanup', { count: race?.contestants.filter((c) => c.session !== crowning.ct.session).length || 0 })}
            </Checkbox>
            {cleanup && runningOthers.length > 0 && (
              <p className="race-warn" role="alert">{t('race.crownRunningWarn', { names: runningOthers.join(', ') })}</p>
            )}
          </div>
        )}
      </Modal>
    </Drawer>
  )
}
