import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { App, Button, Checkbox, Input, Select } from 'antd'
import { api } from '../../api'
import { AgentLogo } from '../../icons'
import { agentName, isAgentKind } from '../../agent-kind'
import { useRegisteredAgents } from '../../agent-registry'
import { useViewState, useWorkspaceStateStore } from '../../view-state'
import type { ViewStateScope } from '../../workspace-state'
import { useI18n } from '../../i18n'
import { usePageEffect } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'
import { SWARM_PROFILE_CHANGED } from './swarm-directory'
import { swarmActionErrorKey } from './swarm-action-error'
import { useAgentData } from '../agent/workspace/useAgentData'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { freeGatewayModel, type GatewayModel, type GatewayModelCatalog } from '../capabilities/gateway/gateway-model-catalog'
import { MODEL_CATALOG_CHANGED } from '../capabilities/models/model-hub-api'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmLogo, SwarmSnapshot } from './swarm-protocol'
import SwarmMark from './SwarmMark'

type MainExecution = {
  conversationId: string
  projectId?: string
  executor: string
  generation: number
  model: string
  modelSelection?: { state: string; model: string }
  reviewRoute?: { revision: number; model: string | null; freeOnly: boolean }
}

const logoOptions: SwarmLogo[] = ['initial', 'broadcast', 'target', 'swarm']

type ModelSelection = { state?: string }
type ModelWrite = { path: string; method: 'PUT' | 'POST'; body: object }
type ModelDraft = { model: string; baseline: string; request?: ModelWrite; awaiting?: boolean }
type PrepareModel = (model: string, allowMetered: boolean) => ModelWrite
type SubmitModel = (request: ModelWrite) => Promise<ModelSelection | undefined>
const awaitingModel = (selection?: { state: string; model: string } | null) =>
  selection && ['pending', 'unconfirmed'].includes(selection.state) ? selection.model : undefined
const failureReason = (cause: unknown) => {
  const error = cause as Error & { status?: number; apiError?: { message?: string; code?: string } }
  return error.apiError?.code || error.apiError?.message || (error.status ? 'HTTP ' + error.status : error.message)
}

