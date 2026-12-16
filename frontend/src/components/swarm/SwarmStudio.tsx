import { useEffect, useMemo, useRef, useState } from 'react'
import { usePageActive } from '../../page-activity'
import { useLayout } from '../../layout'
import { useI18n } from '../../i18n'
import { ArrowRight, PauseIcon, PlayIcon } from '../../icons'
import { usePersistedViewState } from '../../view-state'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'
import { buildStudioModel } from './studio/studio-activity'
import type { createStudio } from './studio/studio-scene'

const CAPTION_CYCLE_MS = 4200
export default function SwarmStudio({
  data,
  members,
  selected,
  onSelect,
  onOpenFeed,
  active = true,
}: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  selected: string
  onSelect: (id: string) => void
  onOpenFeed: () => void
  active?: boolean
}) {
  const pageActive = usePageActive()
  const { t } = useI18n()
  const layout = useLayout()
  const host = useRef<HTMLDivElement>(null)
  const labelsRef = useRef<HTMLDivElement>(null)
  const scene = useRef<ReturnType<typeof createStudio> | null>(null)
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const [captionIndex, setCaptionIndex] = useState(0)
  const [captionPaused, setCaptionPaused] = useState(false)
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

  const captionFlows = useMemo(() => {
    const agentFlows = model.flows.filter(flow => flow.isAgent)
    return agentFlows.length > 0 ? agentFlows : model.flows
  }, [model.flows])

  const activeCaption = captionFlows.length > 0 ? captionFlows[captionIndex % captionFlows.length] : null
  const moving = motion && !layout.reducedMotion

  useEffect(() => {
    setCaptionIndex(0)
  }, [captionFlows[0]?.id])

  useEffect(() => {
    if (!active || !pageActive || !moving || captionPaused || captionFlows.length <= 1) return
    const timer = window.setInterval(() => {
      setCaptionIndex(index => (index + 1) % captionFlows.length)
    }, CAPTION_CYCLE_MS)
    return () => window.clearInterval(timer)
  }, [active, pageActive, moving, captionPaused, captionFlows.length])

  const highlightedFlow = captionPaused && activeCaption ? activeCaption.id : null

  const latest = useRef({
    nodes: model.nodes,
    traffic: model.traffic,
    selected,
    onSelect,
    motion,
    reducedMotion: layout.reducedMotion,
    highlightedFlow,
  })
  latest.current = {
    nodes: model.nodes,
    traffic: model.traffic,
    selected,
    onSelect,
    motion,
    reducedMotion: layout.reducedMotion,
    highlightedFlow,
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
          scene.current.highlight(latest.current.highlightedFlow)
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
    scene.current?.highlight(highlightedFlow)
  }, [highlightedFlow])
  useEffect(() => {
    scene.current?.motion(motion, layout.reducedMotion)
  }, [motion, layout.reducedMotion])

  return (
    <section className="swarm-studio" aria-label={t('swarm.studio.title')}>
      <div className="swarm-stage" ref={host}>
        <div className="swarm-studio-hud-top">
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
            className="swarm-studio-hud-btn"
            aria-label={t(moving ? 'swarm.studio.motionOn' : 'swarm.studio.motionOff')}
            aria-pressed={moving}
            disabled={layout.reducedMotion}
            onClick={() => setMotion(value => !value)}
          >
            {moving ? <PauseIcon size={13} /> : <PlayIcon size={13} />}
          </button>
        </div>

        <div className="swarm-labels" ref={labelsRef} hidden={!ready || failed}>
          {model.nodes.slice(0, 24).map(node => (
            <div key={node.id} data-studio-id={node.id} className="swarm-studio-anchor">
              <button
                type="button"
                className="swarm-studio-label"
                data-state={node.chatState || 'idle'}
                aria-pressed={node.id === selected}
                onClick={() => onSelect(node.id)}
              >
                <span className="swarm-status-dot" data-chat-state={node.chatState || 'idle'} aria-hidden="true" />
                <span>{node.name}</span>
              </button>
            </div>
          ))}
        </div>

        {failed && (
          <div className="swarm-scene-fallback" role="status">
            <p>{t('swarm.studio.unavailable')}</p>
            <div className="swarm-detail-actions">
              <button type="button" className="tt-act" onClick={() => setRetry(value => value + 1)}>
                {t('agent.retry')}
              </button>
              <button type="button" className="tt-act" onClick={onOpenFeed}>
                {t('swarm.feed.title')}
              </button>
            </div>
          </div>
        )}

        <button
          type="button"
          className="swarm-studio-caption"
          data-audience={activeCaption?.audience}
          aria-label={t('swarm.studio.openFeed')}
          onMouseEnter={() => setCaptionPaused(true)}
          onMouseLeave={() => setCaptionPaused(false)}
          onFocus={() => setCaptionPaused(true)}
          onBlur={() => setCaptionPaused(false)}
          onClick={onOpenFeed}
        >
          {activeCaption ? (
            <>
              <span className="swarm-studio-flow-tag" data-audience={activeCaption.audience}>
                {activeCaption.audience === 'member' ? t('swarm.studio.dmTag') : t('swarm.studio.groupTag')}
              </span>
              <span className="swarm-studio-caption-route">
                <span>{activeCaption.fromName}</span>
                <ArrowRight size={12} />
                <span>{activeCaption.toLabel}</span>
              </span>
              <span className="swarm-studio-caption-text">{activeCaption.text}</span>
            </>
          ) : (
            <span className="swarm-studio-caption-text">{t('swarm.studio.noMessages')}</span>
          )}
        </button>
      </div>
    </section>
  )
}
