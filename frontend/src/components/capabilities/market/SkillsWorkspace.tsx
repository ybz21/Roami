import { lazy, Suspense } from 'react'
import { Segmented, Spin } from 'antd'
import { useI18n } from '../../../i18n'
import { CapabilityCatalog } from './CapabilityCatalog'

const CapabilityMarket = lazy(() => import('./CapabilityMarket'))

export type SkillsView = 'installed' | 'market'

export default function SkillsWorkspace({ view, onViewChange }: {
  view: SkillsView
  onViewChange: (next: SkillsView) => void
}) {
  const { t } = useI18n()
  const switcher = <Segmented
    className="tt-skills-switch"
    aria-label={t('capabilities.skills.view')}
    value={view}
    onChange={value => onViewChange(value as SkillsView)}
    options={[
      { value: 'installed', label: t('capabilities.skills.view.installed') },
      { value: 'market', label: t('capabilities.skills.view.market') },
    ]}
  />
  return <div className="tt-skills-workspace">
    {view === 'market'
      ? <Suspense fallback={<Spin />}><CapabilityMarket toolbarLead={switcher} /></Suspense>
      : <CapabilityCatalog kind="skills" toolbarLead={switcher} />}
  </div>
}
