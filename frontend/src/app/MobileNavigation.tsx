import BackButton from '../components/BackButton'
import { SessionLifecycleInbox } from '../components/sessions/SessionLifecyclePanel'
import { onboardingTitle, onboardingBack } from '../components/onboarding/onboarding-route'
import { ICONS } from '../components/nav-icons'
import { openPalette } from '../components/shell/palette'
import { useI18n } from '../i18n'
import { BellIcon, PlusIcon, SearchIcon, TargetIcon } from '../icons'

import { MOBILE_NAV_KEYS, NAV, mobileNavRoot } from './navigation'
type MobileNavigationProps = {
  tab: string
  route?: string
  go: (route: string) => void
  unread: number
  notifications: () => void
  newTask: () => void
  search: () => void
  openSession?: (name: string) => void
  actionsHost: (element: HTMLSpanElement | null) => void
}
export function MobileTopBar({ tab, route = tab, go, unread, notifications, newTask, search, openSession, actionsHost: setMobileActionsHost }: MobileNavigationProps) {
  const { t } = useI18n()
  const navRoot = mobileNavRoot(tab, route)
  const mobilePrimary = MOBILE_NAV_KEYS.includes(tab) || tab === 'sessions'
  const mobileBack = tab === 'onboarding' ? onboardingBack(route) : tab === 'activity' ? 'home' : tab === 'okr' || tab === 'swarm' ? 'projects' : tab === 'install' || tab === 'about' ? 'settings' : 'tools'
  const mobileTitle = tab === 'onboarding' ? t(onboardingTitle(route)) : tab === 'install' ? t('install.pageTitle')
    : route === 'capabilities/cron' || route.startsWith('capabilities/cron/') ? t('capabilities.tab.cron')
      : tab === 'about' ? t('nav.about')
      : tab === 'sessions' || tab === 'w' ? t('nav.projects')
        : tab === 'hub' ? t('hub.title')
          : t(NAV.find((n) => n.key === tab)?.labelKey || 'nav.home')

  return (
    <header className="tt-mobile-topbar">
      <nav aria-label={t('mobile.nav.top')}>
        {mobilePrimary ? <button type="button" className="tt-mobile-topbar-icon" aria-label={t('nav.home')} onClick={() => go('home')}><img src="/logo-mark.svg" alt="" /></button> : <BackButton className="tt-mobile-topbar-icon" onClick={() => go(mobileBack)} />}
        <strong className="tt-mobile-topbar-title">{mobileTitle}</strong>
        <span className="tt-mobile-topbar-actions">
          {tab === 'home' && <span ref={setMobileActionsHost} className="tt-mobile-page-actions" />}
          {(tab === 'projects' || tab === 'sessions') && <SessionLifecycleInbox compact onOpen={name => { if (openSession) openSession(name); else location.hash = '#/term/' + encodeURIComponent(name) }} />}
          {tab === 'projects' && <button type="button" className="tt-mobile-topbar-icon" aria-label={t('okr.title')} onClick={() => go('okr')}><TargetIcon size={20} /></button>}
          <button type="button" className="tt-mobile-topbar-icon agent-bell" aria-label={t('agent.notifications')} onClick={notifications}><BellIcon size={20} />{!!unread && <span className="agent-badge">{unread > 99 ? '99+' : unread}</span>}</button>
          {mobilePrimary && navRoot === 'projects' && <button type="button" className="tt-mobile-topbar-icon" aria-label={t('mobile.newSession')}
            onClick={() => newTask()}><PlusIcon size={20} /></button>}
          <button type="button" className="tt-mobile-topbar-icon"
            aria-label={t(tab === 'projects' || tab === 'sessions' ? 'mobile.searchSessions' : tab === 'settings' ? 'set.searchPlaceholder' : 'workspace.search')}
            onClick={() => { if (tab === 'projects' || tab === 'sessions' || tab === 'settings') search(); else openPalette() }}>
            <SearchIcon size={20} />
          </button>
        </span>
      </nav>
    </header>
  )
}
export function MobileBottomBar({ tab, route = tab, go, offline }: { tab: string; route?: string; go: (route: string) => void; offline: boolean }) {
  const { t } = useI18n()
  const navRoot = mobileNavRoot(tab, route)
  return (
    <div className="tt-bottomnav">
      {offline && <div className="tt-offline">{t('mobile.offline')}</div>}
      <nav aria-label={t('mobile.nav.bottom')}>
        {MOBILE_NAV_KEYS.map((key) => {
          const n = NAV.find((x) => x.key === key)!
          return (
            <button key={n.key} type="button" onClick={() => go(n.key)} className="tt-bottomnav-btn"
              aria-current={navRoot === n.key ? 'page' : undefined}>
              <span className="ic">{ICONS[n.key]}</span><span>{t(n.labelKey)}</span>
            </button>
          )
        })}
      </nav>
    </div>

  )
}
