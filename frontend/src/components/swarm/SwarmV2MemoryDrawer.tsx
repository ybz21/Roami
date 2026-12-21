import { useEffect, useId, useMemo, useState } from 'react'
import { message } from 'antd'
import { useI18n } from '../../i18n'
import {
  CloseIcon,
  NotebookIcon,
  OpenInIcon,
  RefreshIcon,
  WarnIcon,
} from '../../icons'
import { FileView } from '../files/fileview/FileView'
import {
  compactSwarmV2Memory,
  type SwarmV2Member,
  type SwarmV2MemoryScope,
  type SwarmV2MemoryStatusItem,
  type SwarmV2Summary,
} from './swarm-v2-api'
import { toProjectRelativePath } from './swarm-v2-message-format'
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
  const [refreshing, setRefreshing] = useState(false)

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

  if (!open) return null

  const activeTarget = targets.find(item => item.key === selectedKey) || targets[0] || null
  const flaggedItems = statusItems.filter(item => item.overLimit || item.drifted)
  const activeStatus = activeTarget
    ? statusItems.find(item =>
        activeTarget.scope === 'team'
          ? item.scope === 'team'
          : item.scope === 'member' && item.memberSlug && item.memberSlug === activeTarget.memberSlug,
      ) || null
    : null

  const resolvedAbsPath = activeTarget && summary.projectDir
    ? joinProjectRelPath(summary.projectDir, activeTarget.relPath)
    : ''

  const handleRefresh = async () => {
    if (refreshing) return
    setRefreshing(true)
    try {
      await onRefreshStatus()
    } finally {
      setRefreshing(false)
    }
  }

  const handleCompact = async (scope: SwarmV2MemoryScope, memberSlug?: string, key = 'all') => {
    if (compactingKey) return
    setCompactingKey(key)
    try {
      await compactSwarmV2Memory(swarmId, scope, memberSlug)
      message.success(t('swarm.v2.memory.compactDone'))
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
      for (const item of flaggedItems) {
        await compactSwarmV2Memory(swarmId, item.scope, item.memberSlug)
      }
      message.success(t('swarm.v2.memory.compactDone'))
      await onRefreshStatus()
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.memory.compactFailed', { reason }))
    } finally {
      setCompactingKey(null)
    }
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
              aria-label={t('swarm.v2.memory.refresh')}
              disabled={refreshing}
              onClick={() => void handleRefresh()}
            >
              <RefreshIcon size={13} />
            </button>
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
              {t('swarm.v2.memory.driftSummary', { count: flaggedItems.length })}
            </span>
            <button
              type="button"
              className="tt-act"
              disabled={compactingKey !== null}
              onClick={() => void handleCompactAll()}
            >
              {t('swarm.v2.memory.compact')}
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
              {activeStatus && (activeStatus.overLimit || activeStatus.drifted) && (
                <button
                  type="button"
                  className="tt-act"
                  disabled={compactingKey !== null}
                  onClick={() => void handleCompact(activeTarget.scope, activeTarget.memberSlug, activeTarget.key)}
                >
                  {t('swarm.v2.memory.compact')}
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
            <FileView
              key={resolvedAbsPath}
              path={resolvedAbsPath}
              accent="var(--accent)"
              inline
              tabbed
              forcePreview
              onClose={onClose}
              onOpenPath={openNormalizedFile}
            />
          ) : (
            <p className="swarm-v2-empty">{t('swarm.v2.memory.unavailable')}</p>
          )}
        </div>
      </div>
    </div>
  )
}
