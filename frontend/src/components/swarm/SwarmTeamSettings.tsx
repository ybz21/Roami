import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { App, Button, Input, Select } from 'antd'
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
import { configuredGatewayModels, directoryModelTitle, freeGatewayModel, isSelectableGatewayModel, prioritizeGatewayModels, type GatewayModel, type GatewayModelCatalog } from '../capabilities/gateway/gateway-model-catalog'
import { MODEL_CATALOG_CHANGED, modelProtocols, type ModelCatalog } from '../capabilities/models/model-hub-api'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmLogo, SwarmSnapshot } from './swarm-protocol'
import SwarmMark from './SwarmMark'

type MainExecution = {
  conversationId: string
  projectId?: string
  executor: string
  generation: number
  model: string
  modelSelection?: { state: string; model: string; commandKey?: string }
  reviewRoute?: { revision: number; model: string | null; freeOnly: boolean }
}

const logoOptions: SwarmLogo[] = ['initial', 'broadcast', 'target', 'swarm']

type ModelSelection = { state?: string }
type ModelWrite = { path: string; method: 'PUT' | 'POST'; body: object }
type ModelDraft = { model: string; baseline: string; request?: ModelWrite; awaiting?: boolean }
type PrepareModel = (model: string, allowMetered: boolean) => ModelWrite
type SubmitModel = (request: ModelWrite) => Promise<ModelSelection | undefined>
type ModelRecovery = { unconfirmed?: boolean; onCancel?: () => Promise<void>; onReconcile?: () => Promise<void> }
const awaitingModel = (selection?: { state: string; model: string } | null) =>
  selection && ['pending', 'unconfirmed'].includes(selection.state) ? selection.model : undefined
const failureReason = (cause: unknown) => {
  const error = cause as Error & { status?: number; apiError?: { message?: string; code?: string } }
  return error.apiError?.code || error.apiError?.message || (error.status ? 'HTTP ' + error.status : error.message)
}

