import { useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { useI18n } from '../../i18n'
import { usePersistedViewState } from '../../view-state'
import { PointerResizeShield, usePointerResize } from '../mirror/PointerResize'

const SWARM_DRAWER_MIN = 360
const SWARM_DRAWER_MAX = 520

export function useSwarmWorkspaceWidth(host: RefObject<HTMLDivElement>, scope: string, active: boolean) {
  const storageKey = scope + ':width.v2'
  const [customWidth, setCustomWidth] = usePersistedViewState<number | null>('swarm.workspace.width.v2:' + scope, storageKey, null, {
    policy: 'view',
    parse: raw => {
      const value = Number(raw)
      return Number.isFinite(value) && value >= 240 && value <= SWARM_DRAWER_MAX ? Math.round(value) : null
    },
    serialize: value => (value == null ? null : String(Math.round(value))),
  })
  const [measured, setMeasured] = useState({ scope, available: 0, pane: 0 })
  useLayoutEffect(() => {
    const element = host.current
    if (!active || !element) return
    const measure = () => {
      const directory = element.querySelector('.swarm-directory-pane')
      const rail = element.querySelector('.swarm-workspace-divider')
      const pane = element.querySelector('.swarm-collaboration-pane')?.getBoundingClientRect().width || 0
      const available = Math.max(0, element.getBoundingClientRect().width - (directory?.getBoundingClientRect().width || 0) - (rail?.getBoundingClientRect().width || 0))
      setMeasured(previous => previous.scope === scope && previous.available === available && previous.pane === pane ? previous : { scope, available, pane })
    }
    measure()
    const observer = new ResizeObserver(measure); observer.observe(element)
    return () => observer.disconnect()
  }, [host, scope, active])
  const available = measured.scope === scope ? measured.available : 0
  const min = available ? Math.min(SWARM_DRAWER_MIN, Math.round(available / 2)) : SWARM_DRAWER_MIN
  const max = available ? Math.max(min, Math.min(SWARM_DRAWER_MAX, Math.round(available - min))) : SWARM_DRAWER_MAX
  const clamp = (width: number) => Math.round(Math.min(max, Math.max(min, width)))
  const currentPane = measured.scope === scope && measured.pane > 0 ? measured.pane : Math.min(480, Math.max(380, Math.round(available * 0.3)))
  return {
    customWidth: customWidth == null ? undefined : `${clamp(customWidth)}px`,
    width: available ? clamp(customWidth ?? currentPane) : undefined,
    min, max,
    resize: (width: number) => {
      if (!available) return
      setCustomWidth(clamp(width))
    },
  }
}

export default function SwarmWorkspaceDivider({ width, min, max, onResize }: { width: number; min: number; max: number; onResize: (width: number) => void }) {
  const { t } = useI18n(), { active, start } = usePointerResize()
  const guide = useRef<HTMLDivElement>(null)
  const clamp = (value: number) => Math.round(Math.max(min, Math.min(max, value)))
  return <>
    <div className="tt-split-rail swarm-workspace-divider" role="separator" aria-orientation="vertical" tabIndex={0} aria-label={t('workspace.resizeInspector')} aria-valuemin={Math.round(min)} aria-valuemax={Math.round(max)} aria-valuenow={width}
      onPointerDown={event => {
        if (event.button !== 0) return
        const initial = event.clientX, center = event.currentTarget.getBoundingClientRect().left + event.currentTarget.offsetWidth / 2
        let next = width
        if (guide.current) { guide.current.style.display = 'block'; guide.current.style.left = `${center}px` }
        start(event, {
          onMove: movement => { next = clamp(width - (movement.clientX - initial)); if (guide.current) guide.current.style.left = `${center - (next - width)}px` },
          onEnd: () => { if (guide.current) guide.current.style.display = 'none'; onResize(next) },
        })
      }}
      onKeyDown={event => {
        const next = event.key === 'ArrowLeft' ? width + 16 : event.key === 'ArrowRight' ? width - 16 : event.key === 'Home' ? min : event.key === 'End' ? max : null
        if (next == null) return
        event.preventDefault(); onResize(clamp(next))
      }} />
    <div ref={guide} className="tt-dock-guide swarm-workspace-guide" aria-hidden="true" />
    <PointerResizeShield active={active} />
  </>
}
