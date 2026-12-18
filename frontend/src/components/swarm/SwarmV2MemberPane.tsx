import { useEffect, useState, type ReactNode } from 'react'
import {
  AgentLogo,
  GearIcon,
  PlayIcon,
  WarnIcon,
} from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import BackButton from '../BackButton'
import ExecutorSessionChat from '../chat/ExecutorSessionChat'
import { nodeApi } from '../cluster/node-url'
import type {
  SwarmV2Member,
  SwarmV2Message,
  SwarmV2SessionAction,
} from './swarm-v2-api'
import { formatMemberRuntimeLabel, formatPendingSwitchTarget } from './swarm-v2-models'

type Props = {
  swarmId: string
  teamPaused: boolean
  pauseBusy?: boolean
  onResumeTeam: () => Promise<void> | void
  member: SwarmV2Member
  modelTitleLookup: Map<string, string>
  onControlSession: (memberId: string, action: SwarmV2SessionAction) => Promise<SwarmV2Member>
  onSendDirect: (memberId: string, body: string) => Promise<SwarmV2Message>
  onOpenConfig: (member: SwarmV2Member) => void
  onBack?: () => void
  headerExtra?: ReactNode
}

export default function SwarmV2MemberPane({
  swarmId,
  teamPaused,
  pauseBusy = false,
  onResumeTeam,
  member,
  modelTitleLookup,
  onControlSession,
  onSendDirect,
  onOpenConfig,
  onBack,
  headerExtra,
}: Props) {
  const { t } = useI18n()
  const { phone } = useLayout()

  const isOnline = member.state !== 'offline' && Boolean(member.sessionId)
  const [actionsContainer, setActionsContainer] = useState<HTMLDivElement | null>(null)
  const [busyAction, setBusyAction] = useState<SwarmV2SessionAction | null>(null)
  const [actionError, setActionError] = useState('')

  useEffect(() => {
    setActionError('')
  }, [member.id])

  const handleControl = async (action: SwarmV2SessionAction) => {
    if (busyAction) return
    setBusyAction(action)
    setActionError('')
    try {
      await onControlSession(member.id, action)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setActionError(t('swarm.v2.member.actionFailed', { reason }))
    } finally {
      setBusyAction(null)
    }
  }

  const handleSend = async (text: string) => {
    setActionError('')
    try {
      await onSendDirect(member.id, text)
    } catch (cause) {
      const reason = cause instanceof Error ? cause.message : String(cause)
      setActionError(t('swarm.v2.sendFailed', { reason }))
      throw cause
    }
  }

  const logoKind = isAgentKind(member.executor) ? member.executor : 'native'
  const runtimeLabel = formatMemberRuntimeLabel(member.executor, member.model, modelTitleLookup)
  const stepKey = member.switchStep && member.switchStep >= 1 && member.switchStep <= 4
    ? `swarm.v2.switchStep.${member.switchStep}`
    : ''
  const stateLabel = member.state === 'switching' && stepKey
    ? t('swarm.v2.state.switchingStep', { step: member.switchStep!, label: t(stepKey) })
    : t(`swarm.v2.state.${member.state}`)
  const hasPendingSwitch = Boolean(member.pendingExecutor || member.pendingModel)
  const pendingSwitchTarget = hasPendingSwitch
    ? formatPendingSwitchTarget(member.pendingExecutor, member.pendingModel, member.executor, modelTitleLookup)
    : ''

  return (
    <section className="swarm-v2-member-pane" aria-label={member.name}>
      {!phone && (
        <header className="swarm-v2-header">
          <div className="swarm-v2-header-left">
            {onBack && <BackButton label={t('swarm.v2.backToMembers')} onClick={onBack} />}
            <span className="swarm-v2-av sm" data-state={member.state} aria-hidden="true">
              <AgentLogo kind={logoKind} size={15} />
            </span>
            <h3 className="swarm-v2-header-title">{member.name}</h3>
            {member.role === 'main' && (
              <span className="swarm-v2-role-tag">{t('swarm.v2.role.main')}</span>
            )}
            <span className={`swarm-v2-st-pill ${member.state}`}>
              {stateLabel}
            </span>
            {hasPendingSwitch && (
              <span className="swarm-v2-st-pill switching">
                {t('swarm.v2.state.pendingSwitch', { target: pendingSwitchTarget })}
              </span>
            )}
            <span className="swarm-v2-header-sub">{runtimeLabel}</span>
          </div>

          <div className="swarm-v2-header-actions">
            <div ref={setActionsContainer} className="swarm-v2-session-actions-slot" />
            <button
              type="button"
              className="tt-act"
              onClick={() => onOpenConfig(member)}
            >
              <GearIcon size={14} />
              <span>{t('swarm.v2.member.settings')}</span>
            </button>
            {headerExtra}
          </div>
        </header>
      )}

      {phone && isOnline && (
        <div className="swarm-v2-phone-member-bar">
          <span className={`swarm-v2-st-pill ${member.state}`}>{stateLabel}</span>
          <span className="swarm-v2-header-sub">{runtimeLabel}</span>
          <div ref={setActionsContainer} className="swarm-v2-session-actions-slot" />
        </div>
      )}

      {teamPaused && (
        <div className="swarm-v2-pause-banner" role="status">
          <div className="swarm-v2-pause-banner-inner">
            <span>
              <strong>{t('swarm.v2.pausedBannerTitle')}</strong>
              {t('swarm.v2.pausedBannerDesc')}
            </span>
            <button
              type="button"
              className="tt-act"
              disabled={pauseBusy}
              onClick={() => void onResumeTeam()}
            >
              <PlayIcon size={11} />
              <span>{t('swarm.v2.resumeTeam')}</span>
            </button>
          </div>
        </div>
      )}

      {(member.lastError || actionError) && (
        <div className="swarm-v2-error-banner" role="alert">
          <WarnIcon size={14} />
          <div className="swarm-v2-error-banner-text">
            {member.lastError && (
              <div><strong>{t('swarm.v2.member.lastError')}</strong>: {member.lastError}</div>
            )}
            {actionError && <div>{actionError}</div>}
          </div>
        </div>
      )}

      <div className="swarm-v2-member-body">
        {isOnline ? (
          <ExecutorSessionChat
            key={`${member.id}:${member.sessionId}:${member.executor}`}
            sessionId={member.sessionId}
            executor={member.executor}
            storageKey={`roami.swarm.v2.member.view:${nodeApi(`/v2/swarms/${encodeURIComponent(swarmId)}/members/${encodeURIComponent(member.id)}`)}`}
            actionsContainer={actionsContainer}
            onSend={handleSend}
          />
        ) : (
          <div className="swarm-v2-offline-notice" role="status">
            <p>{t(member.paused ? 'swarm.v2.member.pausedHint' : 'swarm.v2.member.offlineHint')}</p>
            <button
              type="button"
              className="tt-act ok"
              disabled={busyAction !== null}
              onClick={() => void handleControl('start')}
            >
              <PlayIcon size={12} />
              <span>{t('swarm.v2.member.start')}</span>
            </button>
          </div>
        )}
      </div>
    </section>
  )
}