export default function SwarmTeamSettings({ data, members, refresh, section = 'all', main = true, children }: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  refresh: () => Promise<void>
  section?: 'all' | 'profile' | 'models'
  main?: boolean
  children?: ReactNode
}) {
  const { t } = useI18n()
  const nameId = useId()
  const logoId = useId()
  const node = useCurrentNodeId()
  const store = useWorkspaceStateStore()
  const modelScope = useMemo(() => store.node(node).child('page', 'swarm', data.id, 'model'), [store, node, data.id])
  const [draftName, setDraftName] = useState<string>()
  const [draftLogo, setDraftLogo] = useState<SwarmLogo>()
  const name = draftName ?? data.name
  const logo = draftLogo ?? data.logo ?? 'initial'
  const [savingProfile, setSavingProfile] = useState(false)
  const [profileError, setProfileError] = useState(false)
  const [includeMetered, setIncludeMetered] = useState(false)
  const projectId = data.target?.projectId ?? (data.scope?.kind === 'project' ? data.scope.projectId : undefined)
  const showModels = section !== 'profile'
  const executionPath = showModels && main && data.mainConversationId
    ? '/agent/conversations/' + encodeURIComponent(data.mainConversationId) + '/execution'
    : null
  const execution = useAgentData<MainExecution>(executionPath, 0, 5000)
  const catalog = useAgentData<GatewayModelCatalog>(showModels ? '/agent/model-gateway/models' : null, 0)
  const refreshCatalog = catalog.refresh
  usePageEffect(() => {
    if (!showModels) return
    window.addEventListener(MODEL_CATALOG_CHANGED, refreshCatalog)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, refreshCatalog)
  }, [refreshCatalog, showModels])
  const swarmPath = '/agent/swarms/' + encodeURIComponent(data.id)
  const mainExecution = execution.value?.conversationId === data.mainConversationId && (!projectId || execution.value?.projectId === projectId)
    ? execution.value : undefined
  const requestProjectId = mainExecution?.projectId ?? projectId
  const mainIdle = ['completed', 'idle', 'failed', 'cancelled', 'interrupted'].includes(data.mainState || '')
  const mainCanChangeModel = mainIdle || (data.mainState === 'queued' && !!data.mainModelWait)
  const models = (catalog.value?.models || []).filter(model => model.configured && model.enabled && !model.gatewayHidden)
  const modelWrite = (path: string, method: 'PUT' | 'POST', body: object): ModelWrite =>
    ({ path, method, body: { ...body, commandKey: crypto.randomUUID() } })
  const submitModel: SubmitModel = async request => {
    if (node !== currentNodeId()) throw new Error('NODE_CHANGED')
    const { data: result } = await api(request.method, request.path, request.body)
    if (node === currentNodeId() && result?.state !== 'pending') {
      execution.refresh()
      void refresh()
    }
    if (result?.state === 'rejected') throw new Error('MODEL_SELECTION_REJECTED')
    return result
  }

  const canSaveProfile = !data.archived && !savingProfile && !!name.trim()
    && (name.trim() !== data.name || logo !== (data.logo ?? 'initial'))
  const saveProfile = async () => {
    setSavingProfile(true)
    setProfileError(false)
    try {
      if (node !== currentNodeId()) throw new Error('NODE_CHANGED')
      await api('PUT', swarmPath + '/profile', { name: name.trim(), logo, expectedRevision: data.revision, commandKey: crypto.randomUUID() })
      if (node !== currentNodeId()) return
      window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
      await refresh()
      setDraftName(undefined)
      setDraftLogo(undefined)
    } catch {
      setProfileError(true)
      if (node === currentNodeId()) void refresh()
    } finally {
      setSavingProfile(false)
    }
  }

  const row = (id: string, type: 'execution' | 'review', label: string, model: string | undefined, baseline: unknown[], enabled: boolean,
    prepare: PrepareModel, executor?: string, pending?: string, readOnly = data.archived,
    unconfirmed?: { onCancel: () => Promise<void>; onReconcile: () => Promise<void> }) => {
    const key = JSON.stringify([id, type])
    return <TeamModelRow key={key} scope={modelScope} draftKey={key} baseline={JSON.stringify([model, ...baseline])}
      {...{ label, model, models, includeMetered, enabled: enabled && !data.archived, readOnly, executor, prepare, submit: submitModel, pending, unconfirmed }} />
  }
  const modelRecoveryActions = (path: string, body: object) => ({
    onCancel: async () => {
      await api('DELETE', path, { ...body, commandKey: crypto.randomUUID() })
      if (node === currentNodeId()) { execution.refresh(); await refresh() }
    },
    onReconcile: async () => {
      await api('POST', path + '/reconcile', { ...body, commandKey: crypto.randomUUID() })
      if (node === currentNodeId()) { execution.refresh(); await refresh() }
    },
  })

  return <div className="swarm-settings">
    {section !== 'models' && <form className="swarm-settings-profile" onSubmit={event => { event.preventDefault(); if (canSaveProfile) void saveProfile() }}>
      <label htmlFor={nameId}>{t('swarm.settings.name')}</label>
      <span className="swarm-settings-name">
        <SwarmMark name={name} logo={logo} />
        <Input id={nameId} value={name} maxLength={100} disabled={data.archived || savingProfile} onChange={event => setDraftName(event.target.value)} />
      </span>
      <label htmlFor={logoId}>{t('swarm.settings.logo')}</label>
      <div className="swarm-settings-logo">
        <Select id={logoId} value={logo} options={logoOptions.map(value => ({ value, label: t(`swarm.settings.logo.${value}`) }))}
          disabled={data.archived || savingProfile} onChange={setDraftLogo} />
        <Button htmlType="submit" loading={savingProfile} disabled={!canSaveProfile}>{t('swarm.settings.save')}</Button>
      </div>
      {profileError && <p className="swarm-note" role="alert">{t('swarm.settings.profileFailed')}</p>}
    </form>}
    {section === 'all' && <SwarmAddMember data={data} refresh={refresh} />}
    {children}
    {(() => {
      const singleMember = section === 'models' && !main && members.length === 1 && members[0].registered ? members[0] : undefined
      const showLiveModels = showModels && (!singleMember || (singleMember.executor === 'claude' && Boolean(singleMember.registered?.provider?.generation)))
      return <>
        {singleMember && <SwarmMemberConfigForm data={data} member={singleMember} models={models} includeMetered={includeMetered} onIncludeMetered={setIncludeMetered} refresh={refresh} />}
        {showLiveModels && <section aria-label={t('swarm.settings.models')}>
          <div className="swarm-settings-section-head">
            <h3>{t('swarm.settings.models')}</h3>
            {!singleMember && <Checkbox checked={includeMetered} onChange={event => setIncludeMetered(event.target.checked)}>{t('swarm.settings.showMetered')}</Checkbox>}
          </div>
          {catalog.failed && <p className="swarm-note" role="alert">{t('modelSelection.failed')} <button className="tt-act" type="button" onClick={catalog.refresh}>{t('agent.retry')}</button></p>}
          {catalog.loading && <p role="status">{t('common.loading')}</p>}
          {execution.failed && <p className="swarm-note" role="alert">{t('swarm.settings.loadFailed')} <button className="tt-act" type="button" onClick={execution.refresh}>{t('agent.retry')}</button></p>}
          {mainExecution && executionPath && <>
            {row('main', 'execution', t('swarm.conversation.main'), mainExecution.model, [mainExecution.conversationId, mainExecution.generation, mainExecution.executor], mainExecution.executor === 'claude' && mainCanChangeModel, (model, allowMetered) =>
              modelWrite(executionPath + '/model', 'POST', { projectId: requestProjectId, model, expectedModel: mainExecution.model, expectedGeneration: mainExecution.generation, allowMetered }), mainExecution.executor,
              awaitingModel(mainExecution.modelSelection), data.archived,
              mainExecution.modelSelection?.state === 'unconfirmed' && !data.archived
                ? modelRecoveryActions(executionPath + '/model', { projectId: requestProjectId, expectedGeneration: mainExecution.generation })
                : undefined)}
            {row('main', 'review', t('swarm.settings.review'), mainExecution.reviewRoute?.model || undefined, [mainExecution.conversationId, mainExecution.generation, mainExecution.reviewRoute?.revision], mainCanChangeModel, (model, allowMetered) =>
              modelWrite(executionPath + '/review-model', 'PUT', { projectId: requestProjectId, model, expectedGeneration: mainExecution.generation, expectedReviewRevision: mainExecution.reviewRoute?.revision || 0, allowMetered }))}
          </>}
          {members.map(member => {
            const work = member.work, registered = member.registered, provider = registered?.provider
            const model = registered?.model || provider?.model
            const running = Boolean(work?.task_id && ['queued', 'preparing', 'running', 'cancelling', 'verifying'].includes(work.state))
            if (!model && registered && member.executor !== 'native') {
              const stopped = !work?.task_id || ['succeeded', 'failed', 'interrupted', 'waiting_user', 'cancelled', 'blocked'].includes(work.state)
              const mainBusy = ['queued', 'running'].includes(data.mainState || '')
              const canMigrate = data.paused && !mainBusy && stopped && !data.archived
              const disabledReason = !data.paused ? 'swarm.settings.pauseRequired' : mainBusy ? 'swarm.settings.mainBusy' : running ? 'swarm.settings.runtimeHint' : !stopped ? 'swarm.workspace.retireBlocked' : ''
              return <div key={member.id}>
                {row(member.id, 'execution', member.name, undefined, ['migration', data.revision, member.executor], canMigrate,
                  next => modelWrite(swarmPath + '/execution-migrations', 'POST', { expectedRevision: data.revision, members: [{ memberId: member.id, executor: member.executor, model: next }] }), member.executor, undefined, data.archived || !canMigrate)}
                {disabledReason && <small className="swarm-note">{t(disabledReason)}</small>}
              </div>
            }
            const mutable = !!(member.executor === 'claude' && work?.task_id && work.revision && work.attempt?.runId
              && provider?.generation && registered?.model && ['succeeded', 'failed', 'interrupted', 'waiting_user', 'cancelled'].includes(work.state))
            const memberModelPath = swarmPath + '/members/' + encodeURIComponent(member.id) + '/model'
            const modelRow = row(member.id, 'execution', member.name, model, [work?.task_id, work?.revision, work?.attempt?.runId, provider?.generation, member.executor], mutable, (next, allowMetered) =>
              modelWrite(memberModelPath, 'POST', {
                model: next, allowMetered, taskId: work!.task_id, expectedGeneration: provider!.generation,
                expectedTaskRevision: work!.revision, expectedRunId: work!.attempt!.runId, expectedModel: registered!.model,
              }), member.executor, awaitingModel(registered?.modelSelection), data.archived,
              registered?.modelSelection?.state === 'unconfirmed' && work?.task_id && !data.archived
                ? modelRecoveryActions(memberModelPath, { taskId: work.task_id, expectedGeneration: provider?.generation || 1 })
                : undefined)
            return <div key={member.id}>
              {modelRow}
              {!data.archived && member.executor === 'claude' && running && <small className="swarm-note">{t('swarm.settings.runtimeHint')}</small>}
            </div>
          })}
        </section>}
      </>
    })()}
  </div>
}

