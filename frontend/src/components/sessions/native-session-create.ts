import { useRef } from 'react'
import { api } from '../../api'
import type { useI18n } from '../../i18n'
import { nodeApi } from '../cluster/node-url'
import { loadAgentCapabilities, startupTemplate, type BriefWhere } from './kickoff-brief'
import { refreshSessionLists } from './native-session-list'
import { lifecycleRequestError } from './session-lifecycle'

export type NativeWorktreeSpec = {
  dir: string
  branch?: string
  base?: string
  remote?: string
  existing?: boolean
}

export type NativeSessionCreateOptions = {
  worktree?: NativeWorktreeSpec
  requestKey?: string
  t?: (key: string, vars?: Record<string, unknown>) => string
  where?: BriefWhere
  autoReview?: boolean
}

async function createWorktree(worktree: NativeWorktreeSpec): Promise<{ path: string; where: BriefWhere }> {
  const created = await api('POST', '/git/worktree', worktree)
  const wtPath = typeof created?.data?.path === 'string' ? created.data.path : ''
  if (!wtPath) throw new Error('WORKTREE_CREATE_FAILED')
  const branch = typeof created?.data?.branch === 'string' && created.data.branch ? created.data.branch : worktree.branch || 'HEAD'
  const base = typeof created?.data?.base === 'string' && created.data.base ? created.data.base : worktree.base || 'HEAD'
  return {
    path: wtPath,
    where: worktree.existing
      ? { kind: 'adopt', path: wtPath, branch, base }
      : { kind: 'new', path: wtPath, branch, base },
  }
}

async function buildStartupPrompt(where: BriefWhere | undefined, options?: NativeSessionCreateOptions): Promise<string> {
  if (!options?.t || !where) return ''
  const capabilities = await loadAgentCapabilities().catch(() => '')
  return startupTemplate(where, '{{SESSION}}', !!options.autoReview, options.t, capabilities)
}

export async function createNativeSession(
  title: string,
  task: string,
  directory: string,
  options?: NativeSessionCreateOptions,
) {
  const route = '/agent/native-sessions'
  const destination = nodeApi(route)
  let targetDir = directory
  let where = options?.where ?? (directory ? { kind: 'plain', path: directory } as BriefWhere : undefined)
  if (options?.worktree) {
    const wt = await createWorktree(options.worktree)
    targetDir = wt.path
    where = wt.where
  }
  const startupPrompt = await buildStartupPrompt(where, options)
  const { data } = await api('POST', route, {
    title: title.slice(0, 80),
    task,
    directory: targetDir || undefined,
    ...(startupPrompt ? { startupPrompt } : {}),
    requestKey: options?.requestKey || crypto.randomUUID(),
  })
  const onCurrentNode = nodeApi(route) === destination
  if (onCurrentNode) refreshSessionLists()
  return { session: data.session as string, onCurrentNode, directory: targetDir }
}

export function useNativeSessionCreate() {
  const request = useRef<{ signature: string; key: string; worktree?: { path: string; where: BriefWhere } } | null>(null)
  return {
    reset: () => { request.current = null },
    create: async (title: string, task: string, directory: string, options?: Omit<NativeSessionCreateOptions, 'requestKey'>) => {
      const route = '/agent/native-sessions'
      const destination = nodeApi(route)
      const signature = JSON.stringify([destination, title.slice(0, 80), task, directory || '', options?.worktree || null, options?.where || null, !!options?.autoReview])
      if (request.current?.signature !== signature) request.current = { signature, key: crypto.randomUUID() }
      const requestKey = request.current.key
      let targetDir = request.current.worktree?.path || directory
      let where = request.current.worktree?.where ?? options?.where
      if (options?.worktree && !request.current.worktree) {
        const wt = await createWorktree(options.worktree)
        request.current.worktree = wt
        targetDir = wt.path
        where = wt.where
      }
      const { session, onCurrentNode } = await createNativeSession(title, task, targetDir, {
        requestKey,
        t: options?.t,
        where,
        autoReview: options?.autoReview,
      })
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
