import { useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  ArrowRight,
  ChevronRight,
  PauseIcon,
  PlayIcon,
} from '../../icons'
import { useLayout } from '../../layout'
import { usePageActive } from '../../page-activity'
import { usePersistedViewState } from '../../view-state'
import Timestamp from '../Timestamp'
import type { SwarmV2Message, SwarmV2Snapshot } from './swarm-v2-api'
import type { createStudio } from './studio/studio-scene'
import {
  buildSwarmV2StageModel,
  toThreeStudioNodes,
  toThreeStudioTraffic,
  type SwarmV2StageFlow,
} from './swarm-v2-stage-adapter'

const TICKER_CYCLE_MS = 4500

export type SwarmV2StageProps = {
  snapshot: SwarmV2Snapshot
  auditMessages?: SwarmV2Message[]
  selectedMemberId: string | null
  onSelectMember: (memberId: string) => void
  onJumpToFlow: (flow: { messageId?: number; artifactId?: string; openDMAudit?: boolean }) => void
}

export default function SwarmV2Stage({
  snapshot,
  auditMessages = [],
  selectedMemberId,
  onSelectMember,
  onJumpToFlow,
}: SwarmV2StageProps) {
  const { t } = useI18n()
  const { reducedMotion, coarse } = useLayout()
  const pageActive = usePageActive()

  const hostRef = useRef<HTMLDivElement>(null)
  const labelsRef = useRef<HTMLDivElement>(null)
  const sceneRef = useRef<ReturnType<typeof createStudio> | null>(null)
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  const [activeFlowId, setActiveFlowId] = useState<string | null>(null)
  const [tickerPaused, setTickerPaused] = useState(false)

  const [motion, setMotion] = usePersistedViewState('swarm.v2.stage.motion', 'roami.swarm.v2.stage.motion', true, {
    policy: 'view',
    parse: raw => raw !== 'off',
    serialize: value => (value ? 'on' : 'off'),
  })

  const model = useMemo(
    () => buildSwarmV2StageModel(snapshot, {
      you: t('swarm.v2.you'),
      system: t('swarm.v2.system'),
      everyone: t('swarm.v2.mentionAllLabel'),
      group: t('swarm.v2.groupChat'),
      tick: t('swarm.v2.stage.kind.tick'),
    }, auditMessages),
    [snapshot, auditMessages, t],
  )

  const studioNodes = useMemo(() => toThreeStudioNodes(model.nodes), [model.nodes])
  const studioTraffic = useMemo(() => toThreeStudioTraffic(model.arcs), [model.arcs])
  const teamPaused = snapshot.swarm.paused
  const moving = motion && !reducedMotion && !teamPaused && pageActive

  const activeFlow: SwarmV2StageFlow | null = useMemo(() => {
    if (!model.flows.length) return null
    if (activeFlowId) {
      const found = model.flows.find(f => f.id === activeFlowId)
      if (found) return found
    }
    return model.flows[0]
  }, [model.flows, activeFlowId])

  useEffect(() => {
    if (!moving || tickerPaused || model.flows.length <= 1) return
    const timer = window.setInterval(() => {
      setActiveFlowId(prev => {
        const idx = prev ? model.flows.findIndex(f => f.id === prev) : 0
        const nextIdx = (idx + 1) % model.flows.length
        return model.flows[nextIdx]?.id || null
      })
    }, TICKER_CYCLE_MS)
    return () => window.clearInterval(timer)
  }, [moving, tickerPaused, model.flows])

  const highlightedArcId = useMemo(() => {
    if (!activeFlow) return null
    const match = model.arcs.find(arc =>
      (activeFlow.messageId && arc.messageId === activeFlow.messageId)
      || (activeFlow.artifactId && arc.artifactId === activeFlow.artifactId),
    )
    return match?.id || null
  }, [activeFlow, model.arcs])

  const latestRef = useRef({
    nodes: studioNodes,
    traffic: studioTraffic,
    selected: selectedMemberId || studioNodes[0]?.id || '',
    onSelect: onSelectMember,
    motion: motion && !teamPaused,
    reducedMotion,
    highlightedFlow: highlightedArcId,
  })
  latestRef.current = {
    nodes: studioNodes,
    traffic: studioTraffic,
    selected: selectedMemberId || studioNodes[0]?.id || '',
    onSelect: onSelectMember,
    motion: motion && !teamPaused,
    reducedMotion,
    highlightedFlow: highlightedArcId,
  }

  // Reuse Roami's original Three.js 3D isometric office scene (studio/studio-scene.ts)
  useEffect(() => {
    setReady(false)
    if (!pageActive) return
    let disposed = false
    setFailed(false)
    void import('./studio/studio-scene')
      .then(({ createStudio: mountStudio }) => {
        if (disposed || !hostRef.current || !labelsRef.current) return
        try {
          sceneRef.current = mountStudio(
            hostRef.current,
            labelsRef.current,
            id => latestRef.current.onSelect(id),
            coarse,
            () => {
              if (!disposed) setFailed(true)
            },
          )
          sceneRef.current.motion(latestRef.current.motion, latestRef.current.reducedMotion)
          sceneRef.current.update(latestRef.current.nodes, latestRef.current.traffic)
          sceneRef.current.select(latestRef.current.selected)
          sceneRef.current.highlight(latestRef.current.highlightedFlow)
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
      sceneRef.current?.dispose()
      sceneRef.current = null
    }
  }, [coarse, retry, pageActive])

  useEffect(() => {
    sceneRef.current?.update(studioNodes, studioTraffic)
  }, [studioNodes, studioTraffic])

  useEffect(() => {
    sceneRef.current?.select(selectedMemberId || studioNodes[0]?.id || '')
  }, [selectedMemberId, studioNodes])

  useEffect(() => {
    sceneRef.current?.highlight(highlightedArcId)
  }, [highlightedArcId])

  useEffect(() => {
    sceneRef.current?.motion(motion && !teamPaused, reducedMotion)
  }, [motion, teamPaused, reducedMotion])

  const badgeTone = (kind: SwarmV2StageFlow['kind']) => {
    if (kind === 'dm') return 'idle'
    if (kind === 'artifact') return 'swarm'
    if (kind === 'tick') return 'warn'
    return 'working'
  }

  const handleFlowActivate = (flow: SwarmV2StageFlow) => {
    setActiveFlowId(flow.id)
    onJumpToFlow({
      messageId: flow.messageId,
      artifactId: flow.artifactId,
      openDMAudit: flow.openDMAudit,
    })
  }

  return (
    <section className="swarm-v2-stage" aria-label={t('swarm.v2.stage.title')}>
      <div className="swarm-v2-stage-viewport" ref={hostRef}>
        <div className="swarm-v2-stage-hud-top">
          <div className="swarm-v2-stage-legend" aria-hidden="true">
            <span className="swarm-v2-stage-legend-item">
              <span className="swarm-v2-stage-swatch" data-kind="group" />
              <span>{t('swarm.v2.stage.legendGroup')}</span>
            </span>
            <span className="swarm-v2-stage-legend-item">
              <span className="swarm-v2-stage-swatch" data-kind="dm" />
              <span>{t('swarm.v2.stage.legendDm')}</span>
            </span>
            <span className="swarm-v2-stage-legend-item">
              <span className="swarm-v2-stage-swatch" data-kind="artifact" />
              <span>{t('swarm.v2.stage.legendArtifact')}</span>
            </span>
            <span className="swarm-v2-stage-legend-item">
              <span className="swarm-v2-stage-swatch" data-kind="tick" />
              <span>{t('swarm.v2.stage.legendTick')}</span>
            </span>
          </div>

          <button
            type="button"
            className="swarm-v2-stage-hud-btn"
            aria-label={t(moving ? 'swarm.studio.motionOn' : 'swarm.studio.motionOff')}
            aria-pressed={moving}
            disabled={reducedMotion}
            onClick={() => setMotion(val => !val)}
          >
            {moving ? <PauseIcon size={11} /> : <PlayIcon size={11} />}
          </button>
        </div>

        {/* Projected non-overlapping desk nameplates (NO floating speech bubbles) */}
        <div className="swarm-v2-stage-labels" ref={labelsRef} hidden={!ready || failed}>
          {model.nodes.slice(0, 24).map(node => (
            <div key={node.id} data-studio-id={node.id} className="swarm-v2-stage-anchor">
              <button
                type="button"
                className="swarm-v2-stage-pill"
                data-state={node.state}
                aria-pressed={selectedMemberId === node.id}
                onClick={() => onSelectMember(node.id)}
              >
                <span className={`swarm-v2-stage-pip ${node.state}`} aria-hidden="true" />
                <span>{node.name}</span>
              </button>
            </div>
          ))}
        </div>

        {failed && (
          <div className="swarm-v2-stage-fallback" role="status">
            <div className="swarm-v2-stage-fallback-nodes">
              {model.nodes.map(node => (
                <button
                  key={node.id}
                  type="button"
                  className="swarm-v2-stage-pill"
                  data-state={node.state}
                  aria-pressed={selectedMemberId === node.id}
                  onClick={() => onSelectMember(node.id)}
                >
                  <span className={`swarm-v2-stage-pip ${node.state}`} aria-hidden="true" />
                  <span>{node.name}</span>
                </button>
              ))}
            </div>
            <button
              type="button"
              className="tt-act"
              onClick={() => setRetry(value => value + 1)}
            >
              {t('swarm.v2.retry')}
            </button>
          </div>
        )}
      </div>

      {/* Dedicated Live Dispatch Banner */}
      <button
        type="button"
        className="swarm-v2-dispatch-banner"
        disabled={!activeFlow}
        onPointerEnter={event => {
          if (!coarse && event.pointerType === 'mouse') setTickerPaused(true)
        }}
        onPointerLeave={event => {
          if (event.pointerType === 'mouse') setTickerPaused(false)
        }}
        onFocus={() => {
          if (!coarse) setTickerPaused(true)
        }}
        onBlur={() => setTickerPaused(false)}
        onClick={() => {
          if (activeFlow) handleFlowActivate(activeFlow)
        }}
      >
        {activeFlow ? (
          <>
            <span className={`swarm-v2-st-pill ${badgeTone(activeFlow.kind)}`}>
              {t(`swarm.v2.stage.kind.${activeFlow.kind}`)}
            </span>
            <span className="swarm-v2-dispatch-route">
              <span>{activeFlow.fromName}</span>
              <ArrowRight size={12} />
              <span>{activeFlow.toLabel}</span>
            </span>
            <span className="swarm-v2-dispatch-text">{activeFlow.text}</span>
            <ChevronRight size={13} />
          </>
        ) : (
          <span className="swarm-v2-dispatch-text">{t('swarm.v2.stage.noTraffic')}</span>
        )}
      </button>

      {/* Only 协作交接 handoffs below the stage (no redundant 实时动态 section) */}
      <div className="swarm-v2-stage-handoffs">
        <h3 className="swarm-v2-feed-sec-title">{t('swarm.v2.stage.handoffsTitle')}</h3>
        {model.flows.length === 0 ? (
          <p className="swarm-v2-inbox-empty">{t('swarm.v2.stage.noTraffic')}</p>
        ) : (
          <div className="swarm-v2-handoff-list">
            {model.flows.map(flow => (
              <button
                key={flow.id}
                type="button"
                className={`swarm-v2-handoff-row${activeFlow?.id === flow.id ? ' is-active' : ''}`}
                onClick={() => handleFlowActivate(flow)}
              >
                <span className="swarm-v2-handoff-time"><Timestamp value={flow.createdMs} /></span>
                <span className="swarm-v2-handoff-route">
                  <span>{flow.fromName}</span>
                  <ArrowRight size={11} />
                  <span>{flow.toLabel}</span>
                </span>
                <span className="swarm-v2-handoff-desc">{flow.text}</span>
              </button>
            ))}
          </div>
        )}
      </div>
    </section>
  )
}