const FALLBACK_CLI_EXECUTORS = ['claude', 'codex', 'antigravity', 'pi', 'opencode'] as const

function useExecutorOptions(enabled = true) {
  const registeredAgents = useRegisteredAgents(enabled)
  return useMemo(() => {
    const cli = registeredAgents.length
      ? registeredAgents.filter(agent => agent.managed !== false).map(agent => ({
        value: agent.kind,
        label: agent.displayName || (agent.kind === 'claude' ? 'Claude Code' : agentName(agent.kind)),
      }))
      : FALLBACK_CLI_EXECUTORS.map(kind => ({
        value: kind,
        label: kind === 'claude' ? 'Claude Code' : agentName(kind),
      }))
    return [...cli, { value: 'native', label: agentName('native') }]
  }, [registeredAgents])
}

function SwarmMemberConfigForm({ data, member, models, includeMetered, onIncludeMetered, refresh }: {
  data: SwarmSnapshot; member: SwarmTeamMember; models: GatewayModel[]; includeMetered: boolean; onIncludeMetered: (checked: boolean) => void; refresh: () => Promise<void>
}) {
  const { t } = useI18n()
  const node = useCurrentNodeId()
  const [loadRegistry, setLoadRegistry] = useState(false)
  const baseExecutorOptions = useExecutorOptions(loadRegistry)
  const executorOptions = useMemo(() => (
    baseExecutorOptions.some(option => option.value === member.executor)
      ? baseExecutorOptions
      : [{ value: member.executor, label: agentName(member.executor) }, ...baseExecutorOptions]
  ), [baseExecutorOptions, member.executor])
  const registered = member.registered!
  const initialName = registered.name
  const initialDuty = member.duty
  const initialExecutor = member.executor
  const initialModel = registered.model || registered.provider?.model || ''
  const [name, setName] = useState(initialName)
  const [duty, setDuty] = useState(initialDuty)
  const [loadedDuty, setLoadedDuty] = useState(initialDuty)
  const [dutyHydrated, setDutyHydrated] = useState(initialDuty.length < 200)
  const [executor, setExecutor] = useState(initialExecutor)
  const [model, setModel] = useState(initialModel)
  const [saving, setSaving] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef<{ payload: string; commandKey: string; revision: number }>()

  useEffect(() => {
    setError('')
    setSaved(false)
  }, [member.id])

  useEffect(() => {
    setName(registered.name)
    setExecutor(member.executor)
    setModel(registered.model || registered.provider?.model || '')
    setDuty(member.duty)
    setLoadedDuty(member.duty)
    setDutyHydrated(member.duty.length < 200)
  }, [member.id, registered.name, member.executor, registered.model, registered.provider?.model, member.duty])

  const hydrateFullDuty = async () => {
    if (dutyHydrated || data.archived) return
    setDutyHydrated(true)
    try {
      const response = await api('GET', `/agent/swarms/${encodeURIComponent(data.id)}/members/${encodeURIComponent(member.id)}`)
      const fullDuty = response.data?.member?.duty
      if (currentNodeId() === node && response.data?.member?.id === member.id && typeof fullDuty === 'string') {
        setLoadedDuty(fullDuty)
        setDuty(current => current === initialDuty ? fullDuty : current)
      }
    } catch { /* keep preview */ }
  }

  const work = member.work
  const executionActive = Boolean(work?.task_id && ['queued', 'preparing', 'running', 'cancelling', 'verifying'].includes(work.state))
  const readOnly = data.archived || member.state === 'retired'
  const modelOptions = useMemo(() => {
    const list = models.filter(entry => includeMetered || freeGatewayModel(entry) || entry.id === initialModel)
      .map(entry => ({ value: entry.id, label: entry.name }))
    if (initialModel && !list.some(entry => entry.value === initialModel)) list.unshift({ value: initialModel, label: initialModel })
    return [{ value: '', label: t('swarm.settings.memberModelDefault') }, ...list]
  }, [models, includeMetered, initialModel, t])

  const dirtyName = name.trim() !== initialName
  const dirtyDuty = duty.trim() !== loadedDuty.trim()
  const dirtyExecutor = executor !== initialExecutor
  const dirtyModel = model !== initialModel
  const dirty = dirtyName || dirtyDuty || dirtyExecutor || dirtyModel
  const valid = Boolean(name.trim() && duty.trim()) && (!executionActive || (!dirtyExecutor && !dirtyModel))

  const save = async () => {
    if (readOnly || saving || !dirty || !valid || currentNodeId() !== node) return
    const patch: Record<string, unknown> = {}
    if (dirtyName) patch.name = name.trim()
    if (dirtyDuty) patch.duty = duty.trim()
    if (dirtyExecutor) patch.executor = executor
    if (dirtyModel) patch.model = model || null
    const payload = JSON.stringify(patch)
    if (!pending.current || pending.current.payload !== payload || pending.current.revision !== data.revision) {
      pending.current = { payload, revision: data.revision, commandKey: crypto.randomUUID() }
    }
    const request = pending.current
    setSaving(true); setError(''); setSaved(false)
    try {
      await api('PATCH', `/agent/swarms/${encodeURIComponent(data.id)}/members/${encodeURIComponent(member.id)}`, {
        expectedRevision: request.revision, commandKey: request.commandKey, ...patch,
      })
      if (currentNodeId() !== node) return
      pending.current = undefined
      setSaved(true)
      await refresh()
    } catch (cause) {
      if (currentNodeId() !== node) return
      const err = cause as { status?: number; apiError?: { code?: string } }
      const mapped = swarmActionErrorKey(err.apiError?.code)
      setError(mapped ? t(mapped) : t('swarm.settings.memberSaveFailed', { reason: failureReason(cause) }))
      if (err.status === 409) { pending.current = undefined; void refresh() }
    } finally { setSaving(false) }
  }

  return <form className="swarm-settings-member-config" aria-label={t('swarm.settings.memberConfig')} onSubmit={event => { event.preventDefault(); void save() }}>
    <div className="swarm-settings-section-head">
      <h3>{t('swarm.settings.memberConfig')}</h3>
      <Checkbox checked={includeMetered} onChange={event => onIncludeMetered(event.target.checked)}>{t('swarm.settings.showMetered')}</Checkbox>
    </div>
    <label>
      {t('swarm.settings.memberName')}
      <Input value={name} maxLength={80} disabled={readOnly || saving} onChange={event => { setName(event.target.value); setSaved(false) }} />
    </label>
    <label>
      {t('swarm.settings.memberDuty')}
      <Input.TextArea value={duty} maxLength={8000} autoSize={{ minRows: 2, maxRows: 6 }} disabled={readOnly || saving}
        onFocus={() => void hydrateFullDuty()} onChange={event => { setDuty(event.target.value); setSaved(false) }} />
    </label>
    <label>
      {t('swarm.settings.executor')}
      <Select aria-label={t('swarm.settings.executor')} value={executor} disabled={readOnly || saving || executionActive}
        options={executorOptions} onFocus={() => setLoadRegistry(true)} onChange={value => { setExecutor(value); setSaved(false) }} />
    </label>
    <label>
      {t('swarm.settings.memberModel')}
      <Select aria-label={t('swarm.settings.memberModel')} value={model} disabled={readOnly || saving || executionActive}
        showSearch optionFilterProp="label" options={modelOptions} onChange={value => { setModel(value || ''); setSaved(false) }} />
    </label>
    {executionActive && !readOnly && <small className="swarm-note">{t('swarm.settings.memberStopToEditExecution')}</small>}
    <Button htmlType="submit" loading={saving} disabled={readOnly || !dirty || !valid}>{t('swarm.settings.save')}</Button>
    {saved && <p className="swarm-note" role="status">{t('swarm.settings.memberSaved')}</p>}
    {error && <p className="swarm-note" role="alert">{error}</p>}
  </form>
}

