import { useState } from 'react'
import { Dropdown } from 'antd'
import { AgentLogo, Disclosure, GearIcon, HashIcon, PlusIcon } from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import type { SwarmMemberChatState } from './swarm-protocol'
import { deriveMemberChatState, type SwarmTeamMember, type SwarmRoleBinding } from './swarm-members'
import { cleanMemberName, mainChatState, shortModelName } from './swarm-chat-model'

function MemberStatusDot({ state, label }: { state: SwarmMemberChatState; label: string }) {
  return <span className="swarm-status-dot" data-chat-state={state} title={label} aria-label={label} />
}

export default function SwarmConversations({
  members,
  retired = [],
  selected,
  mainState,
  archived = false,
  onSelect,
  onSettings,
  onTask,
  onAddMember,
}: {
  members: SwarmTeamMember[]
  historical?: SwarmTeamMember[]
  retired?: SwarmTeamMember[]
  unbound?: SwarmRoleBinding[]
  selected: string
  mainState?: string
  archived?: boolean
  onSelect: (id: string) => void
  onSettings: (id: string) => void
  onTask: (id: string) => void
  onAddMember?: () => void
}) {
  const { t, locale } = useI18n()
  const [context, setContext] = useState('')
  const [retiredOpen, setRetiredOpen] = useState(() => retired.some(member => member.id === selected))

  const mainStatus = mainChatState(mainState)
  const workingCount = (mainStatus === 'working' ? 1 : 0)
    + members.filter(member => (member.chatState ?? deriveMemberChatState(member.state, member.registered)) === 'working').length
  const totalCount = members.length + 1
  const groupSummary = workingCount > 0
    ? t('swarm.chat.groupMembersActive', { count: totalCount, active: workingCount })
    : t('swarm.chat.groupMembers', { count: totalCount })

  const stateText = (state: SwarmMemberChatState) => t(`swarm.chat.memberState.${state}`)

  const renderRow = (
    id: string,
    name: string,
    logoKind: string,
    chatState: SwarmMemberChatState,
    sublabel: string,
    member?: SwarmTeamMember,
  ) => {
    const settingsLabel = t('swarm.workspace.memberSettings', { name })
    const agentKind = isAgentKind(logoKind) ? logoKind : 'native'
    const statusLabel = stateText(chatState)
    return <Dropdown
      key={id}
      trigger={['contextMenu']}
      open={id === context}
      onOpenChange={open => setContext(open ? id : '')}
      autoFocus
      menu={{
        items: [
          { key: 'settings', label: settingsLabel, icon: <GearIcon /> },
          ...(member?.work ? [{ key: 'task', label: t('swarm.managed.openTask') }] : []),
        ],
        onClick: ({ key }) => {
          setContext('')
          if (key === 'settings') onSettings(id)
          else if (member?.work) onTask(member.work.id)
        },
      }}
    >
      <div
        className="swarm-conversation-row"
        data-selected={selected === id}
        data-chat-state={chatState}
        onKeyDown={event => {
          if (event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)) {
            event.preventDefault()
            setContext(id)
          }
          if (event.key === 'Escape') setContext('')
        }}
      >
        <button
          type="button"
          className="swarm-conversation-choice"
          aria-label={name}
          aria-pressed={selected === id}
          onClick={() => onSelect(id)}
        >
          <span className="swarm-member-mark tt-agentmark" aria-hidden="true">
            <AgentLogo kind={agentKind} size={16} />
          </span>
          <span className="swarm-member-copy">
            <span className="swarm-member-topline">
              <strong>{name}</strong>
              <MemberStatusDot state={chatState} label={statusLabel} />
            </span>
            <small>{sublabel}</small>
          </span>
        </button>
        <button
          type="button"
          className="tt-act swarm-icon-action swarm-row-gear"
          aria-label={settingsLabel}
          data-member-settings={id}
          onClick={() => { setContext(''); onSettings(id) }}
        >
          <GearIcon size={14} />
        </button>
      </div>
    </Dropdown>
  }

  const memberRow = (member: SwarmTeamMember) => {
    const chatState = member.chatState ?? deriveMemberChatState(member.state, member.registered)
    const displayName = cleanMemberName(member.name)
    const model = shortModelName(member.model ?? member.registered?.model ?? member.registered?.provider?.model)
    const engine = isAgentKind(member.executor) ? agentName(member.executor) : ''
    const duty = member.duty?.trim() || member.registered?.dutyPreview?.trim() || ''
    const fallback = engine && duty ? `${engine} · ${duty}` : engine || duty || stateText(chatState)
    const sublabel = model || fallback
    return renderRow(member.id, displayName, member.executor, chatState, sublabel, member)
  }

  const retiredCount = new Intl.NumberFormat(locale).format(retired.length)

  return <nav className="swarm-sidebar-shell" aria-label={t('swarm.conversation.list')}>
    <div className="swarm-sidebar-pinned">
      <div className="swarm-conversation-row swarm-channel-row" data-selected={selected === 'group'}>
        <button
          type="button"
          className="swarm-conversation-choice swarm-channel-choice"
          aria-label={t('swarm.managed.tab.chat')}
          aria-pressed={selected === 'group'}
          onClick={() => onSelect('group')}
        >
          <span className="swarm-channel-hash" aria-hidden="true"><HashIcon size={15} /></span>
          <span className="swarm-member-copy">
            <span className="swarm-member-topline">
              <strong>{t('swarm.managed.tab.chat')}</strong>
            </span>
            <small>{groupSummary}</small>
          </span>
        </button>
      </div>
    </div>
    <div className="swarm-conversations" onScroll={() => setContext('')}>
      <div className="swarm-section-label">{t('swarm.conversation.members')}</div>
      {renderRow('main', t('swarm.conversation.main'), 'native', mainStatus, t('swarm.conversation.mainRole'))}
      {members.map(memberRow)}
      {retired.length > 0 && <details
        className="swarm-conversation-retired-group"
        open={retiredOpen || retired.some(member => member.id === selected)}
        onToggle={event => setRetiredOpen(event.currentTarget.open)}
      >
        <summary>
          <Disclosure open={retiredOpen || retired.some(member => member.id === selected)} size={12} />
          <span>{t('swarm.member.retiredCount', { count: retiredCount })}</span>
        </summary>
        <div className="swarm-retired-list">
          {retired.map(memberRow)}
        </div>
      </details>}
    </div>
    {onAddMember && <div className="swarm-sidebar-footer">
      <button
        type="button"
        className="swarm-add-member-btn"
        disabled={archived}
        onClick={onAddMember}
      >
        <PlusIcon size={14} />
        <span>{t('swarm.settings.addMember')}</span>
      </button>
    </div>}
  </nav>
}
