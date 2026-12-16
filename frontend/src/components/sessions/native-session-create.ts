import { useRef } from 'react'
import { api } from '../../api'
import type { useI18n } from '../../i18n'
import { nodeApi } from '../cluster/node-url'
import { refreshSessionLists } from './native-session-list'
import { lifecycleRequestError } from './session-lifecycle'

export type NativeWorktreeSpec = {
  dir: string
  branch?: string
  base?: string
  remote?: string
  existing?: boolean
}

export async function createNativeSession(
  title: string,
  task: string,
  directory: string,
  worktree?: NativeWorktreeSpec,
  requestKey?: string,
) {
  const route = '/agent/native-sessions'
  const destination = nodeApi(route)
  let targetDir = directory
  if (worktree) {
    const created = await api('POST', '/git/worktree', worktree)
    const wtPath = typeof created?.data?.path === 'string' ? created.data.path : ''
    if (!wtPath) throw new Error('WORKTREE_CREATE_FAILED')
    targetDir = wtPath
  }
  const { data } = await api('POST', route, {
    title: title.slice(0, 80),
    task,
    directory: targetDir || undefined,
    requestKey: requestKey || crypto.randomUUID(),
  })
  const onCurrentNode = nodeApi(route) === destination
  if (onCurrentNode) refreshSessionLists()
  return { session: data.session as string, onCurrentNode, directory: targetDir }
}

export function useNativeSessionCreate() {
  const request = useRef<{ signature: string; key: string; worktreePath?: string } | null>(null)
  return {
    reset: () => { request.current = null },
    create: async (title: string, task: string, directory: string, worktree?: NativeWorktreeSpec) => {
      const route = '/agent/native-sessions'
      const destination = nodeApi(route)
      const signature = JSON.stringify([destination, title.slice(0, 80), task, directory || '', worktree || null])
      if (request.current?.signature !== signature) request.current = { signature, key: crypto.randomUUID() }
      const requestKey = request.current.key
      let targetDir = request.current.worktreePath || directory
      if (worktree && !request.current.worktreePath) {
        const created = await api('POST', '/git/worktree', worktree)
        const wtPath = typeof created?.data?.path === 'string' ? created.data.path : ''
        if (!wtPath) throw new Error('WORKTREE_CREATE_FAILED')
        request.current.worktreePath = wtPath
        targetDir = wtPath
      }
      const { session, onCurrentNode } = await createNativeSession(title, task, targetDir, undefined, requestKey)
      if (request.current?.key === requestKey) request.current = null
      return { session, onCurrentNode }
    },
  }
}

export function sessionCreateError(error: unknown, t: ReturnType<typeof useI18n>['t']) {
  const failure = error as { apiError?: { code?: string }; message?: string } | null
  switch (failure?.apiError?.code || failure?.message) {
    case 'MODEL_NOT_CONFIGURED': return t('modelSelection.notConfigured')
    case 'MODEL_ROUTE_DISABLED': return t('modelSelection.disabled')
    case 'MODEL_ROLE_REQUIRES_BINDING': return t('agent.models.bindRoles')
    default: return lifecycleRequestError(error, t)
  }
}
