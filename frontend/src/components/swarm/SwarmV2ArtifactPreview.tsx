import { useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  CheckIcon,
  CopyIcon,
  Disclosure,
  FileTextIcon,
  OpenInIcon,
  ReplyIcon,
} from '../../icons'
import { FileView } from '../files/fileview/FileView'
import Timestamp from '../Timestamp'
import type { SwarmV2Artifact } from './swarm-v2-api'
import {
  artifactBaseName,
  formatArtifactBytes,
  resolveSwarmArtifactPath,
  toProjectRelativePath,
} from './swarm-v2-message-format'

type Props = {
  artifacts: SwarmV2Artifact[]
  selectedArtifactId: string | null
  onSelectArtifact: (artifact: SwarmV2Artifact) => void
  projectDir: string
  onApproveArtifact: (artifact: SwarmV2Artifact) => Promise<void> | void
  onRequestChanges: (artifact: SwarmV2Artifact) => void
  onOpenFile?: (path: string, projectDir: string) => void
}

export default function SwarmV2ArtifactPreview({
  artifacts,
  selectedArtifactId,
  onSelectArtifact,
  projectDir,
  onApproveArtifact,
  onRequestChanges,
  onOpenFile,
}: Props) {
  const { t } = useI18n()
  const [copiedPath, setCopiedPath] = useState(false)
  const [approving, setApproving] = useState(false)
  const [approveError, setApproveError] = useState('')
  const [metaOpen, setMetaOpen] = useState(false)
  const copiedTimerRef = useRef<number | null>(null)

  useEffect(() => () => {
    if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
  }, [])

  const activeArtifact = useMemo(() => {
    if (!artifacts.length) return null
    if (selectedArtifactId) {
      const found = artifacts.find(item => item.id === selectedArtifactId)
      if (found) return found
    }
    return artifacts[0]
  }, [artifacts, selectedArtifactId])

  useEffect(() => {
    setCopiedPath(false)
    setApproveError('')
    setMetaOpen(false)
  }, [activeArtifact?.id])

  if (!activeArtifact) {
    return (
      <div className="swarm-v2-artifact-empty">
        <p className="swarm-v2-hint">{t('swarm.v2.artifact.empty')}</p>
      </div>
    )
  }

  const resolvedPath = resolveSwarmArtifactPath(activeArtifact.path, projectDir)

  const handleCopyPath = async () => {
    try {
      await navigator.clipboard.writeText(resolvedPath)
      setCopiedPath(true)
      if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
      copiedTimerRef.current = window.setTimeout(() => {
        setCopiedPath(false)
        copiedTimerRef.current = null
      }, 1500)
    } catch {
      // Clipboard unavailable in insecure contexts.
    }
  }

  const handleApprove = async () => {
    if (approving) return
    setApproving(true)
    setApproveError('')
    try {
      await onApproveArtifact(activeArtifact)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setApproveError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setApproving(false)
    }
  }

  const openNormalizedFile = (target: string) => {
    if (!onOpenFile) return
    const relative = toProjectRelativePath(target, projectDir)
    if (relative) onOpenFile(relative, projectDir)
  }

  return (
    <div className="swarm-v2-artifact-preview">
      <div className="swarm-v2-artifact-strip" role="tablist" aria-label={t('swarm.v2.drawer.artifacts')}>
        {artifacts.map(artifact => {
          const isSelected = artifact.id === activeArtifact.id
          return (
            <button
              key={artifact.id}
              type="button"
              role="tab"
              className="swarm-v2-artifact-tab"
              aria-selected={isSelected}
              aria-label={t('swarm.v2.artifact.open', { path: artifact.path })}
              onClick={() => onSelectArtifact(artifact)}
            >
              <FileTextIcon size={12} />
              <span className="swarm-v2-artifact-tab-name">{artifactBaseName(artifact.path)}</span>
              <span className="swarm-v2-artifact-tab-size">{formatArtifactBytes(artifact.bytes)}</span>
            </button>
          )
        })}
      </div>

      <div className="swarm-v2-artifact-head">
        <div className="swarm-v2-artifact-title-row">
          <span className="swarm-v2-artifact-path" title={resolvedPath}>
            <FileTextIcon size={13} />
            <span>{activeArtifact.path}</span>
          </span>
          <span className="swarm-v2-badge">{formatArtifactBytes(activeArtifact.bytes)}</span>
        </div>

        {activeArtifact.summary && (
          <p className="swarm-v2-artifact-summary">{activeArtifact.summary}</p>
        )}

        <div className="swarm-v2-artifact-actions">
          <button
            type="button"
            className="tt-act ok"
            disabled={approving}
            onClick={() => void handleApprove()}
          >
            <CheckIcon size={12} />
            <span>{t('swarm.v2.artifact.approve')}</span>
          </button>
          <button
            type="button"
            className="tt-act"
            onClick={() => onRequestChanges(activeArtifact)}
          >
            <ReplyIcon size={12} />
            <span>{t('swarm.v2.artifact.feedback')}</span>
          </button>
          <button
            type="button"
            className="tt-act"
            onClick={() => void handleCopyPath()}
          >
            {copiedPath ? <CheckIcon size={12} /> : <CopyIcon size={12} />}
            <span>{t(copiedPath ? 'common.copied' : 'file.copyPath')}</span>
          </button>
          {onOpenFile && (
            <button
              type="button"
              className="tt-act"
              onClick={() => openNormalizedFile(activeArtifact.path)}
            >
              <OpenInIcon size={12} />
              <span>{t('swarm.v2.artifact.openInFiles')}</span>
            </button>
          )}
        </div>

        {approveError && (
          <p className="swarm-v2-composer-error" role="alert">{approveError}</p>
        )}

        <details
          className="swarm-v2-meta-disclosure"
          open={metaOpen}
          onToggle={event => setMetaOpen((event.currentTarget as HTMLDetailsElement).open)}
        >
          <summary className="swarm-v2-meta-summary">
            <Disclosure open={metaOpen} size={11} />
            <span>{t('swarm.v2.artifact.details')}</span>
          </summary>
          <dl className="swarm-v2-meta-grid">
            <dt>{t('swarm.v2.artifact.metaAuthor')}</dt>
            <dd>{activeArtifact.memberName || t('swarm.v2.system')}</dd>
            {activeArtifact.taskId && (
              <>
                <dt>{t('swarm.v2.artifact.metaTask')}</dt>
                <dd>{activeArtifact.taskId}</dd>
              </>
            )}
            <dt>{t('swarm.v2.artifact.metaId')}</dt>
            <dd>{activeArtifact.id}</dd>
            {activeArtifact.sha256 && (
              <>
                <dt>SHA-256</dt>
                <dd>{activeArtifact.sha256.slice(0, 12)}</dd>
              </>
            )}
            <dt>{t('swarm.v2.artifact.metaTime')}</dt>
            <dd><Timestamp value={activeArtifact.createdMs} /></dd>
          </dl>
        </details>
      </div>

      <div className="swarm-v2-artifact-viewer">
        <FileView
          path={resolvedPath}
          accent="var(--accent)"
          inline
          tabbed
          forcePreview
          onClose={() => {}}
          onOpenPath={openNormalizedFile}
        />
      </div>
    </div>
  )
}
