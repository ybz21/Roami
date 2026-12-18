import { Alert, Button, Checkbox, Popconfirm, Switch, Tag } from 'antd'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import BackButton from '../../BackButton'
import { ChevronRight, PencilIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import type { ManagedEntry } from './capability-format'

export type SkillTargetInfo = { id: string; path: string; detected: boolean }
export type SkillInstallState = 'installed' | 'outdated' | 'missing'

export default function InstalledSkillDetail({
  name,
  title,
  sourceLabel,
  description,
  text,
  references = {},
  reference,
  onReference,
  enabled,
  mutable,
  managed,
  saving,
  onToggle,
  onEdit,
  onRemove,
  phone,
  availableTargets,
  installedTargets = {},
  selectedTargets,
  onSelectedTargets,
  installing,
  installNotice,
  installError,
  onInstallSelected,
  onInstallAll,
  onBack,
}: {
  name: string
  title: string
  sourceLabel: string
  description?: string
  text: string
  references?: Record<string, { text: string; version: string }>
  reference: string
  onReference: (next: string) => void
  enabled?: boolean
  mutable?: boolean
  managed?: ManagedEntry
  saving: boolean
  onToggle: (enabled: boolean) => void
  onEdit: () => void
  onRemove: () => void
  phone: boolean
  availableTargets: SkillTargetInfo[]
  installedTargets?: Record<string, SkillInstallState>
  selectedTargets: string[]
  onSelectedTargets: (values: string[]) => void
  installing: boolean
  installNotice: string
  installError: string
  onInstallSelected: () => void
  onInstallAll: () => void
  onBack: () => void
}) {
  const { t } = useI18n()
  const refKeys = Object.keys(references).sort()
  const rawMarkdown = (reference && references[reference]?.text) || text
  const body = rawMarkdown.replace(/^---\n[\s\S]*?\n---\n/, '')
  const installedCount = availableTargets.filter(target => installedTargets[target.id] === 'installed').length

  const installChoices = <>
    <Checkbox.Group
      className="tt-market-targets tt-skill-target-list"
      value={selectedTargets}
      disabled={installing}
      onChange={values => onSelectedTargets(values as string[])}
      options={availableTargets.map(target => {
        const state = installedTargets[target.id] || 'missing'
        const badge = state === 'installed'
          ? t('capabilities.skills.targetInstalled')
          : state === 'outdated'
            ? t('capabilities.skills.targetOutdated')
            : ''
        return {
          value: target.id,
          label: <span className="tt-skill-target-item">
            <span className="tt-capability-target-label">
              <span>{t('capabilities.market.target.' + target.id)}</span>
              {badge && <span className={'tt-capability-target-state ' + state}>{badge}</span>}
            </span>
            {target.path && <span className="tt-skill-target-path">{target.path}</span>}
          </span>,
        }
      })}
    />
    <p className="tt-skill-note">{t('capabilities.market.installHint')}</p>
  </>

  const installButtons = <div className="tt-skill-install-actions">
    <Button type="primary" loading={installing} disabled={!selectedTargets.length || installing} onClick={onInstallSelected}>
      {t('capabilities.market.install')}
    </Button>
    <Button disabled={installing} onClick={onInstallAll}>
      {t('capabilities.skills.installAllAgents')}
    </Button>
  </div>

  const managementActions = (mutable || managed) && <div className="tt-skill-return-actions">
    {mutable && <Switch aria-label={t('agent.capabilities.enable', { name })} checked={enabled} disabled={saving} loading={saving} onChange={onToggle} />}
    {managed && <>
      <Button icon={<PencilIcon size={14} />} disabled={saving} onClick={onEdit}>{t('capabilities.edit')}</Button>
      <Popconfirm title={t('capabilities.removeConfirm', { name: title })} onConfirm={onRemove}>
        <Button danger disabled={saving}>{t('capabilities.remove')}</Button>
      </Popconfirm>
    </>}
  </div>

  return <div className="tt-skill-detail">
    {!phone && <header className="tt-skill-return">
      <BackButton label={t('capabilities.skills.backList')} disabled={installing} onClick={onBack} autoFocus />
      <strong>{title}</strong>
      <Tag>{sourceLabel}</Tag>
      {managementActions}
    </header>}
    <div className="tt-skill-scroll">
      <header className="tt-pagehead tt-skill-hero">
        <div className="ttl">
          <div className="tt-skill-identity">
            <span>{sourceLabel}</span>
            <span>{t('capabilities.skills.syncedRatio', { installed: installedCount, total: availableTargets.length })}</span>
          </div>
          <h2>{title}</h2>
          {description && <p>{description}</p>}
          {phone && managementActions}
        </div>
      </header>
      <div className="tt-skill-columns">
        <main className="tt-skill-content">
          {!!refKeys.length && <div className="tt-capability-references tt-skill-ref-bar" role="group" aria-label={t('capabilities.market.files', { count: refKeys.length + 1 })}>
            <Button type={!reference ? 'primary' : 'default'} aria-pressed={!reference} onClick={() => onReference('')}>{t('agent.capabilities.skillOverview')}</Button>
            {refKeys.map(path => <Button key={path} type={reference === path ? 'primary' : 'default'} aria-pressed={reference === path} onClick={() => onReference(path)}>{path.replace('references/', '')}</Button>)}
          </div>}
          <article className="tt-skill-document">
            <ReactMarkdown remarkPlugins={[remarkGfm]}>{body}</ReactMarkdown>
          </article>
        </main>
        <aside className="tt-skill-sidebar">
          {phone ? <details className="tt-skill-target-picker">
            <summary>
              <ChevronRight size={16} />
              <span>{t('capabilities.market.installTargets')}</span>
              <span className="tt-skill-note">{t('capabilities.market.selectedTargets', { count: selectedTargets.length })}</span>
            </summary>
            {installChoices}
            <Button className="tt-skill-mobile-all" disabled={installing} onClick={onInstallAll}>{t('capabilities.skills.installAllAgents')}</Button>
          </details> : <section className="tt-skill-install">
            <h3>{t('capabilities.market.installTargets')}</h3>
            {installChoices}
            {installButtons}
          </section>}
          {installNotice && !phone && <Alert type="success" message={installNotice} />}
          {installError && !phone && <Alert type="error" message={installError} />}
        </aside>
      </div>
    </div>
    {phone && <footer className="tt-skill-mobile-install">
      {installNotice && <Alert type="success" message={installNotice} />}
      {installError && <Alert type="error" message={installError} />}
      <span>{t('capabilities.market.selectedTargets', { count: selectedTargets.length })}</span>
      <Button type="primary" loading={installing} disabled={!selectedTargets.length || installing} onClick={onInstallSelected}>
        {t('capabilities.market.install')}
      </Button>
    </footer>}
  </div>
}
