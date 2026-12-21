import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { hasRenderedChat, useAgentKindInventory } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { nodeApi } from '../cluster/node-url'
import Term from '../terminal/Terminal'
import AgentViewToggle from '../terminal/AgentViewToggle'
import AntigravityChat from './AntigravityChat'
import ClaudeChat from './ClaudeChat'
import CodexChat from './CodexChat'
import MCodeChat from './MCodeChat'
import OpenCodeChat from './OpenCodeChat'
import PiChat from './PiChat'
import { useSessionViewMode } from './session-view-mode'
import type { NativeMainTurn } from './types'
import './executor-session-chat.css'

export default function ExecutorSessionChat({ sessionId, sessionIdentity, executor, storageKey, mainTurn, onSend, onCommand, onSession, blockedReason, actionsContainer, extraActions, terminalOnly = false }: {
  sessionId: string; sessionIdentity?: string; executor: string; storageKey?: string; mainTurn?: NativeMainTurn | null
  blockedReason?: string; actionsContainer?: HTMLElement | null; extraActions?: ReactNode; terminalOnly?: boolean
  onSend: (text: string) => Promise<void>; onCommand?: (text: string) => Promise<void>; onSession?: (id: string) => void
}) {
  const { t } = useI18n()
  const inventory = useAgentKindInventory(!terminalOnly && (executor === 'antigravity' || executor === 'mcode'))
  const antigravityIdentity = !terminalOnly && executor === 'antigravity' ? inventory.value.antigravityChat?.[sessionId] : undefined
  const mcodeIdentity = !terminalOnly && executor === 'mcode' ? inventory.value.mcodeChat?.[sessionId] : undefined
  const canRenderChat = !terminalOnly && (hasRenderedChat(executor) || !!antigravityIdentity || !!mcodeIdentity)
  const viewKey = storageKey || 'roami.executor.view:' + nodeApi('/sessions/' + encodeURIComponent(sessionId))
  const [globalViewMode, setGlobalViewMode] = useSessionViewMode()
  const wantsChat = () => {
    if (globalViewMode !== null) return globalViewMode === 'chat'
    try { return localStorage.getItem(viewKey) !== 'terminal' } catch { return true }
  }
  const [chat, setChat] = useState(() => canRenderChat && wantsChat())
  const [terminalOpened, setTerminalOpened] = useState(() => terminalOnly || !chat)
  const showChat = canRenderChat && chat
  useEffect(() => {
    if (!canRenderChat) { setChat(false); setTerminalOpened(true); return }
    if (globalViewMode !== null) {
      const next = globalViewMode === 'chat'
      setChat(next)
      if (!next) setTerminalOpened(true)
      return
    }
    if ((antigravityIdentity || mcodeIdentity) && wantsChat()) setChat(true)
  }, [canRenderChat, antigravityIdentity, mcodeIdentity, globalViewMode]) // eslint-disable-line react-hooks/exhaustive-deps
  const selectView = useCallback((rendered: boolean) => {
    setChat(rendered)
    if (!rendered) setTerminalOpened(true)
    const disclosure = actionsContainer?.closest('details')
    if (disclosure) disclosure.open = false
    const mode = rendered ? 'chat' : 'terminal'
    setGlobalViewMode(mode)
    try { localStorage.setItem(viewKey, mode) } catch { /* Retain the current view without storage. */ }
  }, [actionsContainer, setGlobalViewMode, viewKey])
  const showTerminal = useCallback(() => selectView(false), [selectView])
  const actions = <div className="executor-session-actions">
      {canRenderChat && <AgentViewToggle agent={executor} chat={showChat} onToggle={() => selectView(!showChat)} />}
      {executor === 'antigravity' && inventory.loaded && !canRenderChat && <span className="tt-terminal-only" role="status">{t('chat.antigravityTerminalOnly')}</span>}
      {onSession && <button type="button" className="tt-act" onClick={() => onSession(sessionId)}>{t('agent.openSession')}</button>}
      {extraActions}
    </div>
  return <div className="executor-session-chat">
    {actionsContainer === undefined ? actions : actionsContainer && createPortal(actions, actionsContainer)}
    <div className="executor-session-view">
      {(terminalOpened || !canRenderChat) && <div className="executor-session-terminal" style={{ visibility: showChat ? 'hidden' : 'inherit', pointerEvents: showChat ? 'none' : 'inherit' }} aria-hidden={showChat}>
        <Term name={sessionId} fontSize={Number.parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--fs-sm')) || 13} active={!showChat} restore={false} />
      </div>}
      {showChat && (executor === 'antigravity' && antigravityIdentity
        ? <AntigravityChat name={sessionId} identity={antigravityIdentity} sessionIdentity={sessionIdentity} active onSend={onSend} />
        : executor === 'codex' ? <CodexChat name={sessionId} sessionIdentity={sessionIdentity} mainTurn={mainTurn} onSend={onSend} onCommand={onCommand} blockedReason={blockedReason} />
        : executor === 'claude' ? <ClaudeChat name={sessionId} sessionIdentity={sessionIdentity} mainTurn={mainTurn} onSend={onSend} onCommand={onCommand} onShowTerminal={showTerminal} blockedReason={blockedReason} />
        : executor === 'pi' ? <PiChat name={sessionId} sessionIdentity={sessionIdentity} onSend={onSend} />
        : executor === 'mcode' ? <MCodeChat key={mcodeIdentity} name={sessionId} sessionIdentity={sessionIdentity} onSend={onSend} />
        : <OpenCodeChat name={sessionId} sessionIdentity={sessionIdentity} onSend={onSend} />)}
    </div>
  </div>
}
