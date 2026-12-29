import { useViewState, useViewRef } from '../../view-state'
import { useI18n } from '../../i18n'
import { ConfigProvider, Dropdown, Input, Segmented } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { CloseIcon, GlobeIcon, MoreIcon, PlusIcon, TabsIcon, UserIcon } from '../../icons'
import MobileSubPage from '../MobileSubPage'
import { tabCloseTargets } from '../shell/tab-actions'
import { splitUrl } from './mirror'

export interface TabInfo {
  id: string
  title: string
  url: string
  origin?: 'human' | 'agent'
  createdBy?: 'human' | 'agent'
  sleeping?: boolean
  pinned?: boolean
  ownerSessionId?: string
  lastSessionId?: string
  lastAction?: string
  lastActiveAt?: number
  controlState?: 'agent' | 'user_in_control'
  controlReason?: string
}

const CONTROL_REASON_KEYS: Record<string, string> = {
  manual_takeover: 'browser.userInControl.manual_takeover',
  captcha_challenge: 'browser.userInControl.captcha_challenge',
  permission_prompt: 'browser.userInControl.permission_prompt',
  login_required: 'browser.userInControl.login_required',
}

export function BrowserControlBanner({ tab, onReturnToAgent }: {
  tab: TabInfo | undefined
  onReturnToAgent: (id: string) => void
}) {
  const { t } = useI18n()
  if (!tab || tab.controlState !== 'user_in_control') return null
  const reasonKey = CONTROL_REASON_KEYS[tab.controlReason || ''] || 'browser.userInControl.generic'
  return (
    <div
      role="status"
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: 'var(--sp-3)',
        padding: 'var(--sp-2) var(--sp-3)',
        background: 'var(--bg-base)',
        borderBottom: '1px solid var(--border-subtle)',
        fontSize: 'var(--fs-sm)',
        color: 'var(--text-dim)',
      }}
    >
      <span style={{ display: 'flex', alignItems: 'center', gap: 'var(--sp-2)', minWidth: 0 }}>
        <UserIcon size={14} />
        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{t(reasonKey)}</span>
      </span>
      <button type="button" className="tt-act ok" onClick={() => onReturnToAgent(tab.id)}>
        {t('browser.returnToAgent')}
      </button>
    </div>
  )
}

const label = (t: TabInfo) => t.title || splitUrl(t.url).host || 'about:blank'

export function sleepingTabCloseTargets(tabs: readonly Pick<TabInfo, 'id' | 'sleeping'>[], pinned: ReadonlySet<string>, active = ''): string[] {
  return tabs.filter(tab => tab.sleeping && tab.id !== active && !pinned.has(tab.id)).map(tab => tab.id)
}

