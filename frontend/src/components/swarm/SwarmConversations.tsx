import { useState, type ReactNode } from 'react'
import { Dropdown } from 'antd'
import { GearIcon } from '../../icons'
import { useI18n } from '../../i18n'
import { swarmStateToken } from './swarm-protocol'
import { swarmDuplicateIndex, type SwarmTeamMember, type SwarmRoleBinding } from './swarm-members'

export default function SwarmConversations({ members, historical = [], retired = [], unbound = [], selected, onSelect, onSettings, onTask }: {
  members: SwarmTeamMember[]; historical?: SwarmTeamMember[]; retired?: SwarmTeamMember[]; unbound?: SwarmRoleBinding[]
  selected: string; onSelect: (id: string) => void; onSettings: (id: string) => void; onTask: (id: string) => void
}) {
  const { t, locale } = useI18n()
  const [context, setContext] = useState('')
  const known = [...members, ...historical, ...retired]
  const label = (member: SwarmTeamMember) => {
    const duplicate = swarmDuplicateIndex(known, member)
    if (duplicate) return `${member.name} · ${t('swarm.member.duplicate', { index: duplicate })}`
    const derived = /-r(\d+)$/.exec(member.name)
    return derived && known.some(other => other.name === member.name.replace(/-r\d+$/, ''))
      ? `${member.name} · ${t('swarm.member.derived', { round: derived[1] })}`
      : member.name
  }
  const row = (id: string, name: string, hint: ReactNode, member?: SwarmTeamMember) => {
    const settings = t('swarm.workspace.memberSettings', { name })
    return <Dropdown key={id} trigger={['contextMenu']} open={id === context} onOpenChange={open => setContext(open ? id : '')}
      autoFocus menu={{ items: [
        { key: 'settings', label: settings, icon: <GearIcon /> },
        ...(member?.work ? [{ key: 'task', label: t('swarm.managed.openTask') }] : []),
      ], onClick: ({ key }) => { setContext(''); if (key === 'settings') onSettings(id); else if (member?.work) onTask(member.work.id) } }}>
      <div className="swarm-conversation-row" data-selected={selected === id} onKeyDown={event => {
        if (event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)) { event.preventDefault(); setContext(id) }
        if (event.key === 'Escape') setContext('')
      }}>
        <button type="button" className="swarm-conversation-choice" aria-label={name} aria-pressed={selected === id} onClick={() => onSelect(id)}><strong>{name}</strong><small>{hint}</small></button>
        <button type="button" className="tt-act swarm-icon-action" aria-label={settings} data-member-settings={id} onClick={() => { setContext(''); onSettings(id) }}><GearIcon /></button>
      </div>
    </Dropdown>
  }
  const memberRow = (member: SwarmTeamMember) => row(member.id, label(member),
    <>
      <span style={{ color: `var(${swarmStateToken(member.state)})` }}>{t(`swarm.managed.state.${member.state}`)}</span>
      {member.state !== 'retired' && member.registered?.intakePaused && <> · <span>{t('swarm.workspace.intakePausedBadge')}</span></>}
    </>, member)
  return <nav className="swarm-conversations" aria-label={t('swarm.conversation.list')} onScroll={() => setContext('')}>
    <div className="swarm-conversation-row" data-selected={selected === 'group'}>
      <button type="button" className="swarm-conversation-choice" aria-label={t('swarm.managed.tab.chat')} aria-pressed={selected === 'group'} onClick={() => onSelect('group')}><strong>{t('swarm.managed.tab.chat')}</strong><small>{t('swarm.conversation.groupRole')}</small></button>
    </div>
    {row('main', t('swarm.conversation.main'), t('swarm.conversation.mainRole'))}
    {Boolean(members.length) && <h3>{t('swarm.conversation.members')}</h3>}
    {members.map(memberRow)}
    {Boolean(retired.length) && <details className="swarm-conversation-history" open={retired.some(member => member.id === selected) || undefined}><summary>{t('swarm.member.retired')}</summary>{retired.map(memberRow)}</details>}
    {Boolean(unbound.length) && <p className="swarm-note">{t('swarm.member.rolesUnbound', { names: new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(unbound.map(role => role.name)) })}</p>}
    {Boolean(historical.length) && <details className="swarm-conversation-history" open={historical.some(member => member.id === selected) || undefined}><summary>{t('swarm.member.history', { count: new Intl.NumberFormat(locale).format(historical.length) })}</summary>{historical.map(memberRow)}</details>}
  </nav>
}
