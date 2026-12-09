import { useEffect, useRef, type ReactNode } from 'react'
import { useI18n } from '../../i18n'
import './session-tabs.css'

export default function SessionContentTabs({ name, selected, children, actions }: {
  name: string
  selected: string
  children: ReactNode
  actions?: ReactNode
}) {
  const { t } = useI18n()
  const strip = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const row = strip.current
    const tab = row?.querySelector('.tt-tab.on')
    if (!row || !tab) return
    const reveal = () => {
      const { left, right } = tab.getBoundingClientRect()
      const bounds = row.getBoundingClientRect()
      if (left < bounds.left) row.scrollLeft += left - bounds.left
      else if (right > bounds.right) row.scrollLeft += right - bounds.right
    }
    reveal()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(reveal)
    observer.observe(row)
    return () => observer.disconnect()
  }, [name, selected])

  return <div className="tt-tabs-wrap tt-session-content-tabs">
    <div className="tt-tabs" ref={strip} role="group" aria-label={t('tabs.sessionResources', { name })}
      onWheel={event => {
        if (Math.abs(event.deltaY) > Math.abs(event.deltaX)) event.currentTarget.scrollLeft += event.deltaY
      }}>
      {children}
    </div>
    {actions}
  </div>
}
