import { useCallback, useEffect, useRef, useState, type RefObject, type WheelEvent } from 'react'

type Options = {
  /** Key identifying the currently selected tab so it scrolls into view on change. */
  activeKey: string
  /** Optional ref to the active tab element; falls back to `.tt-tab.on` inside the strip. */
  activeRef?: RefObject<HTMLElement | null>
  /** Extra value that forces overflow recalculation (e.g. tab count or portal host). */
  syncKey?: string | number | null
}

/**
 * Shared horizontal overflow controller for `.tt-tabs` strips:
 * tracks left/right overflow flags for `<` `>` buttons and edge fades,
 * translates vertical wheel to horizontal scroll, and centers the active tab.
 */
export function useTabStripScroll({ activeKey, activeRef, syncKey }: Options) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [fadeL, setFadeL] = useState(false)
  const [fadeR, setFadeR] = useState(false)

  const syncFade = useCallback(() => {
    const el = ref.current
    if (!el) return
    const nextL = el.scrollLeft > 2
    const nextR = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
    setFadeL(prev => (prev === nextL ? prev : nextL))
    setFadeR(prev => (prev === nextR ? prev : nextR))
  }, [])

  useEffect(() => {
    syncFade()
    const el = ref.current
    if (!el) return
    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(syncFade) : null
    ro?.observe(el)
    const mo = typeof MutationObserver !== 'undefined' ? new MutationObserver(syncFade) : null
    mo?.observe(el, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ['class', 'style'] })
    return () => {
      ro?.disconnect()
      mo?.disconnect()
    }
  }, [syncFade, syncKey])

  useEffect(() => {
    const strip = ref.current
    const el = activeRef?.current ?? strip?.querySelector<HTMLElement>('.tt-tab.on')
    if (!strip || !el) return
    const sr = strip.getBoundingClientRect()
    const er = el.getBoundingClientRect()
    if (sr.width <= 0 || er.width <= 0) return
    // Only adjust the strip's own scrollLeft — Element.scrollIntoView also scrolls overflow:hidden ancestors.
    const delta = (er.left + er.width / 2) - (sr.left + sr.width / 2)
    const next = Math.max(0, Math.min(strip.scrollWidth - strip.clientWidth, strip.scrollLeft + delta))
    if (Math.abs(next - strip.scrollLeft) > 1) {
      if (typeof strip.scrollTo === 'function') strip.scrollTo({ left: next, behavior: 'smooth' })
      else strip.scrollLeft = next
      syncFade()
    }
  }, [activeKey, activeRef, syncKey, syncFade])

  const scrollTabs = useCallback((dir: 1 | -1) => {
    const el = ref.current
    if (!el) return
    const delta = dir * Math.max(160, Math.round(el.clientWidth * 0.8))
    if (typeof el.scrollBy === 'function') el.scrollBy({ left: delta, behavior: 'smooth' })
    else el.scrollLeft += delta
    syncFade()
  }, [syncFade])

  const onWheel = useCallback((event: WheelEvent<HTMLDivElement>) => {
    const el = ref.current
    if (!el || Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return
    el.scrollLeft += event.deltaY
    syncFade()
  }, [syncFade])

  return { ref, fadeL, fadeR, syncFade, scrollTabs, onWheel }
}
