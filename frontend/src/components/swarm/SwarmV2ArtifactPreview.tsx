import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Spin, message } from 'antd'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ArchiveIcon,
  ChevronRight,
  FileTextIcon,
  ImageIcon,
  InfoIcon,
  OpenInIcon,
  ReplyIcon,
} from '../../icons'
import BackButton from '../BackButton'
import { FileView } from '../files/fileview/FileView'
import Timestamp from '../Timestamp'
import {
  dedupeArtifactsByPath,
  isImageArtifactPath,
  partitionArtifactsByRecency,
  type ArtifactAcceptanceRecord,
} from './swarm-v2-acceptance'
import {
  archiveSwarmV2Artifact,
  listSwarmV2Artifacts,
  type SwarmV2Artifact,
  type SwarmV2Member,
} from './swarm-v2-api'
import {
  artifactBaseName,
  formatArtifactBytes,
  resolveSwarmArtifactPath,
  toProjectRelativePath,
} from './swarm-v2-message-format'

export type SwarmV2ArtifactFilter = 'deliverable' | 'all' | 'archived'

type Props = {
  swarmId?: string
  artifacts: SwarmV2Artifact[]
  selectedArtifactId: string | null
  onSelectArtifact: (artifact: SwarmV2Artifact | null) => void
  acceptanceById: Map<string, ArtifactAcceptanceRecord>
  memberById: Map<string, SwarmV2Member>
  projectDir: string
  onRequestChanges: (artifact: SwarmV2Artifact) => void
  onOpenFile?: (path: string, projectDir: string) => void
  onArchiveArtifact?: (artifact: SwarmV2Artifact, archived: boolean) => Promise<void>
  onFetchArchived?: () => Promise<SwarmV2Artifact[]>
  onArtifactsChanged?: () => Promise<void> | void
}

