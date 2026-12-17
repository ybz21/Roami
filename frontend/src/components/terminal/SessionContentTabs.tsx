import { Dropdown, type MenuProps } from 'antd'
import type { ReactNode } from 'react'
import { useI18n } from '../../i18n'
import { ChevronLeft, ChevronRight, TabsIcon } from '../../icons'
import { useTabStripScroll } from './use-tab-strip-scroll'
import './session-tabs.css'

export default function SessionContentTabs({ name, selected, count, overflowMenu, children, actions }: {
  name: string
  selected: string
  count?: number
  overflowMenu?: MenuProps
  children: ReactNode
  actions?: ReactNode
}) {
  const { t } = useI18n()
  const { ref, fadeL, fadeR, syncFade, scrollTabs, onWheel } = useTabStripScroll({
    activeKey: `${name}:${selected}`,
    syncKey: count ?? 0,
  })

  return (
    <div className="tt-tabs-wrap tt-session-content-tabs">
      {fadeL && (
        <button type="button" className="tt-tabs-nav" aria-label={t('tabs.scrollLeft')} title={t('tabs.scrollLeft')}
          onClick={() => scrollTabs(-1)}><ChevronLeft size={15} /></button>
      )}
      <div className="tt-tabs" ref={ref} role="group" aria-label={t('tabs.sessionResources', { name })}
        data-l={fadeL ? '1' : undefined} data-r={fadeR ? '1' : undefined}
        onScroll={syncFade} onWheel={onWheel}>
        {children}
      </div>
      {fadeR && (
        <button type="button" className="tt-tabs-nav" aria-label={t('tabs.scrollRight')} title={t('tabs.scrollRight')}
          onClick={() => scrollTabs(1)}><ChevronRight size={15} /></button>
      )}
      {(fadeL || fadeR) && overflowMenu && (
        <Dropdown trigger={['click']} placement="bottomRight" menu={overflowMenu}>
          <button type="button" className="tt-tabs-nav wide" aria-label={t('tabs.all')} title={t('tabs.all')}>
            <TabsIcon size={15} />{count ? <b>{count}</b> : null}
          </button>
        </Dropdown>
      )}
      {actions && <div className="tt-tabs-end">{actions}</div>}
    </div>
  )
}
