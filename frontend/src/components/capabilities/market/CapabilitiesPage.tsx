import { lazy, Suspense } from 'react'
import { Select, Spin, Tabs } from 'antd'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import { decodeRouteSegment } from '../../../route-hash'
import { useCurrentNodeId } from '../../cluster/node-url'
import { type AgentKind } from '../../../agent-kind'
import { AgentCatalog } from './AgentCatalog'
import { CapabilityCatalog } from './CapabilityCatalog'
import './capabilities.css'

const PluginsPanel = lazy(() => import('../../plugins/PluginsPanel'))
const CapabilityMarket = lazy(() => import('./CapabilityMarket'))
const CronPage = lazy(() => import('../../cron/CronPage'))
const ModelHub = lazy(() => import('../models/ModelHub'))
const kinds = ['models', 'agents', 'plugins', 'skills', 'mcp', 'cli', 'tools', 'cron', 'markets'] as const
export type CapabilityKind = typeof kinds[number]

export default function CapabilitiesPage({ sub = '', onNav, onLaunchAgent, onOpenSession }: {
  sub?: string; onNav: (route: string) => void; onLaunchAgent?: (kind: AgentKind) => Promise<void>; onOpenSession?: (name: string) => void
}) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const node = useCurrentNodeId()
  const [category, ...rest] = sub.split('/')
  const requested = decodeRouteSegment(category)
  const active = kinds.includes(requested as CapabilityKind) ? requested as CapabilityKind : requested === 'import' ? 'models' : 'agents'
  const content = (kind: CapabilityKind) => {
    switch (kind) {
      case 'models': return <Suspense fallback={<Spin />}><ModelHub sub={requested === 'import' ? 'import' : rest.join('/')} onNav={onNav} /></Suspense>
      case 'agents': {
        const [initialKind, initialSection] = rest.map(decodeRouteSegment)
        return <AgentCatalog initialKind={initialKind} initialSection={initialSection} onSelect={id => onNav('capabilities/agents' + (id ? '/' + id : ''))} onLaunch={onLaunchAgent} />
      }
      case 'plugins': return <Suspense fallback={<Spin />}><PluginsPanel initialId={rest.map(decodeRouteSegment).join('/') || undefined} onSelect={id => onNav('capabilities/plugins' + (id ? '/' + encodeURIComponent(id) : ''))} onOpenCron={() => onNav('capabilities/cron')} /></Suspense>
      case 'cron': return <Suspense fallback={<Spin />}><CronPage path={rest} onNav={onNav} onOpenSession={onOpenSession} /></Suspense>
      case 'markets': return <Suspense fallback={<Spin />}><CapabilityMarket /></Suspense>
      default: return <CapabilityCatalog kind={kind} />
    }
  }
  if (phone && active === 'cron') return content('cron')
  return <div className="tt-capabilities" key={node || 'local'}>
    {!phone && <div className="tt-pagehead"><div className="ttl"><h2>{t('nav.capabilities')}</h2></div></div>}
    {phone ? <><div className="tt-capability-mobile-category"><Select virtual={false} classNames={{ popup: { root: 'tt-capability-select-popup' } }} aria-label={t('nav.capabilities')} value={active} options={kinds.map(kind => ({ value: kind, label: t('capabilities.tab.' + kind) }))} onChange={kind => onNav('capabilities/' + kind)} /></div><div className="tt-capability-mobile-content">{content(active)}</div></> : <Tabs className="tt-capability-tabs" activeKey={active} onChange={kind => onNav('capabilities/' + kind)} destroyInactiveTabPane items={kinds.map(kind => ({ key: kind, label: t('capabilities.tab.' + kind), children: content(kind) }))} />}
  </div>
}