export default function SwarmV2ArtifactPreview({
  swarmId,
  artifacts,
  selectedArtifactId,
  onSelectArtifact,
  acceptanceById,
  memberById,
  projectDir,
  onRequestChanges,
  onOpenFile,
  onArchiveArtifact,
  onFetchArchived,
  onArtifactsChanged,
}: Props) {
  const { t } = useI18n()
  const [metaOpen, setMetaOpen] = useState(false)
  const [filter, setFilter] = useState<SwarmV2ArtifactFilter>('deliverable')
  const [archivedItems, setArchivedItems] = useState<SwarmV2Artifact[]>([])
  const [archivedLoaded, setArchivedLoaded] = useState(false)
  const [archivedLoading, setArchivedLoading] = useState(false)
  const [archivingIds, setArchivingIds] = useState<Set<string>>(() => new Set())
  const activeSwarmIdRef = useRef(swarmId)
  activeSwarmIdRef.current = swarmId
  const archivedReqSeqRef = useRef(0)

  useEffect(() => {
    archivedReqSeqRef.current += 1
    setFilter('deliverable')
    setArchivedItems([])
    setArchivedLoaded(false)
    setArchivedLoading(false)
    setArchivingIds(new Set())
  }, [swarmId])

  const loadArchived = useCallback(async () => {
    if (!onFetchArchived && !swarmId) return
    const reqSwarmId = swarmId
    const reqSeq = ++archivedReqSeqRef.current
    setArchivedLoading(true)
    try {
      const list = onFetchArchived
        ? await onFetchArchived()
        : await listSwarmV2Artifacts(reqSwarmId!, { archived: 'archived' })
      if (activeSwarmIdRef.current !== reqSwarmId || archivedReqSeqRef.current !== reqSeq) return
      setArchivedItems(list.filter(item => Boolean(item.archived)))
      setArchivedLoaded(true)
    } catch {
      // Keep existing archived items if fetch fails (e.g. older backend without archived query).
    } finally {
      if (activeSwarmIdRef.current === reqSwarmId && archivedReqSeqRef.current === reqSeq) {
        setArchivedLoading(false)
      }
    }
  }, [onFetchArchived, swarmId])

  const handleSelectFilter = (next: SwarmV2ArtifactFilter) => {
    setFilter(next)
    if (next === 'archived' && !archivedLoaded && (onFetchArchived || swarmId)) {
      void loadArchived()
    }
  }

  const canArchive = Boolean(onArchiveArtifact || swarmId)

  const handleToggleArchive = useCallback(async (artifact: SwarmV2Artifact) => {
    if (!canArchive || archivingIds.has(artifact.id)) return
    const reqSwarmId = swarmId
    const nextArchived = !artifact.archived
    setArchivingIds(prev => {
      const next = new Set(prev)
      next.add(artifact.id)
      return next
    })
    try {
      if (onArchiveArtifact) {
        await onArchiveArtifact(artifact, nextArchived)
      } else if (reqSwarmId) {
        await archiveSwarmV2Artifact(reqSwarmId, artifact.id, nextArchived)
      }
      if (activeSwarmIdRef.current !== reqSwarmId) return
      setArchivedItems(prev => {
        if (nextArchived) {
          const updated: SwarmV2Artifact = { ...artifact, archived: true }
          const idx = prev.findIndex(item => item.id === artifact.id)
          if (idx >= 0) {
            const copy = prev.slice()
            copy[idx] = updated
            return copy
          }
          return [updated, ...prev]
        }
        return prev.filter(item => item.id !== artifact.id)
      })
      if (onArtifactsChanged) {
        await onArtifactsChanged()
      }
      if (activeSwarmIdRef.current !== reqSwarmId) return
      if (filter === 'archived' && (onFetchArchived || reqSwarmId)) {
        void loadArchived()
      }
    } catch (cause) {
      if (activeSwarmIdRef.current !== reqSwarmId) return
      const reason = cause instanceof Error ? cause.message : String(cause)
      message.error(t('swarm.v2.artifact.archiveFailed', { reason }))
    } finally {
      if (activeSwarmIdRef.current === reqSwarmId) {
        setArchivingIds(prev => {
          if (!prev.has(artifact.id)) return prev
          const next = new Set(prev)
          next.delete(artifact.id)
          return next
        })
      }
    }
  }, [canArchive, archivingIds, onArchiveArtifact, swarmId, onArtifactsChanged, filter, onFetchArchived, loadArchived, t])

  const activeArtifact = useMemo(() => {
    if (!selectedArtifactId) return null
    return artifacts.find(item => item.id === selectedArtifactId)
      || archivedItems.find(item => item.id === selectedArtifactId)
      || null
  }, [artifacts, archivedItems, selectedArtifactId])

  useEffect(() => {
    setMetaOpen(false)
  }, [activeArtifact?.id])

  const filteredList = useMemo(() => {
    if (filter === 'archived') {
      const byId = new Map<string, SwarmV2Artifact>()
      for (const item of artifacts) {
        if (item.archived) byId.set(item.id, item)
      }
      for (const item of archivedItems) {
        if (item.archived) byId.set(item.id, item)
      }
      return Array.from(byId.values())
    }
    if (filter === 'all') {
      return artifacts.filter(item => !item.archived)
    }
    return artifacts.filter(item => !item.archived && item.kind !== 'evidence')
  }, [artifacts, archivedItems, filter])

  const dedupedList = useMemo(
    () => dedupeArtifactsByPath(filteredList, projectDir),
    [filteredList, projectDir],
  )

  const { today, earlier } = useMemo(
    () => partitionArtifactsByRecency(dedupedList),
    [dedupedList],
  )

  const renderRevisionAndEditor = (artifact: SwarmV2Artifact) => {
    const showRev = Boolean(artifact.revision && artifact.revision > 1)
    const showReviser = Boolean(
      artifact.updatedByMemberName && artifact.updatedByMemberName !== artifact.memberName,
    )
    if (!showRev && !showReviser) return null
    return (
      <>
        {showRev && (
          <span className="swarm-v2-art-rev">
            {t('swarm.v2.artifact.revision', { revision: artifact.revision! })}
          </span>
        )}
        {showReviser && (
          <span className="swarm-v2-art-reviser">
            {t('swarm.v2.artifact.revisedBy', { name: artifact.updatedByMemberName! })}
          </span>
        )}
      </>
    )
  }

  const renderArtifactRow = (artifact: SwarmV2Artifact) => {
    const verified = Boolean(acceptanceById.get(artifact.id)?.verified)
    const authorMember = artifact.memberId ? memberById.get(artifact.memberId) : null
    const logoKind = authorMember && isAgentKind(authorMember.executor) ? authorMember.executor : 'native'
    const isImg = isImageArtifactPath(artifact.path)
    const isArchived = Boolean(artifact.archived)
    const archiveLabel = isArchived
      ? t('swarm.v2.artifact.unarchive')
      : t('swarm.v2.artifact.archive')

    return (
      <div key={artifact.id} className={`swarm-v2-art-row-wrap${isArchived ? ' is-archived' : ''}`}>
        <button
          type="button"
          className="swarm-v2-art-row"
          aria-label={t('swarm.v2.artifact.open', { path: artifact.path })}
          onClick={() => onSelectArtifact(artifact)}
        >
          <span className={`swarm-v2-art-row-ic${isImg ? ' is-img' : ''}`} aria-hidden="true">
            {isImg ? <ImageIcon size={15} /> : <FileTextIcon size={15} />}
          </span>
          <span className="swarm-v2-art-row-body">
            <span className="swarm-v2-art-row-top">
              <span className="swarm-v2-art-row-title-wrap">
                <span className="swarm-v2-art-row-name">{artifactBaseName(artifact.path)}</span>
                {artifact.revision && artifact.revision > 1 && (
                  <span className="swarm-v2-art-rev">
                    {t('swarm.v2.artifact.revision', { revision: artifact.revision })}
                  </span>
                )}
                {artifact.kind === 'evidence' && (
                  <span className="swarm-v2-art-kind-tag">{t('swarm.v2.artifact.kindEvidence')}</span>
                )}
              </span>
              {verified && (
                <span className="swarm-v2-st-pill idle">
                  {t('swarm.v2.artifact.verified')}
                </span>
              )}
            </span>
            {artifact.summary && (
              <span className="swarm-v2-art-row-summary">{artifact.summary}</span>
            )}
            <span className="swarm-v2-art-row-meta">
              <span className="swarm-v2-art-row-author">
                {authorMember && (
                  <span className="tt-agentmark" aria-hidden="true">
                    <AgentLogo kind={logoKind} size={12} />
                  </span>
                )}
                <span>{artifact.memberName || t('swarm.v2.system')}</span>
              </span>
              {artifact.updatedByMemberName && artifact.updatedByMemberName !== artifact.memberName && (
                <>
                  <span>·</span>
                  <span className="swarm-v2-art-reviser">
                    {t('swarm.v2.artifact.revisedBy', { name: artifact.updatedByMemberName })}
                  </span>
                </>
              )}
              <span>·</span>
              <span>{formatArtifactBytes(artifact.bytes)}</span>
              <span>·</span>
              <Timestamp value={artifact.updatedMs || artifact.createdMs} />
            </span>
          </span>
          <span className="swarm-v2-art-row-chev" aria-hidden="true">
            <ChevronRight size={14} />
          </span>
        </button>
        {canArchive && (
          <button
            type="button"
            className="tt-act ico ghost swarm-v2-art-archive-btn"
            aria-label={archiveLabel}
            title={archiveLabel}
            disabled={archivingIds.has(artifact.id)}
            onClick={() => void handleToggleArchive(artifact)}
          >
            <ArchiveIcon size={13} />
          </button>
        )}
      </div>
    )
  }

  const filterOptions: { id: SwarmV2ArtifactFilter; label: string }[] = [
    { id: 'deliverable', label: t('swarm.v2.artifact.filterDeliverable') },
    { id: 'all', label: t('swarm.v2.artifact.filterAllActive') },
    { id: 'archived', label: t('swarm.v2.artifact.filterArchived') },
  ]

  // Default: List-first view (click any item to open detail preview!)
  if (!activeArtifact) {
    return (
      <div className="swarm-v2-artifact-tab">
        <div className="swarm-v2-panel-bar">
          <div
            className="swarm-v2-filter-pills"
            role="tablist"
            aria-label={t('swarm.v2.artifact.filterLabel')}
          >
            {filterOptions.map(opt => (
              <button
                key={opt.id}
                type="button"
                role="tab"
                className="swarm-v2-t-filter"
                aria-selected={filter === opt.id}
                onClick={() => handleSelectFilter(opt.id)}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>

        <div className="swarm-v2-art-list">
          {filter === 'archived' && archivedLoading && dedupedList.length === 0 ? (
            <div className="swarm-v2-empty"><Spin size="small" /></div>
          ) : dedupedList.length === 0 ? (
            <p className="swarm-v2-empty">
              {filter === 'archived'
                ? t('swarm.v2.artifact.emptyArchived')
                : t('swarm.v2.artifact.empty')}
            </p>
          ) : (
            <>
              {today.length > 0 && (
                <>
                  {earlier.length > 0 && (
                    <div className="swarm-v2-art-group-label">{t('swarm.v2.artifact.todayGroup')}</div>
                  )}
                  {today.map(renderArtifactRow)}
                </>
              )}
              {earlier.length > 0 && (
                <details className="swarm-v2-art-earlier">
                  <summary className="swarm-v2-art-earlier-summary">
                    <span className="swarm-v2-art-earlier-chev" aria-hidden="true">
                      <ChevronRight size={14} />
                    </span>
                    <span>{t('swarm.v2.artifact.earlierGroup', { count: earlier.length })}</span>
                  </summary>
                  {earlier.map(renderArtifactRow)}
                </details>
              )}
            </>
          )}
        </div>
      </div>
    )
  }

  // Detail Preview view: Back chevron at left of title bar immediately before filename + 85%+ shared FileView
  const resolvedPath = resolveSwarmArtifactPath(activeArtifact.path, projectDir)
  const acceptance = acceptanceById.get(activeArtifact.id)
  const verified = Boolean(acceptance?.verified)
  const isImg = isImageArtifactPath(activeArtifact.path)
  const isArchived = Boolean(activeArtifact.archived)
  const archiveLabel = isArchived
    ? t('swarm.v2.artifact.unarchive')
    : t('swarm.v2.artifact.archive')

  const openNormalizedFile = (target: string) => {
    if (!onOpenFile) return
    const relative = toProjectRelativePath(target, projectDir)
    if (relative) onOpenFile(relative, projectDir)
  }

  return (
    <div className="swarm-v2-artifact-preview">
      <div className="swarm-v2-artifact-bar">
        <div className="swarm-v2-art-detail-left">
          <BackButton
            label={t('swarm.v2.artifact.backToList')}
            onClick={() => onSelectArtifact(null)}
          />
          <span aria-hidden="true">{isImg ? <ImageIcon size={14} /> : <FileTextIcon size={14} />}</span>
          <span className="swarm-v2-art-detail-title" title={resolvedPath}>
            {artifactBaseName(activeArtifact.path)}
          </span>
          {activeArtifact.revision && activeArtifact.revision > 1 && (
            <span className="swarm-v2-art-rev">
              {t('swarm.v2.artifact.revision', { revision: activeArtifact.revision })}
            </span>
          )}
        </div>

        <div className="swarm-v2-artifact-acts">
          {verified && (
            <span className="swarm-v2-st-pill idle">{t('swarm.v2.artifact.verified')}</span>
          )}
          {canArchive && (
            <button
              type="button"
              className="tt-act"
              disabled={archivingIds.has(activeArtifact.id)}
              onClick={() => void handleToggleArchive(activeArtifact)}
            >
              <ArchiveIcon size={13} />
              <span>{archiveLabel}</span>
            </button>
          )}
          <button
            type="button"
            className="tt-act"
            onClick={() => onRequestChanges(activeArtifact)}
          >
            <ReplyIcon size={13} />
            <span>{t('swarm.v2.artifact.feedback')}</span>
          </button>
          {onOpenFile && (
            <button
              type="button"
              className="tt-act ico ghost"
              aria-label={t('swarm.v2.artifact.openInFiles')}
              onClick={() => openNormalizedFile(activeArtifact.path)}
            >
              <OpenInIcon size={13} />
            </button>
          )}
          <button
            type="button"
            className={`tt-act ico${metaOpen ? ' on' : ' ghost'}`}
            aria-label={t('swarm.v2.artifact.details')}
            aria-expanded={metaOpen}
            onClick={() => setMetaOpen(open => !open)}
          >
            <InfoIcon size={14} />
          </button>
        </div>
      </div>

      {metaOpen && (
        <dl className="swarm-v2-artifact-meta-drawer">
          <dt>{t('swarm.v2.artifact.metaPath')}</dt>
          <dd className="mono">{activeArtifact.path}</dd>
          <dt>{t('swarm.v2.artifact.metaAuthor')}</dt>
          <dd>
            {activeArtifact.memberName || t('swarm.v2.system')} · <Timestamp value={activeArtifact.createdMs} /> ({formatArtifactBytes(activeArtifact.bytes)})
            {renderRevisionAndEditor(activeArtifact) && (
              <span className="swarm-v2-art-meta-rev">{renderRevisionAndEditor(activeArtifact)}</span>
            )}
          </dd>
          {activeArtifact.taskId && (
            <>
              <dt>{t('swarm.v2.artifact.metaTask')}</dt>
              <dd className="mono">{activeArtifact.taskId}</dd>
            </>
          )}
          {activeArtifact.summary && (
            <>
              <dt>{t('swarm.v2.artifact.metaSummary')}</dt>
              <dd>{activeArtifact.summary}</dd>
            </>
          )}
          <dt>{t('swarm.v2.artifact.metaAcceptance')}</dt>
          <dd>
            {verified && acceptance?.confirmedBy ? (
              <span>
                {acceptance.confirmedMs ? <><Timestamp value={acceptance.confirmedMs} />{' '}</> : null}
                {t('swarm.v2.artifact.confirmedInChat', { who: acceptance.confirmedBy })}
              </span>
            ) : (
              t('swarm.v2.artifact.notConfirmedYet')
            )}
          </dd>
        </dl>
      )}

      <div className="swarm-v2-artifact-viewer">
        <FileView
          path={resolvedPath}
          accent="var(--accent)"
          inline
          tabbed
          forcePreview
          onClose={() => onSelectArtifact(null)}
          onOpenPath={openNormalizedFile}
        />
      </div>
    </div>
  )
}
