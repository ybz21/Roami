import { useState } from 'react'
import { AgentLogo, CheckIcon, ReplyIcon } from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import Timestamp from '../Timestamp'
import type {
  ArtifactAcceptanceRecord,
  SwarmV2WaitingReplyItem,
} from './swarm-v2-acceptance'
import type { SwarmV2Artifact, SwarmV2Member } from './swarm-v2-api'
import { artifactBaseName, stripInlineMarkdown } from './swarm-v2-message-format'

type Props = {
  artifacts: SwarmV2Artifact[]
  acceptanceById: Map<string, ArtifactAcceptanceRecord>
  waitingReplies: SwarmV2WaitingReplyItem[]
  memberById: Map<string, SwarmV2Member>
  onOpenArtifact: (artifact: SwarmV2Artifact) => void
  onApproveArtifact: (artifact: SwarmV2Artifact) => Promise<void> | void
  onRequestChanges: (artifact: SwarmV2Artifact) => void
  onReplyWaitingItem: (item: SwarmV2WaitingReplyItem) => void
}

export default function SwarmV2InboxTab({
  artifacts,
  acceptanceById,
  waitingReplies,
  memberById,
  onOpenArtifact,
  onApproveArtifact,
  onRequestChanges,
  onReplyWaitingItem,
}: Props) {
  const { t } = useI18n()
  const [approvingId, setApprovingId] = useState<string | null>(null)
  const [approveError, setApproveError] = useState('')

  const pendingArtifacts = artifacts.filter(artifact => !acceptanceById.get(artifact.id)?.verified)

  const handleApprove = async (artifact: SwarmV2Artifact) => {
    if (approvingId) return
    setApprovingId(artifact.id)
    setApproveError('')
    try {
      await onApproveArtifact(artifact)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setApproveError(t('swarm.v2.actionFailed', { reason }))
    } finally {
      setApprovingId(null)
    }
  }

  return (
    <div className="swarm-v2-inbox-tab">
      {approveError && (
        <p className="swarm-v2-composer-error" role="alert">{approveError}</p>
      )}
      <section className="swarm-v2-inbox-section">
        <h3 className="swarm-v2-feed-sec-title">
          {t('swarm.v2.inbox.pendingReview', { count: pendingArtifacts.length })}
        </h3>
        {pendingArtifacts.length === 0 ? (
          <p className="swarm-v2-inbox-empty">{t('swarm.v2.inbox.pendingReviewEmpty')}</p>
        ) : (
          <div className="swarm-v2-inbox-list">
            {pendingArtifacts.map(artifact => (
              <div key={artifact.id} className="swarm-v2-inbox-row">
                <button
                  type="button"
                  className="swarm-v2-inbox-main"
                  onClick={() => onOpenArtifact(artifact)}
                >
                  <span className="swarm-v2-inbox-title mono">{artifactBaseName(artifact.path)}</span>
                  <span className="swarm-v2-inbox-sub">
                    <span>{artifact.memberName || t('swarm.v2.system')}</span>
                    <span> · </span>
                    <Timestamp value={artifact.createdMs} />
                    {artifact.summary && (
                      <>
                        <span> · </span>
                        <span>{stripInlineMarkdown(artifact.summary)}</span>
                      </>
                    )}
                  </span>
                </button>
                <div className="swarm-v2-inbox-acts">
                  <button
                    type="button"
                    className="tt-act ok"
                    disabled={approvingId === artifact.id}
                    onClick={() => void handleApprove(artifact)}
                  >
                    <CheckIcon size={12} />
                    <span>{t('swarm.v2.artifact.approveShort')}</span>
                  </button>
                  <button
                    type="button"
                    className="tt-act"
                    onClick={() => onRequestChanges(artifact)}
                  >
                    <span>{t('swarm.v2.artifact.feedback')}</span>
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="swarm-v2-inbox-section">
        <h3 className="swarm-v2-feed-sec-title">
          {t('swarm.v2.inbox.waitingReply', { count: waitingReplies.length })}
        </h3>
        {waitingReplies.length === 0 ? (
          <p className="swarm-v2-inbox-empty">{t('swarm.v2.inbox.waitingReplyEmpty')}</p>
        ) : (
          <div className="swarm-v2-inbox-list">
            {waitingReplies.map(item => {
              const member = item.memberId ? memberById.get(item.memberId) : null
              const logoKind = member && isAgentKind(member.executor) ? member.executor : 'native'
              return (
                <div key={item.id} className="swarm-v2-inbox-row">
                  <span
                    className="swarm-v2-av sm"
                    data-state={member?.state || 'idle'}
                    aria-hidden="true"
                  >
                    <AgentLogo kind={logoKind} size={15} />
                  </span>
                  <div className="swarm-v2-inbox-main">
                    <span className="swarm-v2-inbox-title">
                      <span>{item.memberName}</span>
                      {item.createdMs > 0 && (
                        <span className="swarm-v2-msg-time">
                          {' '}
                          <Timestamp value={item.createdMs} />
                        </span>
                      )}
                    </span>
                    <span className="swarm-v2-inbox-sub">{stripInlineMarkdown(item.text)}</span>
                  </div>
                  <div className="swarm-v2-inbox-acts">
                    <button
                      type="button"
                      className="tt-act"
                      onClick={() => onReplyWaitingItem(item)}
                    >
                      <ReplyIcon size={12} />
                      <span>{t('swarm.v2.chat.replyAction')}</span>
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </section>
    </div>
  )
}