function useSwarmGatewayModels(active: boolean) {
  const catalog = useAgentData<ModelCatalog>(active ? '/agent/model-gateway/catalog' : null, 0)
  const hasCatalog = Boolean(catalog.value && Array.isArray(catalog.value.sources))
  const revision = hasCatalog ? catalog.value!.revision : undefined
  const directoryPath = !active || (catalog.loading && !hasCatalog)
    ? null
    : revision
      ? '/agent/model-gateway/models?revision=' + encodeURIComponent(revision)
      : '/agent/model-gateway/models'
  const directory = useAgentData<GatewayModelCatalog>(directoryPath, 0)
  const refreshCatalog = catalog.refresh
  const refreshDirectory = directory.refresh
  usePageEffect(() => {
    if (!active) return
    const onChanged = () => {
      refreshCatalog()
      if (!revision) refreshDirectory()
    }
    window.addEventListener(MODEL_CATALOG_CHANGED, onChanged)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, onChanged)
  }, [active, revision, refreshCatalog, refreshDirectory])
  const matchedDirectory = revision && directory.value?.revision === revision ? directory.value : undefined
  const models = useMemo(() => {
    if (hasCatalog) {
      return prioritizeGatewayModels(configuredGatewayModels(catalog.value, matchedDirectory).filter(isSelectableGatewayModel))
    }
    return prioritizeGatewayModels((directory.value?.models || []).filter(model =>
      model.configured && model.enabled && !model.gatewayHidden && (!model.protocol || modelProtocols.includes(model.protocol))))
  }, [hasCatalog, catalog.value, matchedDirectory, directory.value])
  const pricingReady = !hasCatalog || Boolean(matchedDirectory) || directory.failed
  return {
    models,
    pricingReady,
    loading: (catalog.loading || directory.loading) && !models.length,
    failed: directory.failed && !models.length,
    refresh: () => { refreshCatalog(); refreshDirectory() },
  }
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
  const projectId = data.target?.projectId ?? (data.scope?.kind === 'project' ? data.scope.projectId : undefined)
  const showModels = section !== 'profile'
  const executionPath = showModels && main && data.mainConversationId
    ? '/agent/conversations/' + encodeURIComponent(data.mainConversationId) + '/execution'
    : null
  const execution = useAgentData<MainExecution>(executionPath, 0, 5000)
  const gatewayModels = useSwarmGatewayModels(showModels)
  const swarmPath = '/agent/swarms/' + encodeURIComponent(data.id)
  const mainExecution = execution.value?.conversationId === data.mainConversationId && (!projectId || execution.value?.projectId === projectId)
    ? execution.value : undefined
  const requestProjectId = mainExecution?.projectId ?? projectId
  const mainIdle = ['completed', 'idle', 'failed', 'cancelled', 'interrupted'].includes(data.mainState || '')
  const mainCanChangeModel = mainIdle || (data.mainState === 'queued' && !!data.mainModelWait)
  const models = gatewayModels.models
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
    recovery?: ModelRecovery) => {
    const key = JSON.stringify([id, type])
    return <TeamModelRow key={key} scope={modelScope} draftKey={key} baseline={JSON.stringify([model, ...baseline])}
      {...{ label, model, models, pricingReady: gatewayModels.pricingReady, enabled: enabled && !data.archived, readOnly, executor, prepare, submit: submitModel, pending, recovery }} />
  }
  const modelRecoveryActions = (
    path: string,
    selection?: { state: string; model: string; commandKey?: string } | null,
    extraQuery?: Record<string, string | undefined>,
  ): ModelRecovery | undefined => {
    if (!selection || !['pending', 'unconfirmed'].includes(selection.state) || !selection.commandKey || data.archived) return undefined
    const params = new URLSearchParams({ commandKey: selection.commandKey })
    for (const [key, value] of Object.entries(extraQuery || {})) {
      if (value) params.set(key, value)
    }
    const query = '?' + params.toString()
    return {
      unconfirmed: selection.state === 'unconfirmed',
      ...(selection.state === 'pending' ? {
        onCancel: async () => {
          if (node !== currentNodeId()) throw new Error('NODE_CHANGED')
          await api('DELETE', path + query)
          if (node === currentNodeId()) { execution.refresh(); await refresh() }
        },
      } : {}),
      ...(selection.state === 'unconfirmed' ? {
        onReconcile: async () => {
          if (node !== currentNodeId()) throw new Error('NODE_CHANGED')
          await api('POST', path + '/reconcile' + query)
          if (node === currentNodeId()) { execution.refresh(); await refresh() }
        },
      } : {}),
    }
  }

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
      {data.goal && <div className="swarm-settings-goal">
        <span className="swarm-settings-field-label">{t('swarm.managed.goal')}</span>
        <p className="swarm-settings-goal-text">{data.goal}</p>
      </div>}
      {profileError && <p className="swarm-note" role="alert">{t('swarm.settings.profileFailed')}</p>}
    </form>}
    {section === 'all' && <SwarmAddMember data={data} refresh={refresh} />}
    {children}
    {(() => {
      const singleMember = section === 'models' && !main && members.length === 1 && members[0].registered ? members[0] : undefined
      const showLiveModels = showModels && !singleMember
      const singleRecovery = singleMember
        ? modelRecoveryActions(swarmPath + '/members/' + encodeURIComponent(singleMember.id) + '/model', singleMember.registered?.modelSelection)
        : undefined
      return <>
        {singleMember && <SwarmMemberConfigForm data={data} member={singleMember} models={models} pricingReady={gatewayModels.pricingReady} catalogFailed={gatewayModels.failed} onRetryCatalog={gatewayModels.refresh}
          pendingModel={awaitingModel(singleMember.registered?.modelSelection)} recovery={singleRecovery} refresh={refresh} />}
        {showLiveModels && <section aria-label={t('swarm.settings.models')}>
          <div className="swarm-settings-section-head">
            <h3>{t('swarm.settings.models')}</h3>
          </div>
          {gatewayModels.failed && <p className="swarm-note" role="alert">{t('modelSelection.failed')} <button className="tt-act" type="button" onClick={gatewayModels.refresh}>{t('agent.retry')}</button></p>}
          {gatewayModels.loading && <p role="status">{t('common.loading')}</p>}
          {execution.failed && <p className="swarm-note" role="alert">{t('swarm.settings.loadFailed')} <button className="tt-act" type="button" onClick={execution.refresh}>{t('agent.retry')}</button></p>}
          {mainExecution && executionPath && <>
            {row('main', 'execution', t('swarm.conversation.main'), mainExecution.model, [mainExecution.conversationId, mainExecution.generation, mainExecution.executor], mainExecution.executor === 'claude' && mainCanChangeModel, (model, allowMetered) =>
              modelWrite(executionPath + '/model', 'POST', { projectId: requestProjectId, model, expectedModel: mainExecution.model, expectedGeneration: mainExecution.generation, allowMetered }), mainExecution.executor,
              awaitingModel(mainExecution.modelSelection), data.archived,
              modelRecoveryActions(executionPath + '/model', mainExecution.modelSelection, { projectId: requestProjectId }))}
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
              modelRecoveryActions(memberModelPath, registered?.modelSelection))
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

const FALLBACK_CLI_EXECUTORS = ['claude', 'codex', 'mcode', 'antigravity', 'pi', 'opencode'] as const

function renderExecutorOption(value: unknown, label: ReactNode) {
  const kind = typeof value === 'string' && isAgentKind(value) ? value : 'native'
  return <span className="swarm-executor-option">
    <span className="tt-agentmark" aria-hidden="true"><AgentLogo kind={kind} size={14} /></span>
    <span>{label}</span>
  </span>
}

function useExecutorOptions(enabled = true) {
  const registeredAgents = useRegisteredAgents(enabled)
  return useMemo(() => {
    const cli = registeredAgents.length
      ? registeredAgents.filter(agent => agent.managed !== false && agent.driverMode !== 'api' && agent.kind !== 'native').map(agent => ({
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

function SwarmMemberConfigForm({ data, member, models, pricingReady, catalogFailed, onRetryCatalog, pendingModel, recovery, refresh }: {
  data: SwarmSnapshot; member: SwarmTeamMember; models: GatewayModel[]; pricingReady?: boolean; catalogFailed?: boolean; onRetryCatalog?: () => void
  pendingModel?: string; recovery?: ModelRecovery; refresh: () => Promise<void>
}) {
  const { t } = useI18n()
  const { modal } = App.useApp()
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
  const [checking, setChecking] = useState(false)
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
  const modelLocked = executionActive || Boolean(pendingModel)
  const readOnly = data.archived || member.state === 'retired'
  const modelOptions = useMemo(() => {
    const list = models.map(entry => ({ value: entry.id, label: directoryModelTitle(entry) }))
    if (initialModel && !list.some(entry => entry.value === initialModel)) list.unshift({ value: initialModel, label: initialModel })
    return [{ value: '', label: t('swarm.settings.memberModelDefault') }, ...list]
  }, [models, initialModel, t])

  const dirtyName = name.trim() !== initialName
  const dirtyDuty = duty.trim() !== loadedDuty.trim()
  const dirtyExecutor = executor !== initialExecutor
  const dirtyModel = model !== initialModel
  const dirty = dirtyName || dirtyDuty || dirtyExecutor || dirtyModel
  const valid = Boolean(name.trim() && duty.trim()) && (!modelLocked || (!dirtyExecutor && !dirtyModel))

  const submitSave = async (allowMetered: boolean) => {
    if (readOnly || saving || !dirty || !valid || currentNodeId() !== node) return
    const liveSwitch = Boolean(
      dirtyModel && !dirtyName && !dirtyDuty && !dirtyExecutor && model
      && member.executor === 'claude' && work?.task_id && work.revision && work.attempt?.runId
      && registered.provider?.generation && registered.model
      && ['succeeded', 'failed', 'interrupted', 'waiting_user', 'cancelled'].includes(work.state),
    )
    const patch: Record<string, unknown> = liveSwitch
      ? {
        model, allowMetered, taskId: work!.task_id, expectedGeneration: registered.provider!.generation,
        expectedTaskRevision: work!.revision, expectedRunId: work!.attempt!.runId, expectedModel: registered.model,
      }
      : {
        ...(dirtyName ? { name: name.trim() } : {}),
        ...(dirtyDuty ? { duty: duty.trim() } : {}),
        ...(dirtyExecutor ? { executor } : {}),
        ...(dirtyModel ? { model: model || null } : {}),
      }
    const payload = JSON.stringify({ liveSwitch, patch })
    if (!pending.current || pending.current.payload !== payload || pending.current.revision !== data.revision) {
      pending.current = { payload, revision: data.revision, commandKey: crypto.randomUUID() }
    }
    const request = pending.current
    setSaving(true); setError(''); setSaved(false)
    try {
      const basePath = `/agent/swarms/${encodeURIComponent(data.id)}/members/${encodeURIComponent(member.id)}`
      let result: ModelSelection | undefined
      if (liveSwitch) {
        const response = await api('POST', basePath + '/model', { commandKey: request.commandKey, ...patch })
        result = response.data
        if (result?.state === 'rejected') throw new Error((result as { reason?: string }).reason || 'MODEL_SELECTION_REJECTED')
      } else {
        await api('PATCH', basePath, { expectedRevision: request.revision, commandKey: request.commandKey, ...patch })
      }
      if (currentNodeId() !== node) return
      pending.current = undefined
      if (!liveSwitch || result?.state === 'applied') setSaved(true)
      await refresh()
    } catch (cause) {
      if (currentNodeId() !== node) return
      const err = cause as { status?: number; apiError?: { code?: string } }
      const mapped = swarmActionErrorKey(err.apiError?.code)
      setError(mapped ? t(mapped) : t('swarm.settings.memberSaveFailed', { reason: failureReason(cause) }))
      if (err.status === 409) { pending.current = undefined; void refresh() }
    } finally { setSaving(false) }
  }
  const save = () => {
    if (readOnly || saving || !dirty || !valid || currentNodeId() !== node) return
    const selectedModel = models.find(entry => entry.id === model)
    if (dirtyModel && model && (!selectedModel || !freeGatewayModel(selectedModel))) {
      modal.confirm({
        title: t('swarm.settings.meteredTitle'),
        content: selectedModel ? directoryModelTitle(selectedModel) : model,
        onOk: () => submitSave(true),
      })
      return
    }
    void submitSave(false)
  }

  return <form className="swarm-settings-member-config" aria-label={t('swarm.settings.memberConfig')} onSubmit={event => { event.preventDefault(); void save() }}>
    <div className="swarm-settings-section-head">
      <h3>{t('swarm.settings.memberConfig')}</h3>
    </div>
    {catalogFailed && <p className="swarm-note" role="alert">{t('modelSelection.failed')} {onRetryCatalog && <button className="tt-act" type="button" onClick={onRetryCatalog}>{t('agent.retry')}</button>}</p>}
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
      <Select aria-label={t('swarm.settings.executor')} value={executor} disabled={readOnly || saving || modelLocked}
        options={executorOptions} optionRender={option => renderExecutorOption(option.value, option.label)}
        labelRender={props => renderExecutorOption(props.value, props.label)}
        onFocus={() => setLoadRegistry(true)} onChange={value => { setExecutor(value); setSaved(false) }} />
    </label>
    <label>
      {t('swarm.settings.memberModel')}
      <Select aria-label={t('swarm.settings.memberModel')} value={model} disabled={readOnly || saving || modelLocked}
        showSearch optionFilterProp="label" options={modelOptions} onChange={value => { setModel(value || ''); setSaved(false) }} />
    </label>
    {executionActive && !readOnly && <small className="swarm-note">{t('swarm.settings.memberStopToEditExecution')}</small>}
    {pendingModel && <small className="swarm-note" role="status">
      {recovery?.unconfirmed ? t('swarm.settings.modelUnconfirmed') : t('swarm.settings.modelPending')}
      {(recovery?.onReconcile || recovery?.onCancel) && <span className="swarm-settings-model-actions">
        {recovery.onReconcile && <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); setError(''); void recovery.onReconcile!().catch(cause => setError(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.reconcileModel')}</button>}
        {recovery.onCancel && <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); setError(''); void recovery.onCancel!().catch(cause => setError(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.cancelModel')}</button>}
      </span>}
    </small>}
    <Button htmlType="submit" loading={saving} disabled={readOnly || !dirty || !valid || (dirtyModel && pricingReady === false)}>{t('swarm.settings.save')}</Button>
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
  const gatewayModels = useSwarmGatewayModels(true)
  const modelOptions = useMemo(() => [
    { value: '', label: t('swarm.settings.memberModelDefault') },
    ...gatewayModels.models.map(model => ({ value: model.id, label: directoryModelTitle(model) })),
  ], [gatewayModels.models, t])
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
      <Select aria-label={t('swarm.settings.executor')} value={draft.executor} disabled={disabled}
        optionRender={option => renderExecutorOption(option.value, option.label)}
        labelRender={props => renderExecutorOption(props.value, props.label)}
        onChange={executor => setDraft(value => ({ ...value, executor }))} options={executorOptions} />
      <Select aria-label={t('swarm.settings.memberModel')} value={draft.model || ''} disabled={disabled} showSearch optionFilterProp="label" onChange={model => setDraft(value => ({ ...value, model: model || '' }))} options={modelOptions} />
      <Button htmlType="submit" loading={adding} disabled={disabled || !valid}>{t('swarm.settings.addMember')}</Button>
    </form>
    {error && <p className="swarm-note" role="alert">{error}</p>}
  </section>
}

function TeamModelRow({ label, model, models, pricingReady = true, enabled, readOnly, executor, pending, recovery, scope, draftKey, baseline, prepare, submit }: {
  label: string; model?: string; models: GatewayModel[]; pricingReady?: boolean; enabled: boolean; readOnly?: boolean; executor?: string; pending?: string
  recovery?: ModelRecovery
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
  const options: { value: string; label: string; disabled?: boolean }[] = models.map(entry => ({ value: entry.id, label: directoryModelTitle(entry) }))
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
    else modal.confirm({ title: t('swarm.settings.meteredTitle'), content: directoryModelTitle(selected), onOk: () => apply(true) })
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
      disabled={!enabled || awaiting || !selected || choice === model || !pricingReady}>{t('swarm.settings.apply')}</Button>
    {draft && !awaiting && !saving && <small>{draft.baseline !== baseline && t('swarm.settings.modelBaselineChanged')}
      <button className="tt-act" type="button" onClick={() => { setDraft(null); setFailure('') }}>{t('common.cancel')}</button></small>}
    {(awaiting || failure) && <small role={failure ? 'alert' : 'status'}>{failure
      ? <>{failure === 'MODEL_SELECTION_UNCONFIRMED' ? t('swarm.settings.modelUnconfirmed') : `${t('swarm.settings.modelFailed')} · ${failure}`}
        {draft?.awaiting && <button className="tt-act" type="button" disabled={checking} onClick={() => void retry()}>{t('agent.retry')}</button>}</>
      : recovery?.unconfirmed ? t('swarm.settings.modelUnconfirmed') : t('swarm.settings.modelPending')}
      {(recovery?.onReconcile || recovery?.onCancel) && <span className="swarm-settings-model-actions">
        {recovery.onReconcile && <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); void recovery.onReconcile!().catch(cause => setFailure(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.reconcileModel')}</button>}
        {recovery.onCancel && <button className="tt-act" type="button" disabled={checking} onClick={() => { setChecking(true); void recovery.onCancel!().catch(cause => setFailure(failureReason(cause))).finally(() => setChecking(false)) }}>{t('swarm.settings.cancelModel')}</button>}
      </span>}</small>}
  </div>
}
