import { useMemo, useState } from 'react'
import { useI18n } from '../../i18n'
import { Timestamp } from '../Timestamp'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'
import { buildStudioModel, filterStudioFlows, type StudioFeedFilter } from './studio/studio-activity'

const FEED_FILTERS: StudioFeedFilter[] = ['agent', 'dm', 'all']

export default function SwarmActivityFeed({
  data,
  members,
  onSelect,
  onOpenRecipient,
}: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  onSelect: (id: string) => void
  onOpenRecipient: (recipient: string) => void
}) {
  const { t } = useI18n()
  const [filter, setFilter] = useState<StudioFeedFilter>('agent')

  const model = useMemo(
    () =>
      buildStudioModel(data, members, {
        main: t('swarm.conversation.main'),
        group: t('swarm.managed.tab.chat'),
        human: t('swarm.chat.you'),
        everyone: t('swarm.chat.mentionAll'),
        working: t('swarm.chat.memberState.working'),
        idle: t('swarm.chat.memberState.idle'),
        offline: t('swarm.chat.memberState.offline'),
      }),
    [data, members, t],
  )

  const workingNodes = useMemo(() => model.nodes.filter(node => node.chatState === 'working'), [model.nodes])
  const visibleFlows = useMemo(() => filterStudioFlows(model.flows, filter), [model.flows, filter])

  return (
    <section className="swarm-feed" aria-label={t('swarm.feed.title')}>
      <div className="swarm-feed-working" role="region" aria-label={t('swarm.studio.whoIsWorking')}>
        {workingNodes.length > 0 ? (
          workingNodes.map(node => (
            <button
              key={node.id}
              type="button"
              className="swarm-working-chip"
              onClick={() => onSelect(node.id)}
            >
              <span className="swarm-status-dot" data-chat-state="working" aria-hidden="true" />
              <span className="swarm-working-chip-name">{node.name}</span>
              {node.activity && <small className="swarm-working-chip-task">{node.activity}</small>}
            </button>
          ))
        ) : (
          <span className="swarm-feed-idle-hint">{t('swarm.feed.allIdleHint')}</span>
        )}
      </div>

      <div className="swarm-feed-head">
        <strong>{t('swarm.feed.liveTitle')}</strong>
        <div className="swarm-feed-seg" role="group" aria-label={t('swarm.feed.filterLabel')}>
          {FEED_FILTERS.map(mode => (
            <button
              key={mode}
              type="button"
              aria-pressed={filter === mode}
              onClick={() => setFilter(mode)}
            >
              {t(`swarm.feed.filter.${mode}`)}
            </button>
          ))}
        </div>
      </div>

      {!visibleFlows.length ? (
        <p className="swarm-note" role="status">
          {t(filter === 'dm' ? 'swarm.feed.emptyDm' : 'swarm.studio.noMessages')}
        </p>
      ) : (
        <ul className="swarm-feed-list" aria-label={t('swarm.feed.liveTitle')}>
          {visibleFlows.map(flow => (
            <li key={flow.id}>
              <button
                type="button"
                className="swarm-feed-row"
                data-audience={flow.audience}
                onClick={() => onOpenRecipient(flow.targetRecipient)}
              >
                <span className="swarm-feed-row-head">
                  <strong className="swarm-feed-from">{flow.fromName}</strong>
                  <span className="swarm-studio-flow-tag" data-audience={flow.audience}>
                    {flow.audience === 'member' ? t('swarm.studio.dmTag') : t('swarm.studio.groupTag')}
                  </span>
                  <strong className="swarm-feed-to">{flow.toLabel}</strong>
                  <Timestamp value={flow.createdMs} />
                </span>
                <span className="swarm-feed-row-text">{flow.text}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
