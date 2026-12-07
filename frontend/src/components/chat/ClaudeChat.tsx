// Claude Code 对话面板（容器）：拉转录 → 把 tool_result 按 id 挂回 tool_use → 交给 ChatShell 渲染。
// 消息渲染在 chat/Message（Claude / Codex 共用），工具渲染在 chat/tool-render，外壳在 chat/ChatShell。
import { memo, useMemo } from 'react'
import { ChatShell } from './ChatShell'
import { Typing } from './blocks'
import { ChatMessage } from './Message'
import { useTranscript, hasNativeFinal, isPending, pairToolResults } from './useTranscript'
import { buildTaskIndex } from './tasks'
import { toAgentStatus } from './status'
import { deriveFromMessages } from './status-derive'
import { useSessionLabel } from '../sessions/session-label'
import { useI18n } from '../../i18n'
import { groupClaudeLocalRecords, isClaudeLocalRecord } from './claude-local-records'
import type { NativeMainTurn } from './types'

// memo：父层（TerminalPane）任何 setState 都会重渲，N 个常驻对话不该跟着一起重算
export default memo(function ClaudeChat({ name, sessionIdentity, file, onOpenFile, onOpenGit, active, mainTurn, onSend, onCommand, onShowTerminal, blockedReason }: { name: string; sessionIdentity?: string; file?: string; onOpenFile?: (path: string, line?: number) => void; onOpenGit?: () => void; active?: boolean; mainTurn?: NativeMainTurn | null; blockedReason?: string; onSend?: (text: string) => Promise<void>; onCommand?: (text: string) => Promise<void>; onShowTerminal?: () => void }) {
  const { t } = useI18n()
  const label = useSessionLabel(name)
  const { msgs, err, status: raw, hasEarlier, loadEarlier, refresh, resolvedFile } = useTranscript(name, undefined, 'transcript', { identity: sessionIdentity, active, source: file, busy: mainTurn ? true : undefined })
  const { results, view } = useMemo(() => {
    const paired = pairToolResults(msgs)
    return { ...paired, view: groupClaudeLocalRecords(paired.view) }
  }, [msgs])
  const pending = mainTurn === undefined ? isPending(view.filter(message => !isClaudeLocalRecord(message))) : mainTurn !== null
  const liveOutput = !hasNativeFinal(view, mainTurn?.startedMs)
  // TaskUpdate 只给 {taskId,status}，标题在更早那次 TaskCreate 的结果里 —— 跨消息扫一遍才接得上
  const tasks = useMemo(() => buildTaskIndex(view, results), [view, results])
  // 失败数与时长后端给不了（它只增量扫新行），前端手里是完整消息流，数一遍就有
  const derived = useMemo(() => deriveFromMessages(view), [view])
  const status = useMemo(() => ({ ...toAgentStatus(raw, tasks), errors: derived.errors, elapsed: derived.elapsed }), [raw, tasks, derived])
  const emptyHint = resolvedFile !== undefined && view.length === 0 && !err ? <>
    <span role="status">{t('chat.noTranscriptYet')}</span>
    {onShowTerminal && <button type="button" className="tt-act" onClick={onShowTerminal}>{t('chat.switchToTerminal')}</button>}
  </> : undefined

  return (
    <ChatShell
      emptyHint={emptyHint}
      name={name} sessionIdentity={sessionIdentity} accent="var(--accent)" error={err} onOpenFile={onOpenFile} tasks={tasks} status={status} onOpenGit={onOpenGit} lastErrorId={derived.lastErrorId}
      placeholder={t('chat.sendTo', { name: label })} agent="claude"
      messages={view} results={results} hasEarlier={hasEarlier} onLoadEarlier={loadEarlier} onTranscriptRefresh={refresh}
      renderMessage={(m, i) => <ChatMessage key={m.id || i} m={m} results={results} side="claude" />}
      pending={pending && liveOutput ? <Typing color="var(--accent)" /> : undefined}
      busy={pending} liveOutput={liveOutput} mainTurnId={mainTurn?.id} active={active} onSend={onSend} onCommand={onCommand} blockedReason={blockedReason}
    />
  )
})
