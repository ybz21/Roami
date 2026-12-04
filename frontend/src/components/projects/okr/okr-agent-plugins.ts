import { api } from '../../../api'
import { getHashParams } from '../../../route-hash'
import { currentNodeId } from '../../cluster/node-url'
import { loadAgentData } from '../../agent/workspace/agent-data-cache'
import { loadSwarmDirectory } from '../../swarm/swarm-directory'
import { registerNotificationResolver } from '../../agent/workspace/notification-destination'
import { registerAgentFailureMapper } from '../../agent/chat/agent-request-failure'
import type { AgentPreparedMessage, AgentRequestFields } from '../../agent/chat/agent-request-fields'
import type { AgentNotice } from '../../agent/workspace/agent-protocol'
import { prepareOkrContext } from './okr-conversation-context'
import type { Configuration, Workspace } from './okr-workspace'

export type OkrMessageReference = { conversationId: string; branchId: string; messageId: string }

export function readOkrMessageReference(): OkrMessageReference | undefined {
  const params = getHashParams(), conversationId = params.get('okrConversation')
  return conversationId ? { conversationId, branchId: params.get('okrBranch') || '', messageId: params.get('okrMessage') || '' } : undefined
}

export function clearOkrMessageReference() {
  const params = getHashParams()
  for (const key of ['okrConversation', 'okrBranch', 'okrMessage']) params.delete(key)
  history.replaceState(history.state, '', location.hash.split('?')[0] + (params.size ? '?' + params : ''))
  window.dispatchEvent(new HashChangeEvent('hashchange'))
}

type NoticeReference = Pick<AgentNotice, 'conversation_id' | 'branch_id' | 'message_id'>

function referenceDestination(projectId: string, notice: NoticeReference) {
  const params = getHashParams()
  params.set('okrConversation', notice.conversation_id)
  if (notice.branch_id) params.set('okrBranch', notice.branch_id); else params.delete('okrBranch')
  if (notice.message_id) params.set('okrMessage', notice.message_id); else params.delete('okrMessage')
  return '#/okr/' + encodeURIComponent(projectId) + '?' + params
}

async function okrNotificationDestination(notice: NoticeReference, home: string): Promise<string | null> {
  if (notice.conversation_id === home) return null
  const node = currentNodeId()
  const status = await loadAgentData<{ conversationIdentity?: boolean }>('/agent/status', 60000)
  if (node !== currentNodeId()) throw new Error('Node changed')
  if (status.conversationIdentity) {
    const { data: identity } = await api('GET', '/agent/conversations/' + encodeURIComponent(notice.conversation_id) + '/identity')
    if (node !== currentNodeId()) throw new Error('Node changed')
    if (identity.conversationId !== notice.conversation_id) throw new Error('Conversation changed')
    if (identity.kind === 'project_main' && identity.projectId) return referenceDestination(identity.projectId, notice)
    return null
  }
  const teams = (await loadSwarmDirectory()).filter(team => team.mainConversationId === notice.conversation_id)
  if (node !== currentNodeId()) throw new Error('Node changed')
  if (!teams.length) return null
  const projects = new Set(teams.map(team => team.target?.projectId))
  if (projects.size !== 1) throw new Error('Ambiguous message source')
  const projectId = teams[0].target?.projectId
  if (!projectId) return null
  const { data: workspace } = await api('GET', '/projects/' + encodeURIComponent(projectId) + '/okr')
  if (node !== currentNodeId()) throw new Error('Node changed')
  const bound = teams.find(team => team.id === workspace?.swarm && !team.archived)
  if (!bound || workspace.projectId !== projectId) return null
  return referenceDestination(projectId, notice)
}

export function prepareOkrMessage(text: string, draft: Configuration, workspace: Workspace | null, supported: boolean): AgentPreparedMessage {
  const context = prepareOkrContext(text, draft, workspace, supported)
  if (!context) return { payload: text }
  const receipt = context.version === 1 ? { version: context.version, revision: context.revision } : undefined
  return { payload: text, fields: { okrContext: context }, ...(receipt ? { receiptFields: { okrContext: receipt } } : {}) }
}

export function reviveOkrPending(saved: Record<string, unknown>): { fields?: AgentRequestFields; receiptFields?: AgentRequestFields } | undefined {
  if (!saved.okrContext) return undefined
  const context = saved.okrContext as { version?: number; revision?: number }
  return { fields: { okrContext: saved.okrContext }, receiptFields: { okrContext: { version: context.version, revision: context.revision } } }
}

registerNotificationResolver(okrNotificationDestination)
registerAgentFailureMapper((error, t) => {
  const code = error?.apiError?.code || error?.message
  if (code === 'OKR_MESSAGE_CONTEXT_UNSUPPORTED') return t('okr.agentUpgradeRequired')
  if (code === 'OKR_MESSAGE_CONTEXT_TOO_LARGE') return t('okr.chatDraftTooLarge')
  if (code === 'PROJECT_MAIN_MODEL_CONFLICT') return t('okr.mainModelBound')
  if (code === 'PROJECT_MAIN_NATIVE_COMMAND_REQUIRED') return t('okr.nativeCommand')
  return undefined
})
