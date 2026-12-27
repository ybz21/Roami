import { useEffect, useId, useMemo, useState } from 'react'
import { Button, Input, Spin, message } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import {
  CloseIcon,
  NotebookIcon,
  OpenInIcon,
  WarnIcon,
} from '../../icons'
import {
  type SwarmV2Member,
  type SwarmV2MemoryScope,
  type SwarmV2MemoryStatusItem,
  type SwarmV2Summary,
} from './swarm-api'
import { toProjectRelativePath } from './swarm-v2-message-format'
import { compactFlaggedMemoryScopes } from './compact-flagged-memory-scopes'
import {
  joinProjectRelPath,
  normalizeAsciiSlug,
  resolveMemberGuideRelPath,
  resolveTeamMemoryRelPath,
} from './swarm-v2-paths'

type MemoryTarget = {
  key: string
  scope: SwarmV2MemoryScope
  memberSlug?: string
  label: string
  relPath: string
}

type Props = {
  open: boolean
  swarmId: string
  summary: SwarmV2Summary
  members: SwarmV2Member[]
  statusItems: SwarmV2MemoryStatusItem[]
  onRefreshStatus: () => Promise<void>
  onClose: () => void
  onOpenFile?: (path: string, projectDir: string) => void
}

export default function SwarmV2MemoryDrawer({
  open,
  swarmId,
  summary,
  members,
  statusItems,
  onRefreshStatus,
  onClose,
  onOpenFile,
}: Props) {
  const { t } = useI18n()
  const titleId = useId()
  const [selectedKey, setSelectedKey] = useState<string>('team')
  const [compactingKey, setCompactingKey] = useState<string | null>(null)
  const [memoryDoc, setMemoryDoc] = useState<{ content: string; sha256: string } | null>(null)
  const [draft, setDraft] = useState('')
  const [memoryLoading, setMemoryLoading] = useState(false)
  const [memorySaving, setMemorySaving] = useState(false)
  const [memoryFailed, setMemoryFailed] = useState(false)
  const [memoryRevision, setMemoryRevision] = useState(0)

  const targets = useMemo<MemoryTarget[]>(() => {
    const list: MemoryTarget[] = []
    const teamStatus = statusItems.find(item => item.scope === 'team')
    const teamRel = teamStatus?.path || resolveTeamMemoryRelPath(summary)
    if (teamRel) {
      list.push({
        key: 'team',
        scope: 'team',
        label: t('swarm.v2.memory.teamShared'),
        relPath: teamRel,
      })
    }
    for (const member of members) {
      const mSlug = normalizeAsciiSlug(member.slug || '')
        || (member.role === 'main' ? 'main' : normalizeAsciiSlug(member.name))
      const matchedStatus = statusItems.find(
        item => item.scope === 'member' && mSlug && item.memberSlug === mSlug,
      )
      const relPath = matchedStatus?.path || resolveMemberGuideRelPath(summary, member)
      list.push({
        key: `member:${member.id}`,
        scope: 'member',
        memberSlug: matchedStatus?.memberSlug || mSlug || undefined,
        label: member.name,
        relPath,
      })
    }
    return list
  }, [summary, members, statusItems, t])

  useEffect(() => {
    if (!open) return
    if (!targets.some(item => item.key === selectedKey)) {
      setSelectedKey(targets[0]?.key || 'team')
    }
  }, [open, targets, selectedKey])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        onClose()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [open, onClose])

  const activeTarget = targets.find(item => item.key === selectedKey) || targets[0] || null
  const overLimitItems = statusItems.filter(item => item.overLimit)
  const driftedOnlyItems = statusItems.filter(item => !item.overLimit && item.drifted)
  const flaggedItems = statusItems.filter(item => item.overLimit || item.drifted)
  const hasOverLimit = overLimitItems.length > 0
  const hasDriftedOnly = driftedOnlyItems.length > 0
  const alertSummaryKey = hasOverLimit && hasDriftedOnly
    ? 'swarm.v2.memory.driftSummary'
    : hasOverLimit
      ? 'swarm.v2.memory.overLimitSummary'
      : 'swarm.v2.memory.driftedOnlySummary'
  const alertActionKey = hasOverLimit ? 'swarm.v2.memory.compact' : 'swarm.v2.memory.sync'
  const activeStatus = activeTarget
    ? statusItems.find(item =>
        activeTarget.scope === 'team'
          ? item.scope === 'team'
          : item.scope === 'member' && item.memberSlug && item.memberSlug === activeTarget.memberSlug,
      ) || null
    : null
  const activeUsageLabel = activeStatus?.exists && activeStatus.limitBytes > 0
    ? `${(activeStatus.bytes / 1024).toFixed(1)} / ${Math.round(activeStatus.limitBytes / 1024)} KB`
    : ''

  const resolvedAbsPath = activeTarget && summary.projectDir
    ? joinProjectRelPath(summary.projectDir, activeTarget.relPath)
    : ''

  useEffect(() => {
    if (!open || !activeTarget) return
    let alive = true
    setMemoryLoading(true)
    setMemoryFailed(false)
    const query = new URLSearchParams({ scope: activeTarget.scope })
    if (activeTarget.memberSlug) query.set('member', activeTarget.memberSlug)
    void api('GET', `/v2/swarms/${encodeURIComponent(swarmId)}/memory?${query}`)
      .then(({ data }) => {
        if (!alive) return
        const next = { content: String(data?.content || ''), sha256: String(data?.sha256 || '') }
        setMemoryDoc(next); setDraft(next.content)
      })
      .catch(() => { if (alive) setMemoryFailed(true) })
      .finally(() => { if (alive) setMemoryLoading(false) })
    return () => { alive = false }
  }, [open, swarmId, activeTarget?.key, activeTarget?.memberSlug, activeTarget?.scope, memoryRevision])

  if (!open) return null

  const handleCompact = async (scope: SwarmV2MemoryScope, memberSlug?: string, key = 'all', isOverLimit = true) => {
    if (compactingKey) return
    setCompactingKey(key)
    try {
      await compactFlaggedMemoryScopes(swarmId, [{ scope, memberSlug }])
      message.success(t(isOverLimit ? 'swarm.v2.memory.compactDone' : 'swarm.v2.memory.syncDone'))
      await onRefreshStatus()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.memory.compactFailed', { reason }))
    } finally {
      setCompactingKey(null)
    }
  }

  const handleCompactAll = async () => {
    if (compactingKey || flaggedItems.length === 0) return
    setCompactingKey('all')
    try {
      await compactFlaggedMemoryScopes(swarmId, flaggedItems)
      message.success(t(hasOverLimit ? 'swarm.v2.memory.compactDone' : 'swarm.v2.memory.syncDone'))
      await onRefreshStatus()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.memory.compactFailed', { reason }))
    } finally {
      setCompactingKey(null)
    }
  }

  const saveMemory = async () => {
    if (!activeTarget || !memoryDoc?.sha256 || memorySaving || draft === memoryDoc.content) return
    setMemorySaving(true)
    try {
      const body: Record<string, string> = { scope: activeTarget.scope, content: draft, expectedSha256: memoryDoc.sha256 }
      if (activeTarget.memberSlug) body.member = activeTarget.memberSlug
      const { data } = await api('PUT', `/v2/swarms/${encodeURIComponent(swarmId)}/memory`, body)
      const next = { content: String(data?.content ?? draft), sha256: String(data?.sha256 || '') }
      setMemoryDoc(next); setDraft(next.content)
      await onRefreshStatus()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.memory.saveFailed', { reason }))
    } finally { setMemorySaving(false) }
  }

  const openNormalizedFile = (target: string) => {
    if (!onOpenFile) return
    const relative = toProjectRelativePath(target, summary.projectDir)
    if (relative) onOpenFile(relative, summary.projectDir)
  }

  return (
    <div
      className="swarm-v2-drawer-backdrop"
      onClick={event => {
        if (event.target === event.currentTarget) onClose()
      }}
    >
      <div
        className="swarm-v2-memory-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <div className="swarm-v2-settings-head">
          <div className="swarm-v2-settings-title" id={titleId}>
            <NotebookIcon size={15} />
            <span>{t('swarm.v2.memory.title')}</span>
          </div>
          <div className="swarm-v2-memory-head-acts">
            <button
              type="button"
              className="tt-act ico ghost"
              aria-label={t('swarm.v2.memory.close')}
              onClick={onClose}
            >
              <CloseIcon size={14} />
            </button>
          </div>
        </div>

        {flaggedItems.length > 0 && (
          <div className="swarm-v2-memory-alert" role="status">
            <WarnIcon size={14} />
            <span className="swarm-v2-memory-alert-text">
              {t(alertSummaryKey, { count: flaggedItems.length })}
            </span>
            <button
              type="button"
              className="tt-act"
              disabled={compactingKey !== null}
              onClick={() => void handleCompactAll()}
            >
              {t(alertActionKey)}
            </button>
          </div>
        )}

        <div className="swarm-v2-panel-bar">
          <div
            className="swarm-v2-filter-pills"
            role="tablist"
            aria-label={t('swarm.v2.memory.selectLabel')}
          >
            {targets.map(target => {
              const itemStatus = statusItems.find(item =>
                target.scope === 'team'
                  ? item.scope === 'team'
                  : item.scope === 'member' && item.memberSlug && item.memberSlug === target.memberSlug,
              )
              const hasWarn = Boolean(itemStatus && (itemStatus.overLimit || itemStatus.drifted))
              return (
                <button
                  key={target.key}
                  type="button"
                  role="tab"
                  className="swarm-v2-t-filter"
                  aria-selected={activeTarget?.key === target.key}
                  onClick={() => setSelectedKey(target.key)}
                >
                  <span>{target.label}</span>
                  {hasWarn && <span className="swarm-v2-memory-dot" aria-hidden="true" />}
                </button>
              )
            })}
          </div>
        </div>

        {activeTarget && (
          <div className="swarm-v2-memory-path-bar">
            <span className="swarm-v2-memory-path mono" title={activeTarget.relPath}>
              {activeTarget.relPath}
            </span>
            <div className="swarm-v2-memory-path-acts">
              {activeUsageLabel && (
                <span className="swarm-v2-memory-usage mono">{activeUsageLabel}</span>
              )}
              {activeStatus && (activeStatus.overLimit || activeStatus.drifted) && (
                <button
                  type="button"
                  className="tt-act"
                  disabled={compactingKey !== null}
                  onClick={() =>
                    void handleCompact(
                      activeTarget.scope,
                      activeTarget.memberSlug,
                      activeTarget.key,
                      activeStatus.overLimit,
                    )
                  }
                >
                  {t(activeStatus.overLimit ? 'swarm.v2.memory.compact' : 'swarm.v2.memory.sync')}
                </button>
              )}
              {onOpenFile && resolvedAbsPath && (
                <button
                  type="button"
                  className="tt-act ico ghost"
                  aria-label={t('swarm.v2.artifact.openInFiles')}
                  onClick={() => openNormalizedFile(activeTarget.relPath)}
                >
                  <OpenInIcon size={13} />
                </button>
              )}
            </div>
          </div>
        )}

        <div className="swarm-v2-memory-viewer">
          {resolvedAbsPath ? (
            <div className="swarm-v2-managed-memory">
              {memoryLoading ? <Spin /> : memoryFailed ? <div role="alert"><p>{t('swarm.managed.memoryUnavailable')}</p><Button onClick={() => setMemoryRevision(value => value + 1)}>{t('agent.retry')}</Button></div> : <>
                <Input.TextArea aria-label={t('swarm.v2.memory.title')} value={draft} onChange={event => setDraft(event.target.value)} rows={14} disabled={memorySaving} />
                <div className="swarm-v2-memory-path-acts"><Button disabled={memorySaving || !memoryDoc?.sha256 || draft === memoryDoc?.content} loading={memorySaving} onClick={() => void saveMemory()}>{t('swarm.managed.memorySave')}</Button></div>
              </>}
            </div>
          ) : (
            <p className="swarm-v2-empty">{t('swarm.v2.memory.unavailable')}</p>
          )}
        </div>
      </div>
    </div>
  )
}
