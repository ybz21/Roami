import { ChatShell } from './ChatShell'
import { ChatMessage, CODEX_ACCENT } from './Message'
import { useTranscript } from './useTranscript'
import { useI18n } from '../../i18n'

export default function AntigravityChat({ name, identity, active }: { name: string; identity: string; active: boolean }) {
  const { t } = useI18n()
  const { msgs, err, hasEarlier, loadEarlier, resolvedFile } = useTranscript(name, undefined, 'antigravity-transcript', { identity, active })
  return <ChatShell name={name} sessionIdentity={identity} agent="antigravity" accent={CODEX_ACCENT} readOnly placeholder=""
    messages={msgs} error={err ? t('chat.antigravityHistoryUnavailable') : undefined} active={active}
    emptyHint={resolvedFile !== undefined && !msgs.length ? t('chat.noTranscriptYet') : undefined}
    hasEarlier={hasEarlier} onLoadEarlier={loadEarlier}
    renderMessage={(message, index) => <ChatMessage key={message.id || index} m={message} results={{}} side="antigravity" allowImages={false} />} />
}
