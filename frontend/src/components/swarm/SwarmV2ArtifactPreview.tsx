import { useEffect, useMemo, useState } from 'react'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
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
import type { SwarmV2Artifact, SwarmV2Member } from './swarm-v2-api'
import {
  artifactBaseName,
  formatArtifactBytes,
  resolveSwarmArtifactPath,
  toProjectRelativePath,
} from './swarm-v2-message-format'

type Props = {
  artifacts: SwarmV2Artifact[]
  selectedArtifactId: string | null
  onSelectArtifact: (artifact: SwarmV2Artifact | null) => void
  acceptanceById: Map<string, ArtifactAcceptanceRecord>
  memberById: Map<string, SwarmV2Member>
  projectDir: string
  onRequestChanges: (artifact: SwarmV2Artifact) => void
  onOpenFile?: (path: string, projectDir: string) => void
}

export default function SwarmV2ArtifactPreview({
  artifacts,
  selectedArtifactId,
  onSelectArtifact,
  acceptanceById,
  memberById,
  projectDir,
  onRequestChanges,
  onOpenFile,
}: Props) {
  const { t } = useI18n()
  const [metaOpen, setMetaOpen] = useState(false)

  const activeArtifact = useMemo(() => {
    if (!selectedArtifactId) return null
    return artifacts.find(item => item.id === selectedArtifactId) || null
  }, [artifacts, selectedArtifactId])

  useEffect(() => {
    setMetaOpen(false)
  }, [activeArtifact?.id])

  const dedupedList = useMemo(
    () => dedupeArtifactsByPath(artifacts, projectDir),
    [artifacts, projectDir],
  )

  const { today, earlier } = useMemo(
    () => partitionArtifactsByRecency(dedupedList),
    [dedupedList],
  )

  const renderArtifactRow = (artifact: SwarmV2Artifact) => {
    const verified = Boolean(acceptanceById.get(artifact.id)?.verified)
    const authorMember = artifact.memberId ? memberById.get(artifact.memberId) : null
    const logoKind = authorMember && isAgentKind(authorMember.executor) ? authorMember.executor : 'native'
    const isImg = isImageArtifactPath(artifact.path)
    return (
      <button
        key={artifact.id}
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
            <span className="swarm-v2-art-row-name">{artifactBaseName(artifact.path)}</span>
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
            <span>·</span>
            <span>{formatArtifactBytes(artifact.bytes)}</span>
            <span>·</span>
            <Timestamp value={artifact.createdMs} />
          </span>
        </span>
        <span className="swarm-v2-art-row-chev" aria-hidden="true">
          <ChevronRight size={14} />
        </span>
      </button>
    )
  }

  // Default: List-first view (click any item to open detail preview!)
  if (!activeArtifact) {
    return (
      <div className="swarm-v2-artifact-tab">
        <div className="swarm-v2-art-list">
          {dedupedList.length === 0 ? (
            <p className="swarm-v2-empty">{t('swarm.v2.artifact.empty')}</p>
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
        </div>

        <div className="swarm-v2-artifact-acts">
          {verified && (
            <span className="swarm-v2-st-pill idle">{t('swarm.v2.artifact.verified')}</span>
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
          </dd>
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