/** 桌面标签条：激活的那枚底色提到 --bg-container，与下面的工具行连成一片。 */
export function TabStrip({ tabs, active, pinned, onSelect, onClose, onCloseMany, onPin, onOrigin, onAdd, onOpenTabs, onGroupChange }: {
  tabs: TabInfo[]
  active: string
  pinned: ReadonlySet<string>
  onSelect: (id: string) => void
  onClose: (id: string) => void
  onCloseMany: (ids: string[]) => void | Promise<void>
  onOrigin?: (id: string, origin: 'human' | 'agent') => void
  onPin: (id: string) => void
  onAdd: () => void
  onGroupChange?: () => void
  onOpenTabs: () => void
}) {
  const { t } = useI18n()
  const [group, setGroup] = useViewState<'human' | 'agent'>('browser.strip.group', tabs.find(tab => tab.id === active)?.origin || 'agent')
  useEffect(() => { const selected = tabs.find(tab => tab.id === active); if (selected) setGroup(selected.origin || 'agent') }, [active, tabs.find(tab => tab.id === active)?.origin])
  const recent = useViewRef<Partial<Record<'human' | 'agent', string>>>('browser.strip.recent', {})
  useEffect(() => { const selected = tabs.find(tab => tab.id === active); if (selected) recent.current = { ...recent.current, [selected.origin || 'agent']: selected.id } }, [active, tabs.find(tab => tab.id === active)?.origin])
  const grouped = tabs.filter(tab => (tab.origin || 'agent') === group)
  const sleepingIds = sleepingTabCloseTargets(grouped, pinned, active)
  const groups = <Segmented aria-label={t('browser.groups')} value={group} onChange={value => { onGroupChange?.(); setGroup(value as 'human' | 'agent'); const first = tabs.find(tab => tab.id === recent.current[value as 'human' | 'agent'] && (tab.origin || 'agent') === value) || tabs.find(tab => (tab.origin || 'agent') === value); if (first) onSelect(first.id) }}
    options={(['human', 'agent'] as const).map(origin => ({ value: origin, label: t('browser.groupCount', { group: t(`browser.group.${origin}`), count: tabs.filter(tab => (tab.origin || 'agent') === origin).length }) }))} />
  return (
    // 空白处双击新建：浏览器通用手势
    <div className="mc-tabs" onDoubleClick={(e) => { if (e.target === e.currentTarget) onAdd() }}>
      <div className="mc-tabs-strip">
        {!grouped.length && <span className="mc-tab-empty-inline">{t('browser.noPages')}</span>}
        {grouped.map((tb, i) => {
          const on = tb.id === active || (!active && i === 0)
          const order = grouped.map((item) => item.id)
          const targets = (scope: 'others' | 'left' | 'right') => tabCloseTargets(order, pinned, tb.id, scope)
          return (
            <Dropdown key={tb.id} trigger={['contextMenu']} menu={{ onClick: ({ domEvent }) => domEvent.stopPropagation(), items: [
              { key: 'pin', label: t(pinned.has(tb.id) ? 'tabs.unpin' : 'tabs.pin'), onClick: () => onPin(tb.id) },
              { key: 'creator', disabled: true, label: t('browser.createdBy', { creator: t(`browser.group.${tb.createdBy || tb.origin || 'agent'}`) }) },
              ...((tb.lastSessionId || tb.ownerSessionId) ? [{ key: 'sessionOwner', disabled: true, label: t('deviceScreen.sessionOwner', { session: tb.lastSessionId || tb.ownerSessionId || '' }) }] : []),
              ...(onOrigin ? [{ key: 'origin', label: t(tb.origin === 'human' ? 'browser.moveToAgent' : 'browser.moveToHuman'), onClick: () => onOrigin(tb.id, tb.origin === 'human' ? 'agent' : 'human') }] : []),
              { type: 'divider' },
              { key: 'close', label: t('common.close'), onClick: () => onClose(tb.id) },
              { key: 'others', label: t('tabs.closeOthers'), disabled: !targets('others').length, onClick: () => onCloseMany(targets('others')) },
              { key: 'right', label: t('tabs.closeRight'), disabled: !targets('right').length, onClick: () => onCloseMany(targets('right')) },
              { key: 'left', label: t('tabs.closeLeft'), disabled: !targets('left').length, onClick: () => onCloseMany(targets('left')) },
              { key: 'sleeping', label: t('browser.closeSleepingTabs'), disabled: !sleepingIds.length, onClick: () => onCloseMany(sleepingIds) },
            ] }}><div className={`mc-tab${on ? ' is-on' : ''}${pinned.has(tb.id) ? ' pinned' : ''}`} title={`${label(tb)} · ${tb.url}`}
              // 中键关闭：跟真浏览器一致
              onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); onClose(tb.id) } }}>
              <button type="button" className="mc-tab-select" aria-label={label(tb)} onClick={() => onSelect(tb.id)}>
              <span className="mc-tab-fav" aria-hidden>{pinned.has(tb.id) && <GlobeIcon size={14} />}</span>
              <span className="mc-tab-t">{label(tb)}{tb.sleeping && <span className="mc-tab-sleep">{t('browser.sleeping')}</span>}</span>
              </button>
              <button type="button" className="mc-tab-x" aria-label={t('common.close')}
                onClick={(e) => { e.stopPropagation(); onClose(tb.id) }}
                onMouseDown={(e) => e.stopPropagation()}>
                <CloseIcon size={12} />
              </button>
            </div></Dropdown>
          )
        })}
        <button type="button" className="mc-ib mc-tab-add" title={t('browser.newHumanTab')} aria-label={t('browser.newHumanTab')}
          onClick={onAdd}><PlusIcon size={14} /></button>
      </div>
      <div className="mc-tabs-end">
        <span className="mc-tab-groups">{groups}</span>
        <button type="button" className="mc-tab-directory-trigger" onClick={onOpenTabs} aria-label={t('browser.allPages')}>
          <TabsIcon size={15} /><span>{t('browser.allPages')}</span>
        </button>
      </div>
    </div>
  )
}

