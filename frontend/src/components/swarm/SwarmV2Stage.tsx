import { useEffect, useMemo, useRef, useState } from 'react'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  ArrowRight,
  ChevronDown,
  ExitFullscreenIcon,
  FullscreenIcon,
  PauseIcon,
  PlayIcon,
  SwarmIcon,
} from '../../icons'
import { useLayout } from '../../layout'
import { usePageActive } from '../../page-activity'
import { usePersistedViewState } from '../../view-state'
import type { SwarmV2Snapshot } from './swarm-v2-api'
import {
  buildSwarmV2StageModel,
  type SwarmV2StageFlow,
  type SwarmV2StageNode,
} from './swarm-v2-stage-adapter'

const TICKER_CYCLE_MS = 4500

type ScreenPos = { x: number; y: number }

function computeNodePositions(
  nodes: SwarmV2StageNode[],
  width: number,
  height: number,
): Map<string, ScreenPos> {
  const map = new Map<string, ScreenPos>()
  if (!nodes.length || width <= 0 || height <= 0) return map

  const cx = width * 0.5
  const cy = height * 0.50
  const rx = Math.max(54, Math.min(width * 0.36, 175))
  const ry = Math.max(32, Math.min(height * 0.30, 96))

  const mainIndex = nodes.findIndex(n => n.role === 'main')
  const mainNode = mainIndex >= 0 ? nodes[mainIndex] : nodes[0]
  const others = nodes.filter(n => n.id !== mainNode.id)

  if (others.length === 0) {
    map.set(mainNode.id, { x: cx, y: cy })
    return map
  }

  // Place Main at upper-center hub so specialists fan out below & around without overlapping
  map.set(mainNode.id, { x: cx, y: cy - ry * 0.28 })

  const count = others.length
  const presetAngles: Record<number, number[]> = {
    1: [Math.PI * 0.5],
    2: [Math.PI * 0.82, Math.PI * 0.18],
    3: [Math.PI * 0.88, Math.PI * 0.5, Math.PI * 0.12],
    4: [Math.PI * 1.12, Math.PI * 0.72, Math.PI * 0.28, -Math.PI * 0.12],
  }

  others.forEach((member, idx) => {
    const angle = presetAngles[count]
      ? presetAngles[count][idx]
      : (Math.PI * 0.08) + (idx / Math.max(1, count - 1)) * (Math.PI * 0.84)
    const ringScale = count > 5 && idx % 2 === 1 ? 0.76 : 1
    const px = cx + Math.cos(angle) * rx * ringScale
    const py = cy + Math.sin(angle) * ry * ringScale + ry * 0.14
    map.set(member.id, {
      x: Math.max(46, Math.min(width - 46, px)),
      y: Math.max(44, Math.min(height - 38, py)),
    })
  })

  return map
}

function drawRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
) {
  const radius = Math.min(r, w * 0.5, h * 0.5)
  ctx.beginPath()
  ctx.moveTo(x + radius, y)
  ctx.lineTo(x + w - radius, y)
  ctx.quadraticCurveTo(x + w, y, x + w, y + radius)
  ctx.lineTo(x + w, y + h - radius)
  ctx.quadraticCurveTo(x + w, y + h, x + w - radius, y + h)
  ctx.lineTo(x + radius, y + h)
  ctx.quadraticCurveTo(x, y + h, x, y + h - radius)
  ctx.lineTo(x, y + radius)
  ctx.quadraticCurveTo(x, y, x + radius, y)
  ctx.closePath()
}

function drawIsoDiamond(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  rx: number,
  ry: number,
  fill: string | null,
  stroke: string | null,
  lineWidth = 1,
) {
  ctx.beginPath()
  ctx.moveTo(cx, cy - ry)
  ctx.lineTo(cx + rx, cy)
  ctx.lineTo(cx, cy + ry)
  ctx.lineTo(cx - rx, cy)
  ctx.closePath()
  if (fill) {
    ctx.fillStyle = fill
    ctx.fill()
  }
  if (stroke) {
    ctx.strokeStyle = stroke
    ctx.lineWidth = lineWidth
    ctx.stroke()
  }
}

