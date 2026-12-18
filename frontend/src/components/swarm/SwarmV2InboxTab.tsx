import { AgentLogo, ReplyIcon } from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import Timestamp from '../Timestamp'
import type { SwarmV2WaitingReplyItem } from './swarm-v2-acceptance'
import type { SwarmV2Member } from './swarm-v2-api'
import { stripInlineMarkdown } from './swarm-v2-message-format'

type Props = {
  waitingReplies: SwarmV2WaitingReplyItem[]
  memberById: Map<string, SwarmV2Member>
  onReplyWaitingItem: (item: SwarmV2WaitingReplyItem) => void
}

export default function SwarmV2InboxTab({
  waitingReplies,
  memberById,
  onReplyWaitingItem,
}: Props) {
  const { t } = useI18n()

  return (
    <div className="swarm-v2-inbox-tab">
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
