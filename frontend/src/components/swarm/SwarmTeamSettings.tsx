import { useEffect, useId, useRef, useState } from 'react'
import { App, Button, Checkbox, Input, Select } from 'antd'
import { api } from '../../api'
import { AgentLogo } from '../../icons'
import { isAgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import { usePageEffect } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'
import { SWARM_PROFILE_CHANGED } from './swarm-directory'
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
type CheckModel = () => Promise<ModelSelection | undefined>
type ApplyModel = (model: string, allowMetered: boolean) => Promise<CheckModel | undefined>
const failureReason = (cause: unknown) => {
  const error = cause as Error & { status?: number; apiError?: { message?: string; code?: string } }
  return error.apiError?.code || error.apiError?.message || (error.status ? 'HTTP ' + error.status : error.message)
}

export default function SwarmTeamSettings({ data, members, refresh }: {
  data: SwarmSnapshot
  members: SwarmTeamMember[]
  refresh: () => Promise<void>
}) {
  const { t } = useI18n()
  const nameId = useId()
  const logoId = useId()
  const node = useCurrentNodeId()
  const [draftName, setDraftName] = useState<string>()
  const [draftLogo, setDraftLogo] = useState<SwarmLogo>()
  const name = draftName ?? data.name
  const logo = draftLogo ?? data.logo ?? 'initial'
  const [savingProfile, setSavingProfile] = useState(false)
  const [profileError, setProfileError] = useState(false)
  const [includeMetered, setIncludeMetered] = useState(false)
  const projectId = data.target?.projectId ?? (data.scope?.kind === 'project' ? data.scope.projectId : undefined)
  const executionPath = data.mainConversationId
    ? '/agent/conversations/' + encodeURIComponent(data.mainConversationId) + '/execution'
    : null
  const execution = useAgentData<MainExecution>(executionPath, 0, 5000)
  const catalog = useAgentData<GatewayModelCatalog>('/agent/model-gateway/models', 0)
  const refreshCatalog = catalog.refresh
  usePageEffect(() => {
    window.addEventListener(MODEL_CATALOG_CHANGED, refreshCatalog)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, refreshCatalog)
  }, [refreshCatalog])
  const swarmPath = '/agent/swarms/' + encodeURIComponent(data.id)
  const main = execution.value?.conversationId === data.mainConversationId && (!projectId || execution.value?.projectId === projectId)
    ? execution.value : undefined
  const requestProjectId = main?.projectId ?? projectId
  const mainIdle = ['completed', 'idle', 'failed'].includes(data.mainState || '')
  const mainCanChangeModel = mainIdle || (data.mainState === 'queued' && !!data.mainModelWait)
  const models = (catalog.value?.models || []).filter(model => model.configured && model.enabled && !model.gatewayHidden)
  const modelChange = async (path: string, method: 'PUT' | 'POST', body: object) => {
    const request = { ...body, commandKey: crypto.randomUUID() }
    const submit = async (): Promise<ModelSelection | undefined> => {
      if (node !== currentNodeId()) throw new Error('NODE_CHANGED')
      const { data: result } = await api(method, path, request)
      if (node === currentNodeId() && result?.state !== 'pending') {
        execution.refresh()
        void refresh()
      }
      return result
    }
    const result = await submit()
    if (result?.state === 'rejected') throw new Error('MODEL_SELECTION_REJECTED')
    return result?.state === 'pending' ? submit : undefined
  }

  const canSaveProfile = !data.archived && !savingProfile && !!name.trim()
    && (name.trim() !== data.name || logo !== (data.logo ?? 'initial'))
  const [memberName, setMemberName] = useState(''), [memberDuty, setMemberDuty] = useState(''), [memberExecutor, setMemberExecutor] = useState('claude')
  const [addingMember, setAddingMember] = useState(false), [addFailure, setAddFailure] = useState('')
  const canAddMember = !data.archived && !addingMember && Boolean(memberName.trim()) && Boolean(memberDuty.trim())
  const addMember = async () => {
    if (!canAddMember) return
    setAddingMember(true); setAddFailure('')
    try {
      await api('POST', swarmPath + '/members', { commandKey: crypto.randomUUID(), expectedRevision: data.revision, members: [{ name: memberName.trim(), executor: memberExecutor, duty: memberDuty.trim() }] })
      setMemberName(''); setMemberDuty(''); await refresh()
    } catch (cause) { setAddFailure(failureReason(cause)) }
    finally { setAddingMember(false) }
  }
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

  const row = (key: string, label: string, model: string | undefined, enabled: boolean, onApply: ApplyModel, executor?: string, pending?: string) =>
    <TeamModelRow key={key} {...{ label, model, models, includeMetered, enabled: enabled && !data.archived, readOnly: data.archived, executor, onApply, pending }} />

  return <div className="swarm-settings">
    <form className="swarm-settings-profile" onSubmit={event => { event.preventDefault(); if (canSaveProfile) void saveProfile() }}>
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
    </form>
    <section className="swarm-settings-members" aria-label={t('swarm.conversation.members')}>
      <h3>{t('swarm.conversation.members')}</h3>
      <form className="swarm-settings-member-form" onSubmit={event => { event.preventDefault(); void addMember() }}>
        <Input value={memberName} aria-label={t('swarm.settings.memberName')} placeholder={t('swarm.settings.memberName')} maxLength={80} disabled={data.archived || addingMember} onChange={event => setMemberName(event.target.value)} />
        <Input value={memberDuty} aria-label={t('swarm.settings.memberDuty')} placeholder={t('swarm.settings.memberDuty')} maxLength={200} disabled={data.archived || addingMember} onChange={event => setMemberDuty(event.target.value)} />
        <Select aria-label={t('swarm.settings.executor')} value={memberExecutor} disabled={data.archived || addingMember} onChange={setMemberExecutor} options={['claude', 'codex', 'native'].map(value => ({ value, label: value }))} />
        <Button htmlType="submit" loading={addingMember} disabled={!canAddMember}>{t('swarm.settings.addMember')}</Button>
      </form>
      {addFailure && <p className="swarm-note" role="alert">{t('swarm.settings.addMemberFailedReason', { reason: addFailure })}</p>}
    </section>
    <section aria-label={t('swarm.settings.models')}>
      <div className="swarm-settings-section-head">
        <h3>{t('swarm.settings.models')}</h3>
        <Checkbox checked={includeMetered} onChange={event => setIncludeMetered(event.target.checked)}>{t('swarm.settings.showMetered')}</Checkbox>
      </div>
      {catalog.failed && <p className="swarm-note" role="alert">{t('modelSelection.failed')} <button className="tt-act" type="button" onClick={catalog.refresh}>{t('agent.retry')}</button></p>}
      {catalog.loading && <p role="status">{t('common.loading')}</p>}
      {execution.failed && <p className="swarm-note" role="alert">{t('swarm.settings.loadFailed')} <button className="tt-act" type="button" onClick={execution.refresh}>{t('agent.retry')}</button></p>}
      {main && executionPath && <>
        {row('main', t('swarm.conversation.main'), main.model, main.executor === 'claude' && mainCanChangeModel, (model, allowMetered) =>
          modelChange(executionPath + '/model', 'POST', { projectId: requestProjectId, model, expectedModel: main.model, expectedGeneration: main.generation, allowMetered }), main.executor,
          main.modelSelection?.state === 'pending' ? main.modelSelection.model : undefined)}
        {row('review', t('swarm.settings.review'), main.reviewRoute?.model || undefined, mainCanChangeModel, (model, allowMetered) =>
          modelChange(executionPath + '/review-model', 'PUT', { projectId: requestProjectId, model, expectedGeneration: main.generation, expectedReviewRevision: main.reviewRoute?.revision || 0, allowMetered }))}
      </>}
      {members.map(member => {
        const work = member.work, registered = member.registered, provider = registered?.provider
        const model = registered?.model || provider?.model
        if (!model && registered && member.executor !== 'native') {
          const stopped = !work || ['succeeded', 'failed', 'interrupted', 'waiting_user', 'cancelled', 'blocked'].includes(work.state)
          const mainBusy = ['queued', 'running'].includes(data.mainState || '')
          const canMigrate = data.paused && !mainBusy && stopped && !data.archived
          const disabledReason = !data.paused ? 'swarm.settings.pauseRequired' : mainBusy ? 'swarm.settings.mainBusy' : !stopped ? 'swarm.settings.runtimeHint' : ''
          return <div className="swarm-settings-model" key={member.id}>
            <TeamModelRow label={member.name} models={models} includeMetered={includeMetered} enabled={canMigrate} readOnly={data.archived || !canMigrate} executor={member.executor}
              onApply={(next) => modelChange(swarmPath + '/execution-migrations', 'POST', { expectedRevision: data.revision, members: [{ memberId: member.id, executor: member.executor, model: next }] })} />
            {disabledReason && <small className="swarm-note">{t(disabledReason)}</small>}
          </div>
        }
        const mutable = !!(member.executor === 'claude' && work?.task_id && work.revision && work.attempt?.runId
          && provider?.generation && registered?.model && ['succeeded', 'failed', 'interrupted', 'waiting_user'].includes(work.state))
        return row(member.id, member.name, model, mutable, (next, allowMetered) =>
          modelChange(swarmPath + '/members/' + encodeURIComponent(member.id) + '/model', 'POST', {
            model: next, allowMetered, taskId: work!.task_id, expectedGeneration: provider!.generation,
            expectedTaskRevision: work!.revision, expectedRunId: work!.attempt!.runId, expectedModel: registered!.model,
          }), member.executor)
      })}
      <p className="swarm-note">{t('swarm.settings.runtimeHint')}</p>
    </section>
  </div>
}