export type SwarmV2StageProps = {
  snapshot: SwarmV2Snapshot
  selectedMemberId: string | null
  onSelectMember: (memberId: string) => void
  onJumpToFlow: (flow: { messageId?: number; artifactId?: string }) => void
  mode?: 'bottom' | 'full' | 'mobile'
  onToggleExpand?: () => void
  onCollapse?: () => void
}

export default function SwarmV2Stage({
  snapshot,
  selectedMemberId,
  onSelectMember,
  onJumpToFlow,
  mode = 'bottom',
  onToggleExpand,
  onCollapse,
}: SwarmV2StageProps) {
  const { t } = useI18n()
  const { reducedMotion, coarse } = useLayout()
  const pageActive = usePageActive()

  const hostRef = useRef<HTMLDivElement>(null)
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const [size, setSize] = useState({ width: 380, height: 210 })
  const [tickerIndex, setTickerIndex] = useState(0)
  const [tickerPaused, setTickerPaused] = useState(false)
  const tickWaveStartRef = useRef<number>(0)
  const lastSeenTickRef = useRef<number>(0)
  const elapsedRef = useRef<number>(0)
  const drawFrameRef = useRef<((now: number) => void) | null>(null)

  const [motion, setMotion] = usePersistedViewState('swarm.v2.stage.motion', 'roami.swarm.v2.stage.motion', true, {
    policy: 'view',
    parse: raw => raw !== 'off',
    serialize: value => (value ? 'on' : 'off'),
  })

  const model = useMemo(
    () => buildSwarmV2StageModel(snapshot, {
      you: t('swarm.v2.you'),
      system: t('swarm.v2.system'),
      everyone: t('swarm.v2.mentionAll'),
      group: t('swarm.v2.groupChat'),
      tick: t('swarm.v2.kind.tick'),
    }),
    [snapshot, t],
  )

  const moving = motion && !reducedMotion && pageActive

  useEffect(() => {
    setTickerIndex(0)
  }, [model.flows[0]?.id])

  useEffect(() => {
    if (model.latestTickMs > 0 && model.latestTickMs !== lastSeenTickRef.current) {
      lastSeenTickRef.current = model.latestTickMs
      tickWaveStartRef.current = performance.now()
    }
  }, [model.latestTickMs])

  useEffect(() => {
    if (coarse) setTickerPaused(false)
  }, [coarse])

  useEffect(() => {
    if (!moving || tickerPaused || model.flows.length <= 1) return
    const timer = window.setInterval(() => {
      setTickerIndex(prev => (prev + 1) % model.flows.length)
    }, TICKER_CYCLE_MS)
    return () => window.clearInterval(timer)
  }, [moving, tickerPaused, model.flows.length])

  useEffect(() => {
    const el = hostRef.current
    if (!el) return
    const measure = () => {
      const rect = el.getBoundingClientRect()
      if (rect.width > 0 && rect.height > 0) {
        setSize(prev => (
          Math.abs(prev.width - rect.width) < 1 && Math.abs(prev.height - rect.height) < 1
            ? prev
            : { width: rect.width, height: rect.height }
        ))
      }
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  const positions = useMemo(
    () => computeNodePositions(model.nodes, size.width, size.height),
    [model.nodes, size.width, size.height],
  )

  const renderStateRef = useRef({
    model,
    positions,
    selectedMemberId,
    moving,
    width: size.width,
    height: size.height,
  })
  renderStateRef.current = {
    model,
    positions,
    selectedMemberId,
    moving,
    width: size.width,
    height: size.height,
  }

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    let ctx: CanvasRenderingContext2D | null = null
    try {
      ctx = canvas.getContext('2d')
    } catch {
      ctx = null
    }
    if (!ctx) return

    const tokenCache = new Map<string, string>()
    const readToken = (name: string): string => {
      if (!tokenCache.has(name)) {
        tokenCache.set(name, getComputedStyle(document.documentElement).getPropertyValue(name).trim())
      }
      return tokenCache.get(name) || ''
    }

    const drawFrame = (now: number) => {
      const { model: currentModel, positions: posMap, selectedMemberId: selId, moving: isMoving, width, height } = renderStateRef.current
      if (!ctx || width <= 0 || height <= 0) return
      const elapsed = elapsedRef.current

      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      const targetW = Math.max(1, Math.floor(width * dpr))
      const targetH = Math.max(1, Math.floor(height * dpr))
      if (canvas.width !== targetW || canvas.height !== targetH) {
        canvas.width = targetW
        canvas.height = targetH
      }

      ctx.save()
      ctx.scale(dpr, dpr)
      ctx.clearRect(0, 0, width, height)

      const bgContainer = readToken('--bg-container')
      const bgElevated = readToken('--bg-elevated')
      const bgTerm = readToken('--bg-term')
      const border = readToken('--border')
      const borderSubtle = readToken('--border-subtle')
      const textBright = readToken('--text-bright')
      const textDim = readToken('--text-dim')
      const textDimmer = readToken('--text-dimmer')
      const accent = readToken('--accent')
      const onAccent = readToken('--on-accent') || textBright
      const ok = readToken('--ok')
      const warn = readToken('--warn')
      const swarmColor = readToken('--swarm') || accent

      const cx = width * 0.5
      const cy = height * 0.52
      const plateRx = Math.min(width * 0.45, 220)
      const plateRy = Math.min(height * 0.40, 124)

      // 1. Isometric floor plate + subtle architectural grid
      drawIsoDiamond(ctx, cx, cy, plateRx, plateRy, bgContainer, borderSubtle, 1)

      ctx.save()
      ctx.strokeStyle = borderSubtle
      ctx.lineWidth = 0.8
      ctx.globalAlpha = 0.65
      for (let k = -2; k <= 2; k++) {
        const f = k / 3
        ctx.beginPath()
        ctx.moveTo(cx + f * plateRx * 0.5, cy - plateRy * (1 - Math.abs(f) * 0.5))
        ctx.lineTo(
          cx + f * plateRx * 0.5 - plateRx * 0.5 * (1 - Math.abs(f) * 0.5),
          cy + plateRy * 0.5 * (1 - Math.abs(f) * 0.5),
        )
        ctx.stroke()
      }
      ctx.restore()

      // 2. Hub spokes from Main to specialists
      const mainNode = currentModel.nodes.find(n => n.role === 'main') || currentModel.nodes[0]
      const mainPos = mainNode ? posMap.get(mainNode.id) : undefined
      if (mainPos) {
        ctx.save()
        ctx.strokeStyle = borderSubtle
        ctx.lineWidth = 1
        ctx.setLineDash([3, 4])
        for (const node of currentModel.nodes) {
          if (node.id === mainNode.id) continue
          const p = posMap.get(node.id)
          if (!p) continue
          ctx.beginPath()
          ctx.moveTo(mainPos.x, mainPos.y + 4)
          ctx.lineTo(p.x, p.y + 4)
          ctx.stroke()
        }
        ctx.restore()
      }

      // 3. Expanding Idle Tick radar wave
      const waveElapsed = now - tickWaveStartRef.current
      if (mainPos && tickWaveStartRef.current > 0 && waveElapsed >= 0 && waveElapsed < 2200) {
        const prog = waveElapsed / 2200
        ctx.save()
        ctx.globalAlpha = (1 - prog) * 0.72
        drawIsoDiamond(
          ctx,
          mainPos.x,
          mainPos.y + 4,
          20 + prog * plateRx * 0.85,
          10 + prog * plateRy * 0.85,
          null,
          warn,
          1.8,
        )
        ctx.restore()
      }

      // 4. Workstations sorted back-to-front by Y
      const sortedNodes = [...currentModel.nodes].sort((a, b) => {
        const pa = posMap.get(a.id)?.y || 0
        const pb = posMap.get(b.id)?.y || 0
        return pa - pb
      })

      for (const node of sortedNodes) {
        const p = posMap.get(node.id)
        if (!p) continue
        const isWorking = node.state === 'working'
        const isIdle = node.state === 'idle'
        const isOffline = node.state === 'offline'
        const isMain = node.role === 'main'
        const isSelected = selId === node.id
        const stateColor = isWorking ? accent : isIdle ? ok : textDimmer
        const padRx = isMain ? 34 : 28
        const padRy = isMain ? 16 : 13

        ctx.save()
        drawIsoDiamond(
          ctx,
          p.x,
          p.y + 4,
          padRx,
          padRy,
          bgContainer,
          isSelected ? accent : border,
          isSelected ? 1.8 : 1,
        )

        if (isWorking || isSelected) {
          const pulse = isMoving ? (Math.sin(elapsed * 3.2 + p.x * 0.02) * 0.5 + 0.5) : 0.4
          ctx.save()
          ctx.globalAlpha = 0.25 + pulse * 0.45
          drawIsoDiamond(
            ctx,
            p.x,
            p.y + 4,
            padRx + 4 + pulse * 3.5,
            padRy + 2 + pulse * 1.8,
            null,
            isMain ? swarmColor : stateColor,
            1.4,
          )
          ctx.restore()
        }

        // Desk
        const dx = p.x
        const dy = p.y - 3
        drawIsoDiamond(ctx, dx, dy, 16, 7, bgElevated, border, 1)

        // Monitor
        ctx.fillStyle = bgTerm
        ctx.strokeStyle = isWorking ? accent : border
        ctx.lineWidth = 1.1
        drawRoundedRect(ctx, dx - 10, dy - 15, 20, 11, 2.5)
        ctx.fill()
        ctx.stroke()

        for (let i = 0; i < 3; i++) {
          const barW = isWorking
            ? 6 + Math.sin(elapsed * 5 + i * 1.9 + p.x) * 4.5
            : isOffline ? 3.5 : 8 - i * 1.4
          ctx.fillStyle = i === 0 ? stateColor : borderSubtle
          ctx.fillRect(dx - 7, dy - 12.2 + i * 2.8, Math.max(2.5, barW), 1.5)
        }

        // Stylized unit avatar
        const bob = (isWorking && isMoving)
          ? Math.sin(elapsed * 4.4 + p.x) * 2
          : (isIdle && isMoving ? Math.sin(elapsed * 1.6 + p.y) * 0.7 : 0)
        const ax = p.x
        const ay = p.y + 2 + bob

        ctx.fillStyle = isOffline ? borderSubtle : bgElevated
        ctx.strokeStyle = isMain ? swarmColor : stateColor
        ctx.lineWidth = 1.3
        drawRoundedRect(ctx, ax - 6.5, ay - 6.5, 13, 10, 3.5)
        ctx.fill()
        ctx.stroke()

        ctx.fillStyle = isOffline ? border : textBright
        drawRoundedRect(ctx, ax - 7.5, ay - 17.5, 15, 10, 3.5)
        ctx.fill()

        ctx.fillStyle = bgTerm
        drawRoundedRect(ctx, ax - 5.5, ay - 15.2, 11, 5, 2)
        ctx.fill()

        if (!isOffline) {
          ctx.fillStyle = isMain ? swarmColor : stateColor
          const eyeShift = (isWorking && isMoving) ? Math.sin(elapsed * 2.8 + p.x) * 1 : 0
          ctx.fillRect(ax - 3.4 + eyeShift, ay - 13.7, 2, 2)
          ctx.fillRect(ax + 1.4 + eyeShift, ay - 13.7, 2, 2)
        }

        ctx.strokeStyle = textDim
        ctx.lineWidth = 1
        ctx.beginPath()
        ctx.moveTo(ax, ay - 17.5)
        ctx.lineTo(ax, ay - 21)
        ctx.stroke()
        ctx.fillStyle = stateColor
        ctx.beginPath()
        ctx.arc(ax, ay - 22, 2, 0, Math.PI * 2)
        ctx.fill()
        ctx.restore()
      }

      // 5. Animated traffic arcs & traveling packets
      currentModel.arcs.forEach((arc, idx) => {
        const from = posMap.get(arc.fromId)
        const to = posMap.get(arc.toId)
        if (!from || !to) return

        const color = arc.kind === 'dm'
          ? ok
          : arc.kind === 'artifact'
            ? swarmColor
            : accent

        const baseLift = Math.min(42, height * 0.22)
        const lift = arc.kind === 'dm' ? baseLift * 0.96 : arc.kind === 'artifact' ? baseLift * 1.12 : baseLift * 0.82
        const mx = (from.x + to.x) * 0.5
        const my = Math.max(18, Math.min(from.y, to.y) - lift)

        ctx.save()
        ctx.strokeStyle = color
        ctx.lineWidth = idx === 0 ? 1.9 : 1.3
        ctx.globalAlpha = idx === 0 ? 0.78 : 0.36
        if (arc.kind === 'dm') ctx.setLineDash([5, 4])
        ctx.beginPath()
        ctx.moveTo(from.x, from.y - 10)
        ctx.quadraticCurveTo(mx, my, to.x, to.y - 10)
        ctx.stroke()
        ctx.restore()

        const speed = arc.kind === 'dm' ? 0.56 : arc.kind === 'artifact' ? 0.42 : 0.48
        const count = arc.kind === 'artifact' ? 1 : 2
        for (let k = 0; k < count; k++) {
          const u = isMoving ? ((elapsed * speed + k / count + idx * 0.17) % 1) : 0.52
          const inv = 1 - u
          const px = inv * inv * from.x + 2 * inv * u * mx + u * u * to.x
          const py = inv * inv * (from.y - 10) + 2 * inv * u * my + u * u * (to.y - 10)

          ctx.save()
          ctx.fillStyle = color
          ctx.globalAlpha = 0.24
          ctx.beginPath()
          ctx.arc(px, py, arc.kind === 'artifact' ? 8 : 6.5, 0, Math.PI * 2)
          ctx.fill()

          ctx.globalAlpha = 1
          if (arc.kind === 'artifact') {
            ctx.fillStyle = color
            drawRoundedRect(ctx, px - 4.5, py - 5.5, 9, 11, 2)
            ctx.fill()
            ctx.fillStyle = onAccent
            ctx.fillRect(px - 2.5, py - 2, 5, 1.3)
            ctx.fillRect(px - 2.5, py + 1, 3.5, 1.3)
          } else {
            ctx.fillStyle = color
            ctx.beginPath()
            ctx.arc(px, py, idx === 0 ? 3.8 : 2.8, 0, Math.PI * 2)
            ctx.fill()
            ctx.fillStyle = onAccent
            ctx.beginPath()
            ctx.arc(px, py, 1.3, 0, Math.PI * 2)
            ctx.fill()
          }
          ctx.restore()
        }
      })

      ctx.restore()
    }

    drawFrameRef.current = drawFrame
    drawFrame(performance.now())

    const themeObserver = typeof MutationObserver !== 'undefined'
      ? new MutationObserver(() => {
        tokenCache.clear()
        drawFrame(performance.now())
      })
      : null
    themeObserver?.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'class', 'style'],
    })

    return () => {
      drawFrameRef.current = null
      themeObserver?.disconnect()
    }
  }, [])

  // Keep rAF loop keyed solely on `moving` so live SSE updates never reset `elapsedRef` or restart the loop.
  useEffect(() => {
    if (!moving) {
      drawFrameRef.current?.(performance.now())
      return
    }
    let rafId = 0
    let lastTs = 0
    const loop = (ts: number) => {
      if (lastTs) {
        const dt = Math.min((ts - lastTs) / 1000, 0.1)
        elapsedRef.current += dt
      }
      lastTs = ts
      drawFrameRef.current?.(ts)
      rafId = window.requestAnimationFrame(loop)
    }
    rafId = window.requestAnimationFrame(loop)
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId)
    }
  }, [moving])

  // When paused / reduced-motion, repaint a single static frame whenever snapshot, selection, or size changes.
  useEffect(() => {
    if (!moving) {
      drawFrameRef.current?.(performance.now())
    }
  }, [moving, model, positions, selectedMemberId, size.width, size.height])

  const activeFlow: SwarmV2StageFlow | null = model.flows.length > 0
    ? model.flows[tickerIndex % model.flows.length]
    : null

  const badgeTone = (kind: SwarmV2StageFlow['kind']) => {
    if (kind === 'dm') return 'ok'
    if (kind === 'artifact') return 'swarm'
    if (kind === 'tick') return 'warn'
    return 'accent'
  }

  return (
    <section
      className="swarm-v2-stage"
      data-mode={mode}
      aria-label={t('swarm.v2.stage.title')}
    >
      <div className="swarm-v2-stage-hud">
        <div className="swarm-v2-stage-hud-left">
          <SwarmIcon size={14} />
          <span>{t('swarm.v2.stage.title')}</span>
          <span className="swarm-v2-stage-hud-meta">
            {t('swarm.v2.stage.onlineMeta', { online: model.onlineCount, total: model.nodes.length })}
          </span>
        </div>

        <div className="swarm-v2-stage-hud-actions">
          <button
            type="button"
            className="tt-act ico"
            aria-label={t(moving ? 'swarm.studio.motionOn' : 'swarm.studio.motionOff')}
            aria-pressed={moving}
            disabled={reducedMotion}
            onClick={() => setMotion(val => !val)}
          >
            {moving ? <PauseIcon size={12} /> : <PlayIcon size={12} />}
          </button>
          {onToggleExpand && (
            <button
              type="button"
              className="tt-act ico"
              aria-label={t(mode === 'full' ? 'swarm.v2.stage.dockBottom' : 'swarm.v2.stage.expandFull')}
              onClick={onToggleExpand}
            >
              {mode === 'full' ? <ExitFullscreenIcon size={13} /> : <FullscreenIcon size={13} />}
            </button>
          )}
          {onCollapse && (
            <button
              type="button"
              className="tt-act ico"
              aria-label={t('swarm.v2.stage.collapse')}
              onClick={onCollapse}
            >
              <ChevronDown size={13} />
            </button>
          )}
        </div>
      </div>

      <div ref={hostRef} className="swarm-v2-stage-canvas-host">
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

        <canvas ref={canvasRef} className="swarm-v2-stage-canvas" aria-hidden="true" />

        <div className="swarm-v2-stage-overlay">
          {model.nodes.map(node => {
            const p = positions.get(node.id)
            if (!p) return null
            const chipHalf = Math.min(64, Math.max(0, size.width / 2 - 2))
            const clampedX = Math.max(chipHalf, Math.min(size.width - chipHalf, p.x))
            const clampedY = Math.max(28, Math.min(size.height - 28, p.y + 15))
            const pressed = selectedMemberId === node.id
            const bubble = model.bubbles[node.id]
            const bubbleHalf = Math.min(96, Math.max(0, size.width / 2 - 4))
            const bubbleX = Math.max(bubbleHalf, Math.min(size.width - bubbleHalf, p.x))
            const bubbleY = Math.max(76, Math.min(size.height - 28, p.y - 24))
            const logoKind = isAgentKind(node.executor) ? node.executor : 'native'

            return (
              <div key={node.id}>
                <div
                  className="swarm-v2-stage-anchor"
                  style={{ left: `${clampedX}px`, top: `${clampedY}px` }}
                >
                  <button
                    type="button"
                    className="swarm-v2-stage-chip"
                    data-state={node.state}
                    aria-pressed={pressed}
                    title={node.name}
                    onClick={() => onSelectMember(node.id)}
                  >
                    <span className="swarm-v2-dot" data-state={node.state} aria-hidden="true" />
                    <span className="swarm-v2-stage-chip-name">{node.name}</span>
                    <span className="tt-agentmark" aria-hidden="true">
                      <AgentLogo kind={logoKind} size={11} />
                    </span>
                  </button>
                </div>

                {bubble && size.height >= 190 && (
                  <button
                    type="button"
                    className="swarm-v2-stage-bubble"
                    data-kind={bubble.kind}
                    style={{ left: `${bubbleX}px`, top: `${bubbleY}px` }}
                    onClick={() => onJumpToFlow({ messageId: bubble.messageId, artifactId: bubble.artifactId })}
                  >
                    <span className="swarm-v2-stage-bubble-route">
                      <span>{bubble.fromName}</span>
                      <ArrowRight size={10} />
                      <span>{bubble.toLabel}</span>
                    </span>
                    <span className="swarm-v2-stage-bubble-text">{bubble.text}</span>
                  </button>
                )}
              </div>
            )
          })}
        </div>
      </div>

      <button
        type="button"
        className="swarm-v2-stage-ticker"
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
          if (activeFlow) {
            onJumpToFlow({ messageId: activeFlow.messageId, artifactId: activeFlow.artifactId })
          }
        }}
      >
        {activeFlow ? (
          <>
            <span className={`swarm-v2-badge ${badgeTone(activeFlow.kind)}`}>
              {t(`swarm.v2.stage.kind.${activeFlow.kind}`)}
            </span>
            <span className="swarm-v2-stage-ticker-route">
              <span>{activeFlow.fromName}</span>
              <ArrowRight size={12} />
              <span>{activeFlow.toLabel}</span>
            </span>
            <span className="swarm-v2-stage-ticker-text">{activeFlow.text}</span>
          </>
        ) : (
          <span className="swarm-v2-stage-ticker-text">{t('swarm.v2.stage.noTraffic')}</span>
        )}
      </button>
    </section>
  )
}