export function SwarmAddMember({ data, refresh, scope, onAdded }: {
  data: SwarmSnapshot; refresh: () => Promise<void>; scope?: ViewStateScope; onAdded?: (id: string) => void
}) {
  const { t } = useI18n()
  const node = useCurrentNodeId()
  const executorOptions = useExecutorOptions()
  const catalog = useAgentData<GatewayModelCatalog>('/agent/model-gateway/models', 0)
  const modelOptions = useMemo(() => {
    const configured = (catalog.value?.models || []).filter(model => model.configured && model.enabled && !model.gatewayHidden)
    return [{ value: '', label: t('swarm.settings.memberModelDefault') }, ...configured.map(model => ({ value: model.id, label: model.name }))]
  }, [catalog.value?.models, t])
  const [draft, setDraft] = useViewState('swarm.add:' + data.id, { name: '', duty: '', executor: 'claude', model: '' }, {
    scope, policy: value => value.name || value.duty || value.model ? 'draft' : 'view',
  })
  const [adding, setAdding] = useState(false), [error, setError] = useState('')
  const pending = useRef<{ payload: string; commandKey: string; revision: number }>()
  const disabled = data.archived || adding
  const valid = Boolean(draft.name.trim() && draft.duty.trim())
  const add = async () => {
    if (disabled || !valid || currentNodeId() !== node) return
    const member = {
      name: draft.name.trim(), duty: draft.duty.trim(), executor: draft.executor,
      ...(draft.model ? { model: draft.model } : {}),
    }
    const payload = JSON.stringify(member)
    if (!pending.current || pending.current.payload !== payload) pending.current = { payload, revision: data.revision, commandKey: crypto.randomUUID() }
    const request = pending.current
    setAdding(true); setError('')
    try {
      const { data: result } = await api('POST', '/agent/swarms/' + encodeURIComponent(data.id) + '/members', {
        expectedRevision: request.revision, commandKey: request.commandKey, members: [member],
      })
      if (currentNodeId() !== node) return
      pending.current = undefined
      setDraft({ name: '', duty: '', executor: draft.executor, model: '' })
      await refresh()
      if (currentNodeId() === node && result?.id === data.id && result.members?.length === 1 && typeof result.members[0]?.id === 'string') {
        onAdded?.(result.members[0].id)
      }
    } catch (cause) {
      if (currentNodeId() !== node) return
      const err = cause as { status?: number; apiError?: { code?: string } }
      const mapped = swarmActionErrorKey(err.apiError?.code)
      setError(mapped ? t(mapped) : t('swarm.settings.addMemberFailedReason', { reason: failureReason(cause) }))
      if (err.status === 409) { pending.current = undefined; void refresh() }
    } finally { setAdding(false) }
  }

  return <section className="swarm-settings-members" aria-label={t('swarm.settings.addMember')}>
    <form className="swarm-settings-member-form" onSubmit={event => { event.preventDefault(); void add() }}>
      <Input value={draft.name} aria-label={t('swarm.settings.memberName')} placeholder={t('swarm.settings.memberName')} maxLength={80} disabled={disabled} onChange={event => { const name = event.target.value; setDraft(value => ({ ...value, name })) }} />
      <Input.TextArea value={draft.duty} aria-label={t('swarm.settings.memberDuty')} placeholder={t('swarm.settings.memberDuty')} maxLength={8000} autoSize={{ minRows: 2, maxRows: 5 }} disabled={disabled} onChange={event => { const duty = event.target.value; setDraft(value => ({ ...value, duty })) }} />
      <Select aria-label={t('swarm.settings.executor')} value={draft.executor} disabled={disabled} onChange={executor => setDraft(value => ({ ...value, executor }))} options={executorOptions} />
      <Select aria-label={t('swarm.settings.memberModel')} value={draft.model || ''} disabled={disabled} showSearch optionFilterProp="label" onChange={model => setDraft(value => ({ ...value, model: model || '' }))} options={modelOptions} />
      <Button htmlType="submit" loading={adding} disabled={disabled || !valid}>{t('swarm.settings.addMember')}</Button>
    </form>
    {error && <p className="swarm-note" role="alert">{error}</p>}
  </section>
}

