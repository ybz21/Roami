import { memo, useMemo } from 'react'
import { ChatShell } from './ChatShell'
import { Typing } from './blocks'
import { ChatMessage, CODEX_ACCENT } from './Message'
import { useTranscript, pairToolResults } from './useTranscript'
import { buildTaskIndex } from './tasks'
import { toAgentStatus } from './status'
import { deriveFromMessages } from './status-derive'
import { useSessionLabel } from '../sessions/session-label'
import { useI18n } from '../../i18n'

export default memo(function AntigravityChat({ name, identity, sessionIdentity, onOpenFile, onOpenGit, active, onSend }: {
  name: string
  identity: string
  sessionIdentity?: string
  onOpenFile?: (path: string, line?: number) => void
  onOpenGit?: () => void
  active?: boolean
  onSend?: (text: string) => Promise<void>
}) {
  const { t } = useI18n()
  const label = useSessionLabel(name)
  const { msgs, err, status: raw, hasEarlier, loadEarlier, refresh, resolvedFile, serverPending } = useTranscript(name, undefined, 'antigravity-transcript', { identity, active })
  const { results, view } = useMemo(() => pairToolResults(msgs), [msgs])
  const tasks = useMemo(() => buildTaskIndex(view, results), [view, results])
  const derived = useMemo(() => deriveFromMessages(view, results), [view, results])
  const status = useMemo(() => ({ ...toAgentStatus(raw, tasks), errors: derived.errors, elapsed: derived.elapsed }), [raw, tasks, derived])
  const unavailable = err === 'ANTIGRAVITY_TRANSCRIPT_PERMISSIONS'
    ? t('chat.antigravityHistoryPermissions')
    : err ? t('chat.antigravityHistoryUnavailable') : undefined

  return (
    <ChatShell
      name={name}
      sessionIdentity={sessionIdentity}
      agent="antigravity"
      accent={CODEX_ACCENT}
      placeholder={t('chat.sendTo', { name: label })}
      messages={view}
      results={results}
      onOpenFile={onOpenFile}
      onOpenGit={onOpenGit}
      tasks={tasks}
      status={status}
      lastErrorId={derived.lastErrorId}
      active={active}
      emptyHint={unavailable ?? (resolvedFile !== undefined ? t('chat.noTranscriptYet') : undefined)}
      hasEarlier={hasEarlier}
      onLoadEarlier={loadEarlier}
      onTranscriptRefresh={refresh}
      renderMessage={(message, index) => <ChatMessage key={message.id || index} m={message} results={results} side="antigravity" allowImages={false} />}
      pending={serverPending ? <Typing color={CODEX_ACCENT} /> : undefined}
      busy={serverPending}
      onSend={onSend}
    />
  )
})
