import { ArchiveIcon, ChevronRight } from '../../../icons'
import { useI18n } from '../../../i18n'
import type { AgentSnapshot } from '../workspace/agent-protocol'

export default function AgentCompactionStatus({ value, onOpen }: { value: AgentSnapshot['compaction']; onOpen: () => void }) {
  const { t } = useI18n()
  // 没压缩必要既不是进展也不是待办：常驻一条「当前对话不需要压缩」只是噪音。
  // 上下文面板仍可从「+」菜单或 /status 打开，压缩结果照旧在面板里可见。
  if (!value || value.state === 'skipped') return null
  const active = ['queued', 'running', 'started'].includes(value.state)
  const state = ['completed', 'cancelled', 'failed', 'skipped'].includes(value.state) ? value.state : 'unknown'
  return <div className="agent-compaction-status" role="status" data-state={value.state}>
    <button type="button" onClick={onOpen}>
      <ArchiveIcon size={16} /><span>{t(active ? 'agent.compacting' : 'agent.compaction.' + state)}</span>
      <small>{t('agent.context.view')}</small><ChevronRight size={16} />
    </button>
  </div>
}