/** 分组固定在返回栏下，页面列表独立滚动。 */
export function TabSheet({ open, tabs, active, pinned, onClose, onSelect, onCloseTab, onCloseMany, onPin, onOrigin, onAdd, compact = true }: {
  compact?: boolean
  open: boolean
  tabs: TabInfo[]
  active: string
  pinned: ReadonlySet<string>
  onClose: () => void
  onSelect: (id: string) => void
  onCloseTab: (id: string) => void
  onCloseMany: (ids: string[]) => void | Promise<void>
  onOrigin?: (id: string, origin: 'human' | 'agent') => void
  onPin: (id: string) => void
  onAdd: () => void
}) {
  const { t } = useI18n()
  const [group, setGroup] = useViewState<'all' | 'human' | 'agent'>('browser.directory.group', 'all')
  const [query, setQuery] = useViewState('browser.directory.query', '')
  const [closingSleeping, setClosingSleeping] = useState(false)
  const directoryRef = useRef<HTMLElement>(null)
  useEffect(() => {
    if (!open || compact) return
    const previous = document.activeElement as HTMLElement | null
    directoryRef.current?.querySelector<HTMLInputElement>('input')?.focus({ preventScroll: true })
    return () => { if (previous?.isConnected) previous.focus({ preventScroll: true }) }
  }, [open, compact])
  const wasOpen = useRef(open)
  useEffect(() => { if (open && !wasOpen.current) { setGroup('all'); setQuery('') }; wasOpen.current = open }, [open])
  const grouped = tabs.filter(tab => (group === 'all' || (tab.origin || 'agent') === group) && `${label(tab)} ${tab.url}`.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase()))
  const sleepingIds = sleepingTabCloseTargets(grouped, pinned, active)
  const closeSleeping = async () => {
    if (!sleepingIds.length || closingSleeping) return
    setClosingSleeping(true)
    try {
      await onCloseMany(sleepingIds)
    } finally {
      setClosingSleeping(false)
    }
  }
  const groups = <Segmented aria-label={t('browser.groups')} value={group} onChange={value => setGroup(value as typeof group)}
    options={['all', 'human', 'agent'].map(origin => ({ value: origin, label: origin === 'all' ? t('common.all') : t(`browser.group.${origin}`) }))} />
  if (!open) return null
  const content = (
      <ConfigProvider getPopupContainer={trigger => trigger?.closest('[data-browser-directory]') as HTMLElement || document.body}>
      <div className="mc-tab-directory-controls">
        <Input allowClear placeholder={t('browser.searchPages')} aria-label={t('browser.searchPages')}
          value={query} onChange={event => setQuery(event.target.value)} />
        <div className="mc-tab-directory-bar">
          <div className="mc-tab-groups">{groups}</div>
          {sleepingIds.length > 0 && (
            <button
              type="button"
              className="tt-act danger mc-tab-close-sleeping"
              disabled={closingSleeping}
              onClick={() => void closeSleeping()}
            >
              <CloseIcon size={12} />
              <span>{t('browser.closeSleeping', { count: sleepingIds.length })}</span>
            </button>
          )}
        </div>
      </div>
      <div className="mc-tab-list">
      {(['human', 'agent'] as const).map(origin => {
        const members = grouped.filter(tab => (tab.origin || 'agent') === origin)
        if (!members.length) return null
        return <section key={origin} aria-label={t(`browser.group.${origin}`)}>
        <h3 className="mc-tab-group-title">{t('browser.groupCount', { group: t(`browser.group.${origin}`), count: members.length })}</h3>
      {members.map(tb => {
        const on = tb.id === active
        const order = members.map((item) => item.id)
        const targets = (scope: 'others' | 'left' | 'right') => tabCloseTargets(order, pinned, tb.id, scope)
        return (
          <div key={tb.id} className={`mc-tabcard${on ? ' is-on' : ''}`}>
            <button type="button" className="mc-tabcard-select" onClick={() => onSelect(tb.id)} aria-label={label(tb)}>
            <span className="mc-tabcard-fav" aria-hidden><GlobeIcon size={14} /></span>
            <span className="mc-tabcard-meta">
              <span className="t">{label(tb)}{tb.sleeping && <span className="mc-tab-sleep">{t('browser.sleeping')}</span>}</span>
              <span className="u" title={tb.url}>{splitUrl(tb.url).host || tb.url}</span>
            </span>
            </button>
            <Dropdown trigger={['click']} menu={{ onClick: ({ domEvent }) => domEvent.stopPropagation(), items: [
              { key: 'pin', label: t(pinned.has(tb.id) ? 'tabs.unpin' : 'tabs.pin'), onClick: () => onPin(tb.id) },
              { key: 'creator', disabled: true, label: t('browser.createdBy', { creator: t(`browser.group.${tb.createdBy || tb.origin || 'agent'}`) }) },
              ...((tb.lastSessionId || tb.ownerSessionId) ? [{ key: 'sessionOwner', disabled: true, label: t('deviceScreen.sessionOwner', { session: tb.lastSessionId || tb.ownerSessionId || '' }) }] : []),
              ...(onOrigin ? [{ key: 'origin', label: t(tb.origin === 'human' ? 'browser.moveToAgent' : 'browser.moveToHuman'), onClick: () => onOrigin(tb.id, tb.origin === 'human' ? 'agent' : 'human') }] : []),
              { type: 'divider' },
              { key: 'close', label: t('common.close'), onClick: () => onCloseTab(tb.id) },
              { key: 'others', label: t('tabs.closeOthers'), disabled: !targets('others').length, onClick: () => onCloseMany(targets('others')) },
              { key: 'right', label: t('tabs.closeRight'), disabled: !targets('right').length, onClick: () => onCloseMany(targets('right')) },
              { key: 'left', label: t('tabs.closeLeft'), disabled: !targets('left').length, onClick: () => onCloseMany(targets('left')) },
            ] }}><button type="button" className="mc-ib" aria-label={t('common.more')}
              onClick={(e) => e.stopPropagation()}><MoreIcon size={15} /></button></Dropdown>
            <button type="button" className="mc-ib" aria-label={t('common.close')}
              onClick={(e) => { e.stopPropagation(); onCloseTab(tb.id) }}><CloseIcon size={13} /></button>
          </div>
        )
      })}
      </section>})}
      {!grouped.length && <div className="mc-tab-empty">{t(query.trim() ? 'browser.noMatchingPages' : 'browser.noPages')}</div>}
      <button type="button" className="mc-newtab" onClick={onAdd}>
        <PlusIcon size={14} />{t('browser.newHumanTab')}
      </button>
      </div>
      </ConfigProvider>
  )
  return compact ? (
    <MobileSubPage title={t('browser.allPages')} dialogLabel={t('browser.allPages')} onBack={onClose} search={false}>
      <div className="mc-tab-directory-content" data-browser-directory>{content}</div>
    </MobileSubPage>
  ) : (
    <aside ref={directoryRef} className="mc-tab-directory" data-browser-directory aria-label={t('browser.allPages')} onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); onClose() } }}>
      <div className="mc-tab-directory-head"><strong>{t('browser.allPages')}</strong>
        <button type="button" className="mc-ib" onClick={onClose} aria-label={t('common.close')}><CloseIcon size={16} /></button>
      </div>
      {content}
    </aside>
  )
}
