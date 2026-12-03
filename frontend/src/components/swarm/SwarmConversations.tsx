import { useI18n } from '../../i18n'
import { swarmStateToken } from './swarm-protocol'
import { swarmDuplicateIndex, type SwarmTeamMember, type SwarmRoleBinding } from './swarm-members'

export default function SwarmConversations({ members, historical = [], retired = [], unbound = [], selected, onSelect, onRestore }: { members: SwarmTeamMember[]; historical?: SwarmTeamMember[]; retired?: SwarmTeamMember[]; unbound?: SwarmRoleBinding[]; selected: string; onSelect: (id: string) => void; onRestore?: (id: string) => void }) {
  const { t, locale } = useI18n()
  const known = [...members, ...historical]
  const label = (member: SwarmTeamMember) => {
    const duplicate = swarmDuplicateIndex(known, member)
    if (duplicate) return `${member.name} · ${t('swarm.member.duplicate', { index: duplicate })}`
    const derived = /-r(\d+)$/.exec(member.name)
    return derived && known.some(other => other.name === member.name.replace(/-r\d+$/, ''))
      ? `${member.name} · ${t('swarm.member.derived', { round: derived[1] })}`
      : member.name
  }
  const row = (member: SwarmTeamMember) => <button type="button" key={member.id} aria-label={swarmDuplicateIndex(known, member) ? label(member) : member.name} aria-pressed={selected === member.id} onClick={() => onSelect(member.id)}>
    <strong>{label(member)}</strong><small style={{ color: `var(${swarmStateToken(member.state)})` }}>{t(`swarm.managed.state.${member.state}`)}</small>{Boolean(member.roundCount) && <small>{t('swarm.member.roundsHint', { count: new Intl.NumberFormat(locale).format(member.roundCount!) })}</small>}
  </button>
  return <nav className="swarm-conversations" aria-label={t('swarm.conversation.list')}>
    <button type="button" aria-label={t('swarm.managed.tab.chat')} aria-pressed={selected === 'group'} onClick={() => onSelect('group')}><strong>{t('swarm.managed.tab.chat')}</strong><small>{t('swarm.conversation.groupRole')}</small></button>
    <button type="button" aria-label={t('swarm.conversation.main')} aria-pressed={selected === 'main'} onClick={() => onSelect('main')}><strong>{t('swarm.conversation.main')}</strong><small>{t('swarm.conversation.mainRole')}</small></button>
    {Boolean(members.length) && <h3>{t('swarm.conversation.members')}</h3>}
    {members.map(row)}
    {Boolean(retired.length) && <details className="swarm-conversation-retired"><summary>{t('swarm.member.retired')}</summary>{retired.map(member => <div className="swarm-conversation-retired-row" key={member.id}>
      <span>{label(member)}</span>
      {onRestore && <button type="button" className="tt-act ok" onClick={() => onRestore(member.id)}>{t('swarm.member.restore')}</button>}
    </div>)}</details>}
    {Boolean(unbound.length) && <p className="swarm-note">{t('swarm.member.rolesUnbound', { names: new Intl.ListFormat(locale, { style: 'short', type: 'conjunction' }).format(unbound.map(role => role.name)) })}</p>}
    {Boolean(historical.length) && <details className="swarm-conversation-history" open={historical.some(member => member.id === selected) || undefined}><summary>{t('swarm.member.history', { count: new Intl.NumberFormat(locale).format(historical.length) })}</summary>{historical.map(row)}</details>}
  </nav>
}