function TeamModelRow({ label, model, models, includeMetered, enabled, readOnly, executor, pending, onApply }: {
  label: string; model?: string; models: GatewayModel[]; includeMetered: boolean; enabled: boolean; readOnly?: boolean; executor?: string; pending?: string; onApply: ApplyModel
}) {
  const { t } = useI18n()
  const { modal } = App.useApp()
  const [choice, setChoice] = useState<string>()
  const [sent, setSent] = useState<{ model: string; check: CheckModel }>()
  const [saving, setSaving] = useState(false)
  const [failed, setFailed] = useState(false)
  const [failure, setFailure] = useState('')
  const [paused, setPaused] = useState(false)
  const [checking, setChecking] = useState(false)
  const selected = models.find(entry => entry.id === choice)
  const pendingRef = useRef(pending); pendingRef.current = pending
  const lastPending = useRef(pending)
  useEffect(() => {
    if (lastPending.current && !pending) {
      // Host no longer holds the switch: resume the check so a retained sent can settle.
      setPaused(false)
      if (!sent) { setFailed(false); setFailure('') }
    }
    lastPending.current = pending
  }, [pending, sent])
  const awaiting = Boolean(pending || sent)
  usePageEffect(() => {
    if (!sent || paused) return
    const check = pollWhileVisible(async signal => {
      try {
        const result = await sent.check()
        if (signal.aborted || result?.state === 'pending') return
        setSent(undefined)
        setFailed(result?.state !== 'applied')
        setFailure(result?.state === 'applied' ? '' : result?.state || 'MODEL_SELECTION_REJECTED')
      } catch (cause) {
        if (signal.aborted) return
        setFailed(true)
        setFailure(failureReason(cause))
        // Keep the row locked only while the host may still hold this pending switch.
        if (pendingRef.current) setPaused(true); else setSent(undefined)
      }
    }, 2000)
    return check.stop
  }, [sent, paused])
  const retry = async () => {
    if (!sent || checking) return
    setChecking(true); setFailed(false); setFailure('')
    try {
      const result = await sent.check()
      if (result?.state === 'pending') { setPaused(false); return }
      setSent(undefined); setPaused(false)
      setFailed(result?.state !== 'applied')
      setFailure(result?.state === 'applied' ? '' : result?.state || 'MODEL_SELECTION_REJECTED')
    } catch (cause) { setFailed(true); setFailure(failureReason(cause)) }
    finally { setChecking(false) }
  }
  const options = models.filter(entry => includeMetered || freeGatewayModel(entry) || entry.id === model)
    .map(entry => ({ value: entry.id, label: entry.name, disabled: !includeMetered && !freeGatewayModel(entry) }))
  if (model && !options.some(entry => entry.value === model)) options.unshift({ value: model, label: model, disabled: true })
  const apply = async (allowMetered: boolean) => {
    if (!choice) return
    setSaving(true)
    setFailed(false)
    setFailure('')
    try {
      const check = await onApply(choice, allowMetered)
      if (check) setSent({ model: choice, check })
      setChoice(undefined)
    } catch (cause) { setFailed(true); setFailure(failureReason(cause)) }
    finally { setSaving(false) }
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
      <Select aria-label={label} value={choice || pending || sent?.model || model}
        showSearch optionFilterProp="label"
        placeholder={t('swarm.settings.unavailable')} options={options} onChange={setChoice}
        disabled={readOnly || saving || awaiting || !models.length} />
    </label>
    <Button onClick={commit} loading={saving}
      disabled={!enabled || awaiting || !selected || choice === model || (!includeMetered && !freeGatewayModel(selected))}>{t('swarm.settings.apply')}</Button>
    {(awaiting || failed) && <small role={failed ? 'alert' : 'status'}>{failed
      ? <>{t('swarm.settings.modelFailed')}{failure ? ` · ${failure}` : ''}{sent && <button type="button" className="tt-act" disabled={checking} onClick={() => void retry()}>{t('agent.retry')}</button>}</>
      : t('swarm.settings.modelPending')}</small>}
  </div>
}
