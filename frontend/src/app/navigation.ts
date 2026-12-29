export const NAV = [
  { key: 'onboarding', labelKey: 'onboarding.title' },
  { key: 'home', labelKey: 'nav.home' },
  { key: 'activity', labelKey: 'agent.overview' },
  { key: 'projects', labelKey: 'nav.projects' },
  { key: 'swarm', labelKey: 'nav.swarm' },
  { key: 'okr', labelKey: 'okr.title' },
  { key: 'files', labelKey: 'nav.files' },
  { key: 'browser', labelKey: 'nav.browser' },
  { key: 'phone', labelKey: 'nav.phone' },
  { key: 'capabilities', labelKey: 'nav.capabilities' },
  { key: 'settings', labelKey: 'nav.env' },
  { key: 'sessions', labelKey: 'nav.sessions' }, // 兼容旧会话页路由；手机归入项目，桌面不列
  { key: 'tools', labelKey: 'nav.groupTools' },
  { key: 'town', labelKey: 'town.shortTitle' },
]

export const NAV_WORKSPACE = ['home', 'projects', 'files']
export const NAV_TOOLS = ['browser', 'phone', 'capabilities']
export const DESKTOP_PAGE_KEYS = new Set(['onboarding', 'home', 'activity', 'projects', 'okr', 'files', 'browser', 'phone', 'capabilities', 'settings', 'sessions', 'swarm', 'hub', 'town'])
export const PAGE_TABS_KEY = 'roam.pageTabs'
export function loadPageTabs(): string[] {
  try {
    const saved = JSON.parse(localStorage.getItem(PAGE_TABS_KEY) || '[]')
    if (Array.isArray(saved)) return Array.from(new Set(saved.map(key => key === 'plugins' ? 'capabilities' : key).filter((key): key is string => typeof key === 'string' && DESKTOP_PAGE_KEYS.has(key))))
  } catch { /* 存储不可用时从当前页开始 */ }
  return []
}

export const MOBILE_NAV_KEYS = ['home', 'projects', 'tools', 'settings']

export const CQ_PAGES = new Set(['projects', 'sessions'])

export function mobileNavRoot(tab: string, route = tab): string {
  if (tab === 'onboarding') { const part = route.split('/')[1]; return part === 'model' || part === 'agents' ? 'tools' : part === 'project' || part === 'task' ? 'projects' : 'home' }
  if (tab === 'activity') return 'home'
  if (['sessions', 'swarm', 'w', 'okr'].includes(tab)) return 'projects'
  if (['install', 'about'].includes(tab)) return 'settings'
  if (['files', 'browser', 'phone', 'capabilities', 'hub'].includes(tab)) return 'tools'
  return tab
}