function TeamModelRow({ label, model, models, includeMetered, enabled, readOnly, executor, pending, unconfirmed, scope, draftKey, baseline, prepare, submit }: {
  label: string; model?: string; models: GatewayModel[]; includeMetered: boolean; enabled: boolean; readOnly?: boolean; executor?: string; pending?: string
  unconfirmed?: { onCancel: () => Promise<void>; onReconcile: () => Promise<void> }
  scope: ViewStateScope; draftKey: string; baseline: string; prepare: PrepareModel; submit: SubmitModel
}) {
  const { t } = useI18n()
  const { modal } = App.useApp()
  const [draft, setDraft] = useViewState<ModelDraft | null>(draftKey, null, { scope, policy: value => value ? 'draft' : 'view' })
  const [saving, setSaving] = useState(false)
  const [failure, setFailure] = useState('')
  const [paused, setPaused] = useState(false)
  const [checking, setChecking] = useState(false)
  const pendingRef = useRef(pending); pendingRef.current = pending
  const currentBaseline = useRef(baseline); currentBaseline.current = baseline
  const lastPending = useRef(pending)
  const submitRef = useRef(submit); submitRef.current = submit
  const choice = draft?.baseline === baseline ? draft.model : undefined
  const selected = models.find(entry => entry.id === choice)
  const awaiting = Boolean(pending || draft?.awaiting)
  const finish = (submitted: ModelDraft, applied: boolean) => {
    setDraft(current => current === submitted ? applied ? null : { ...current, awaiting: false } : current)
  }
  useEffect(() => {
    if (!pending && draft?.model === model) setDraft(current => current === draft ? null : current)
    if (lastPending.current && !pending) {
      setPaused(false)
      if (!draft?.awaiting) setFailure('')
    }
    lastPending.current = pending
  }, [pending, draft, model, setDraft])
  const check = async (submitted: ModelDraft, signal?: AbortSignal) => {
    try {
      const result = await submitRef.current(submitted.request!)
      if (signal?.aborted || result?.state === 'pending') return
      if (result?.state === 'unconfirmed') { setPaused(true); setFailure('MODEL_SELECTION_UNCONFIRMED'); return }
      if (result?.state !== 'applied') throw new Error(result?.state || 'MODEL_SELECTION_REJECTED')
      finish(submitted, true)
      setPaused(false); setFailure('')
    } catch (cause) {
      if (signal?.aborted) return
      setFailure(failureReason(cause))
      if (pendingRef.current) setPaused(true)
      else finish(submitted, false)
    }
  }
  usePageEffect(() => {
    if (!draft?.request || !draft.awaiting || paused || saving) return
    const poll = pollWhileVisible(signal => check(draft, signal), 2000)
    return poll.stop
  }, [draft, paused, saving])
  const retry = async () => {
    if (!draft?.request || checking) return
    setChecking(true); setFailure('')
    await check(draft)
    setChecking(false)
  }
  const options = models.filter(entry => includeMetered || freeGatewayModel(entry) || entry.id === model)
    .map(entry => ({ value: entry.id, label: entry.name, disabled: !includeMetered && !freeGatewayModel(entry) }))
  if (model && !options.some(entry => entry.value === model)) options.unshift({ value: model, label: model, disabled: true })
  const apply = async (allowMetered: boolean) => {
    if (!draft || !choice || awaiting || saving || currentBaseline.current !== baseline || scope.get(draftKey) !== draft) return
    const request = draft.request ?? prepare(choice, allowMetered)
    const submitted = { ...draft, request, awaiting: true }
    setSaving(true); setFailure(''); setDraft(submitted)
    try {
      const result = await submit(request)
      if (result?.state === 'unconfirmed') { setPaused(true); setFailure('MODEL_SELECTION_UNCONFIRMED') }
      else if (result?.state !== 'pending') finish(submitted, true)
    } catch (cause) {
      finish(submitted, false); setFailure(failureReason(cause))
    } finally { setSaving(false) }
  }
  const commit = () => {
    if (!selected) return
    if (freeGatewayModel(selected)) void apply(false)
    else modal.confirm({ title: t('swarm.settings.meteredTitle'), content: selected.name, onOk: () => apply(true) })
  }
  return <div className="swarm-settings-model">
    <label>
      {isAgentKind(executor) && <AgentLogo kind={executor} />}
      {label}
      <Select aria-label={label} value={pending || (draft?.awaiting ? draft.model : undefined) || choice || model}
        showSearch optionFilterProp="label"
        placeholder={t('swarm.settings.unavailable')} options={options}
        onChange={value => { setFailure(''); setDraft(value === model ? null : { model: value, baseline }) }}
        disabled={readOnly || saving || awaiting || !models.length} />
    </label>
    <Button onClick={commit} loading={saving}
      disabled={!enabled || awaiting || !selected || choice === model || (!includeMetered && !freeGatewayModel(selected))}>{t('swarm.settings.apply')}</Button>
    {draft && !awaiting && !saving && <small>{draft.baseline !== baseline && t('swarm.settings.modelBaselineChanged')}
      <button className="tt-act" type="button" onClick={() => { setDraft(null); setFailure('') }}>{t('common.cancel')}</button></small>}
    {(awaiting || failure) && <small role={failure ? 'alert' : 'status'}>{failure
      ? <>{failure === 'MODEL_SELECTION_UNCONFIRMED' ? t('swarm.settings.modelUnconfirmed') : `${t('swarm.settings.modelFailed')} · ${failure}`}
        {draft?.awaiting && <button className="tt-act" type="button" disabled={checking} onClick={() => void retry()}>{t('agent.retry')}</button>}</>
      : unconfirmed ? t('swarm.settings.modelUnconfirmed') : t('swarm.settings.modelPending')}
      {unconfirmed && <span className="swarm-settings-model-actions">
        <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); void unconfirmed.onReconcile().catch(cause => setFailure(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.reconcileModel')}</button>
        <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); void unconfirmed.onCancel().catch(cause => setFailure(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.cancelModel')}</button>
      </span>}</small>}
  </div>
}
