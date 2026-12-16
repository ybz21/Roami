import { useEffect, useMemo, useRef, useState } from 'react'
import { usePageActive } from '../../page-activity'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { isAgentKind } from '../../agent-kind'
import { AgentLogo, PauseIcon, PlayIcon } from '../../icons'
import { usePersistedViewState } from '../../view-state'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'
import { buildStudioModel, type StudioMessageFlow } from './studio/studio-activity'
import type { createStudio } from './studio/studio-scene'

function formatShortTime(ms: number, locale: string) {
  return new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit' }).format(ms)
}

export default function SwarmStudio({
  data,
  members,
  selected,
  onSelect,
  onOpenRecipient,
  active = true,
}: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  selected: string
  onSelect: (id: string) => void
  onOpenRecipient: (recipient: string) => void
  active?: boolean
}) {
  const pageActive = usePageActive()
  const { t, locale } = useI18n()
  const layout = useLayout()
  const host = useRef<HTMLDivElement>(null)
  const labelsRef = useRef<HTMLDivElement>(null)
  const scene = useRef<ReturnType<typeof createStudio> | null>(null)
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const [hoveredFlow, setHoveredFlow] = useState<string | null>(null)
  const [motion, setMotion] = usePersistedViewState('swarm.studio.motion', 'roami.swarm.motion', true, {
    policy: 'view',
    parse: raw => raw !== 'off',
    serialize: value => (value ? 'on' : 'off'),
  })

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

  const latest = useRef({
    nodes: model.nodes,
    traffic: model.traffic,
    selected,
    onSelect,
    motion,
    reducedMotion: layout.reducedMotion,
    hoveredFlow,
  })
  latest.current = {
    nodes: model.nodes,
    traffic: model.traffic,
    selected,
    onSelect,
    motion,
    reducedMotion: layout.reducedMotion,
    hoveredFlow,
  }

  useEffect(() => {
    setReady(false)
    if (!active || !pageActive) return
    let disposed = false
    setFailed(false)
    void import('./studio/studio-scene')
      .then(({ createStudio }) => {
        if (disposed || !host.current || !labelsRef.current) return
        try {
          scene.current = createStudio(
            host.current,
            labelsRef.current,
            id => latest.current.onSelect(id),
            layout.coarse,
            () => {
              if (!disposed) setFailed(true)
            },
          )
          scene.current.motion(latest.current.motion, latest.current.reducedMotion)
          scene.current.update(latest.current.nodes, latest.current.traffic)
          scene.current.select(latest.current.selected)
          scene.current.highlight(latest.current.hoveredFlow)
          setReady(true)
        } catch {
          setFailed(true)
        }
      })
      .catch(() => {
        if (!disposed) setFailed(true)
      })
    return () => {
      disposed = true
      scene.current?.dispose()
      scene.current = null
    }
  }, [layout.coarse, retry, active, pageActive])

  useEffect(() => {
    scene.current?.update(model.nodes, model.traffic)
  }, [model.nodes, model.traffic])
  useEffect(() => {
    scene.current?.select(selected)
  }, [selected])
  useEffect(() => {
    scene.current?.highlight(hoveredFlow)
  }, [hoveredFlow])
  useEffect(() => {
    scene.current?.motion(motion, layout.reducedMotion)
  }, [motion, layout.reducedMotion])

  const moving = motion && !layout.reducedMotion
  const workingNodes = model.nodes.filter(node => node.chatState === 'working')

  const openFlowTarget = (flow: StudioMessageFlow) => {
    onOpenRecipient(flow.targetRecipient)
  }

  return (
    <section className="swarm-studio" aria-label={t('swarm.studio.title')}>
      <div className="swarm-studio-stage-wrap">
        <header className="swarm-studio-bar">
          <div className="swarm-studio-legend">
            <span className="swarm-studio-legend-item">
              <span className="swarm-studio-dot" data-kind="group" aria-hidden="true" />
              {t('swarm.studio.legendGroup')}
            </span>
            <span className="swarm-studio-legend-item">
              <span className="swarm-studio-dot" data-kind="dm" aria-hidden="true" />
              {t('swarm.studio.legendDm')}
            </span>
          </div>
          <button
            type="button"
            className="tt-act swarm-icon-action"
            aria-label={t(moving ? 'swarm.studio.motionOn' : 'swarm.studio.motionOff')}
            aria-pressed={moving}
            disabled={layout.reducedMotion}
            onClick={() => setMotion(value => !value)}
          >
            {moving ? <PauseIcon size={14} /> : <PlayIcon size={14} />}
          </button>
        </header>

        <div className="swarm-stage" ref={host}>
          <div className="swarm-labels" ref={labelsRef} hidden={!ready || failed}>
            {model.nodes.slice(0, 24).map(node => {
              const bubble = model.bubbles[node.id]
              const logoKind = isAgentKind(node.executor) ? node.executor : 'native'
              return (
                <div key={node.id} data-studio-id={node.id} className="swarm-studio-anchor">
                  {bubble && (
                    <div className="swarm-studio-bubble" data-audience={bubble.audience}>
                      <span className="swarm-studio-bubble-target">
                        {bubble.audience === 'member' ? t('swarm.studio.dmTag') : t('swarm.studio.groupTag')} {bubble.label}
                      </span>
                      <span className="swarm-studio-bubble-text">{bubble.text}</span>
                    </div>
                  )}
                  <button
                    type="button"
                    className="swarm-studio-label"
                    data-state={node.chatState || 'idle'}
                    aria-pressed={node.id === selected}
                    onClick={() => onSelect(node.id)}
                  >
                    <span className="tt-agentmark" aria-hidden="true">
                      <AgentLogo kind={logoKind} size={12} />
                    </span>
                    <span>{node.name}</span>
                  </button>
                </div>
              )
            })}
          </div>
          {failed && (
            <div className="swarm-scene-fallback" role="status">
              <p>{t('swarm.studio.unavailable')}</p>
              <button type="button" className="tt-act" onClick={() => setRetry(value => value + 1)}>
                {t('agent.retry')}
              </button>
            </div>
          )}
        </div>
      </div>

      <div className="swarm-studio-scroll">
        <div className="swarm-studio-section">
          <div className="swarm-studio-section-head">
            <strong>{t('swarm.studio.whoIsWorking')}</strong>
            <span>{workingNodes.length > 0 ? t('swarm.studio.workingCount', { count: workingNodes.length }) : t('swarm.studio.allIdle')}</span>
          </div>
          <ul className="swarm-studio-roster">
            {model.nodes.map(node => {
              const logoKind = isAgentKind(node.executor) ? node.executor : 'native'
              return (
                <li key={node.id}>
                  <button
                    type="button"
                    className="swarm-studio-member"
                    data-state={node.chatState || 'idle'}
                    onClick={() => onSelect(node.id)}
                  >
                    <span className="swarm-studio-member-head">
                      <span className="swarm-member-dot" data-state={node.chatState || 'idle'} aria-hidden="true" />
                      <span className="tt-agentmark" aria-hidden="true">
                        <AgentLogo kind={logoKind} size={14} />
                      </span>
                      <span className="swarm-studio-member-name">{node.name}</span>
                      <span className="swarm-studio-member-state">
                        {t(`swarm.chat.memberState.${node.chatState || 'idle'}`)}
                      </span>
                    </span>
                    {node.activity && <span className="swarm-studio-member-activity">{node.activity}</span>}
                  </button>
                </li>
              )
            })}
          </ul>
        </div>

        <div className="swarm-studio-section">
          <div className="swarm-studio-section-head">
            <strong>{t('swarm.studio.liveMessages')}</strong>
          </div>
          {!model.flows.length ? (
            <p className="swarm-note">{t('swarm.studio.noMessages')}</p>
          ) : (
            <ul className="swarm-studio-feed">
              {model.flows.map(flow => (
                <li key={flow.id}>
                  <button
                    type="button"
                    className="swarm-studio-flow"
                    data-audience={flow.audience}
                    onMouseEnter={() => setHoveredFlow(flow.id)}
                    onMouseLeave={() => setHoveredFlow(current => (current === flow.id ? null : current))}
                    onClick={() => openFlowTarget(flow)}
                  >
                    <span className="swarm-studio-flow-head">
                      <span className="swarm-studio-flow-from">{flow.fromName}</span>
                      <span className="swarm-studio-flow-tag" data-audience={flow.audience}>
                        {flow.audience === 'member' ? t('swarm.studio.dmTag') : t('swarm.studio.groupTag')}
                      </span>
                      <span className="swarm-studio-flow-to">{flow.toLabel}</span>
                      <time dateTime={new Date(flow.createdMs).toISOString()}>
                        {formatShortTime(flow.createdMs, locale)}
                      </time>
                    </span>
                    <span className="swarm-studio-flow-text">{flow.text}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </div>
    </section>
  )
}
