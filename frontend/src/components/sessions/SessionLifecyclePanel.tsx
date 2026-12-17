import BackButton from '../BackButton'
import { useCallback, useId, useState, useSyncExternalStore } from 'react'
import { App as AntApp, Button, Input, Modal, Spin } from 'antd'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { revealInspector } from '../shell/inspector'
import { CloseIcon, ClockIcon } from '../../icons'
import { useLifecycleDraft } from './lifecycle-draft'
import AdaptivePanel from '../shell/AdaptivePanel'
import { sendSessionPrompt } from './session-actions'
import { blockingLifecycle, lifecycleAction, lifecycleEnded, lifecycleHandedOff, lifecycleInitialTask, lifecycleRequestError, lifecycleStartupPrompt, useSessionLifecycle, type LifecycleAction, type LifecycleOperation } from './session-lifecycle'
import './session-lifecycle.css'
import { useNativeSessionList } from './native-session-list'
import { nativeSessionName } from './session-record'
import { useSessionNativeId } from './session-label'
import { taskNameFromPrompt } from './task-name'
import { nodeApi } from '../cluster/node-url'

export function lifecycleStatus(op: LifecycleOperation, t: (key: string) => string) {
  const startupPrompt = lifecycleStartupPrompt(op)
  if (startupPrompt) return t(startupPrompt)
  if (lifecycleHandedOff(op)) return t('session.lifecycle.handedOff')
  if (op.state === 'attention' && op.errorCode?.startsWith('LIFECYCLE_ANTIGRAVITY_')) return t('session.lifecycle.antigravityStartFailed')
  if (op.state === 'attention') return t(op.kind === 'close' && op.receipts.stop ? 'session.lifecycle.cleanupFailed' : 'session.lifecycle.attention')
  if (op.state === 'cancelled') return t(op.receipts.compensate?.result?.retained ? 'session.lifecycle.cancelledRetained' : 'session.lifecycle.cancelled')
  if (op.state === 'succeeded' && op.intent.mode === 'keep' && op.receipts['remove-intent']) return t('session.lifecycle.retainedRemaining')
  if (op.state === 'succeeded' && op.intent.keepBranch) return t('session.lifecycle.cleanedBranchKept')
  if (op.state === 'succeeded') return t(op.kind === 'create' ? 'session.lifecycle.ready' : op.intent.mode === 'keep' ? 'session.lifecycle.retained' : 'session.lifecycle.cleaned')
  return t(op.cancelRequested ? 'session.lifecycle.cancelling' : op.kind === 'create' ? 'session.lifecycle.preparing' : op.receipts.stop ? 'session.lifecycle.cleaning' : 'session.lifecycle.closing')
}

function promptSendError(error: unknown, t: (key: string) => string, fallback: string) {
  const code = (error as { apiError?: { code?: string } } | null)?.apiError?.code
  return code === 'LIFECYCLE_AGENT_NOT_RUNNING' ? lifecycleRequestError(error, t) : t(fallback)
}

function lifecycleErrorText(code: string, errorKey: string, t: (key: string) => string) {
  switch (code) {
    case 'MODEL_NOT_CONFIGURED': return t('modelSelection.notConfigured')
    case 'MODEL_ROUTE_DISABLED': return t('modelSelection.disabled')
    case 'MODEL_ROLE_REQUIRES_BINDING': return t('agent.models.bindRoles')
    case 'AGENT_RUNTIME_UNAVAILABLE': return t('capabilities.error.AGENT_RUNTIME_UNAVAILABLE')
    default: return t(errorKey) === errorKey ? t('session.lifecycle.error.generic') : t(errorKey)
  }
}

export function LifecycleOperationView({ op, onOpen }: { op: LifecycleOperation; onOpen?: (name: string) => void }) {
  const { t, locale } = useI18n()
  const { message } = AntApp.useApp()
  const [busy, setBusy] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const draftId = useId()
  const { draft, setDraft } = useLifecycleDraft(op.resourceId)
  const ready = op.kind === 'create' && op.state === 'succeeded'
  const originalTask = lifecycleInitialTask(op)
  const promptOptions = op.intent.launch ? { requireApplication: true } : undefined
  const act = async (action: LifecycleAction) => {
    setBusy(true)
    try {
      await lifecycleAction(op, action)
      setConfirmDelete(false)
    } catch (error) {
      message.error(action === 'continue-with-local-base' ? lifecycleRequestError(error, t) : t('session.lifecycle.actionFailed'))
    } finally {
      setBusy(false)
    }
  }
  const send = async () => {
    setBusy(true)
    try {
      await sendSessionPrompt(op.resourceId, draft, promptOptions)
      setDraft('')
      onOpen?.(op.resourceId)
    } catch (error) {
      message.error(promptSendError(error, t, 'session.lifecycle.draftSendFailed'))
    } finally {
      setBusy(false)
    }
  }
  const resendInitial = async () => {
    const storageKey = lifecycleHandedOff(op) ? initialTaskDismissalKey(op) : undefined
    setBusy(true)
    try {
      await sendSessionPrompt(op.resourceId, originalTask, promptOptions)
      if (storageKey) dismissInitialTask(storageKey)
      message.success(t('session.lifecycle.initialTaskSent'))
      onOpen?.(op.resourceId)
    } catch (error) {
      message.error(promptSendError(error, t, 'session.lifecycle.sendFailed'))
    } finally {
      setBusy(false)
    }
  }
  const stageKey = 'session.lifecycle.stage.' + op.stage
  const legacyFetchFailure = op.stage === 'workspace' && op.errorCode === 'LIFECYCLE_STEP_FAILED' && op.errorDetail?.startsWith('FETCH_FAILED:')
  const errorKey = 'session.lifecycle.error.' + (legacyFetchFailure ? 'LIFECYCLE_WORKSPACE_FETCH_FAILED' : op.errorCode)
  const workspaceFailure = op.receipts['workspace-failure']
  const remote = workspaceFailure?.remote
  const canContinueLocally = op.kind === 'create' && op.state === 'attention' && op.stage === 'workspace' &&
    op.errorCode === 'LIFECYCLE_WORKSPACE_FETCH_FAILED' && !op.cancelRequested && op.intent.worktree && !op.intent.existing
  const localBase = canContinueLocally ? workspaceFailure?.localBase : undefined
  const workspace = op.receipts.workspace?.result
  const phase = remote?.phase === 'ls-remote' ? 'session.lifecycle.remote.head' : 'session.lifecycle.remote.fetch'
  const remoteReason = 'session.lifecycle.remote.' + remote?.kind
  const reviewSession = op.stage === 'review' && !op.cancelRequested ? op.receipts['review-endpoint-intent']?.session : undefined
  const openReview = reviewSession && onOpen && <Button onClick={() => onOpen(reviewSession)}>{t('session.review.openReviewer')}</Button>
  const preparing = op.kind === 'create' && !lifecycleEnded(op) && op.state !== 'attention'
  const failedCreation = op.kind === 'create' && op.state === 'attention'
  const records = <details><summary>{t(failedCreation ? 'session.lifecycle.startupLogs' : 'session.lifecycle.records')}</summary><dl>
    <dt>{t('session.lifecycle.operation')}</dt><dd>{op.operationId}</dd>
    {Object.entries(op.receipts).map(([stage, receipt]) => stage.endsWith('-intent') || receipt?.durationMs === undefined ? null : <div key={stage}><dt>{t('session.lifecycle.stage.' + stage)}</dt><dd>{new Intl.NumberFormat(locale).format(receipt.durationMs)} ms</dd></div>)}
    {op.errorDetail && <><dt>{t('session.lifecycle.errorDetail')}</dt><dd className="tt-lifecycle-error-detail">{op.errorDetail}</dd></>}
  </dl></details>
  if (preparing) return <div className="tt-lifecycle-wait">
    <div className="tt-lifecycle-wait-content">
      <div className="tt-lifecycle-wait-status" role="status" aria-live="polite">
        <Spin size="large" />
        <strong>{lifecycleStatus(op, t)}</strong>
        <span>{t(stageKey)}</span>
      </div>
      <span className="tt-lifecycle-wait-name">{op.intent.name || op.resourceId}</span>
      {openReview}
      {lifecycleStartupPrompt(op) && onOpen && <Button className="tt-lifecycle-authorization-open" onClick={() => onOpen(op.resourceId)}>{t('session.lifecycle.openTerminal')}</Button>}
      {!op.cancelRequested && <Button loading={busy} onClick={() => void act('cancel')}>{t('session.lifecycle.cancel')}</Button>}
      <details className="tt-lifecycle-wait-draft">
        <summary>{t('session.lifecycle.draft')}</summary>
        <div className="tt-lifecycle-draft">
          <label htmlFor={draftId}>{t('session.lifecycle.draft')}</label>
          <Input.TextArea id={draftId} value={draft} autoSize={{ minRows: 3, maxRows: 8 }} onChange={e => setDraft(e.target.value)} />
          <span>{t('session.lifecycle.draftHint')}</span>
        </div>
      </details>
    </div>
  </div>
  return <div className="tt-lifecycle-detail">
    <div className="tt-lifecycle-summary">
      <strong>{op.intent.name || op.resourceId}</strong>
      <span role="status" className={op.state === 'attention' ? 'tt-lifecycle-error' : ''}>{lifecycleStatus(op, t)}</span>
      {!lifecycleEnded(op) && <span>{t(stageKey)}</span>}
      <span className="tt-lifecycle-path">{op.receipts.workspace?.result?.path || op.intent.path || op.intent.dir}</span>
      <span>{new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'short' }).format(op.acceptedAt)}</span>
    </div>
    {op.errorCode && <p role="alert">{remote && t(remoteReason) !== remoteReason
      ? t('session.lifecycle.remote.diagnosis', { phase: t(phase), reason: t(remoteReason) })
      : lifecycleErrorText(op.errorCode, errorKey, t)}</p>}
    {localBase && <p className="tt-lifecycle-base">{t('session.lifecycle.localBaseAvailable', { ref: localBase.baseRef, oid: localBase.startOid.slice(0, 12) })}</p>}
    {canContinueLocally && workspaceFailure && !localBase && <p className="tt-lifecycle-base">{t('session.lifecycle.localBaseMissing')}</p>}
    {workspace?.staleRemote && <p className="tt-lifecycle-base">{t('session.lifecycle.localBaseUsed', { ref: workspace.baseRef, oid: workspace.startOid.slice(0, 12) })}</p>}
    <div className="tt-lifecycle-actions">
      {openReview}
      {op.state === 'attention' && !op.cancelRequested && op.errorCode !== 'LIFECYCLE_RESULT_UNKNOWN' && <Button loading={busy} onClick={() => void act('retry')}>{t('session.lifecycle.retry')}</Button>}
      {localBase && <Button loading={busy} onClick={() => void act('continue-with-local-base')}>{t('session.lifecycle.continueWithLocalBase')}</Button>}
      {failedCreation && op.stage === 'review' && op.intent.review && !op.cancelRequested &&
        <Button loading={busy} onClick={() => void act('continue-without-review')}>{t('session.review.continueWithout')}</Button>}
      {failedCreation && <Button className="tt-lifecycle-delete" danger disabled={busy} onClick={() => setConfirmDelete(true)}>{t('session.lifecycle.delete')}</Button>}
      {op.kind === 'close' && op.state === 'attention' && !op.receipts.remove && <Button loading={busy} onClick={() => void act('retain')}>{t('session.lifecycle.retain')}</Button>}
      {op.kind === 'close' && op.state === 'attention' && op.receipts.remove && <Button loading={busy} onClick={() => void act('retain-branch')}>{t('session.lifecycle.keepBranch')}</Button>}
      {op.kind === 'close' && op.state === 'attention' && <Button danger loading={busy} onClick={() => void act('dismiss')}>{t('session.lifecycle.dismiss')}</Button>}
      {ready && onOpen && <Button onClick={() => onOpen(op.resourceId)}>{t('session.lifecycle.open')}</Button>}
    </div>
    {failedCreation && records}
    {failedCreation && <Modal
      open={confirmDelete}
      title={t('session.lifecycle.deleteConfirm', { name: op.intent.name || op.resourceId })}
      okText={t('session.lifecycle.delete')}
      cancelText={t('common.cancel')}
      okButtonProps={{ danger: true }}
      confirmLoading={busy}
      onCancel={() => { if (!busy) setConfirmDelete(false) }}
      onOk={() => void act('cancel')}
    >
      <p>{t('session.lifecycle.deleteHint')}</p>
    </Modal>}
    {op.kind === 'close' && op.receipts.stop && <p>{t('session.lifecycle.stopConfirmed')}</p>}
    {originalTask && <details>
      <summary>{t('session.lifecycle.originalTask')}</summary>
      <p className="tt-lifecycle-task">{originalTask}</p>
      {ready && <div className="tt-lifecycle-actions">
        <Button size="small" loading={busy} onClick={resendInitial}>{t('session.lifecycle.resendInitialTask')}</Button>
      </div>}
    </details>}
    {op.kind === 'create' && op.state !== 'cancelled' && <div className="tt-lifecycle-draft">
      <label htmlFor={draftId}>{t('session.lifecycle.draft')}</label>
      <Input.TextArea id={draftId} value={draft} autoSize={{ minRows: 3, maxRows: 8 }} onChange={e => setDraft(e.target.value)} />
      {!lifecycleHandedOff(op) && <span>{t(ready ? 'session.lifecycle.draftReady' : 'session.lifecycle.draftHint')}</span>}
      {ready && <Button type="primary" disabled={!draft.trim()} loading={busy} onClick={() => void send()}>{t('session.lifecycle.sendDraft')}</Button>}
    </div>}
    {!failedCreation && records}
  </div>
}

export function SessionLifecycleInbox({ onOpen, compact = false }: { onOpen: (name: string) => void; compact?: boolean }) {
  const { phone } = useLayout()
  const { t, locale } = useI18n()
  const operations = useSessionLifecycle()
  const native = useNativeSessionList(true, true)
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState<string | null>(null)
  const op = operations.value.find(o => o.operationId === selected && (o.kind === 'create' || o.state === 'attention'))
  const active = operations.value.filter(o => !lifecycleEnded(o) && (o.kind === 'create' || o.state === 'attention'))
  const activeResources = new Set(active.map(o => o.resourceId))
  const nativeClosures = native.value.filter(record => record.lifecycle !== 'closed' && !!record.closureError && !activeResources.has(nativeSessionName(record.nativeSessionId)))
  const recent = operations.value.filter(o => o.kind === 'create' && o.state === 'succeeded' && lifecycleInitialTask(o))
  const pendingCount = active.length + nativeClosures.length
  const show = () => { if (!phone) revealInspector(); setOpen(true) }
  const close = () => { if (selected) setSelected(null); else setOpen(false) }
  return <>
    {compact ? <button type="button" className="tt-mobile-topbar-icon" aria-label={t('session.lifecycle.inbox')} onClick={show}><ClockIcon size={20} />{pendingCount > 0 && <span className="bd">{new Intl.NumberFormat(locale).format(pendingCount)}</span>}</button> : <Button onClick={show}>{t('session.lifecycle.inbox')}{pendingCount > 0 ? ` (${new Intl.NumberFormat(locale).format(pendingCount)})` : ''}</Button>}
    <AdaptivePanel key={phone ? selected || 'list' : 'desktop'} open={open} title={t('session.lifecycle.inbox')} onClose={close}
      desktopHeader={<div className="tt-lifecycle-head">{selected ? <BackButton onClick={() => setSelected(null)} /> : <strong>{t('session.lifecycle.inbox')}</strong>}<button type="button" className="tt-act" aria-label={t('common.close')} onClick={() => { setOpen(false); setSelected(null) }}><CloseIcon size={16} /></button></div>}>
      <div className="tt-lifecycle-panel">
        <div className="tt-lifecycle-scroll">
          {operations.failed && <p role="alert">{t('session.lifecycle.loadFailed')}</p>}
          {op ? <LifecycleOperationView key={op.operationId} op={op} onOpen={name => { setOpen(false); setSelected(null); onOpen(name) }} /> : active.length === 0 && nativeClosures.length === 0 ? <p>{t('session.lifecycle.empty')}</p> : active.map(o => <button type="button" className="tt-lifecycle-row" key={o.operationId} onClick={() => setSelected(o.operationId)}>
            <strong>{o.intent.name || taskNameFromPrompt(o.intent.task || '') || o.resourceId}</strong><span>{lifecycleStatus(o, t)}</span>
          </button>)}
          {!op && nativeClosures.map(record => <button type="button" className="tt-lifecycle-row" key={record.nativeSessionId} onClick={() => { setOpen(false); onOpen(nativeSessionName(record.nativeSessionId)) }}>
            <strong>{record.title}</strong><span>{t(record.closureError ? 'session.lifecycle.attention' : record.lifecycle === 'closed' ? 'session.lifecycle.nativeClosed' : 'session.lifecycle.closing')}</span>
          </button>)}
          {!op && recent.length > 0 && <details className="tt-lifecycle-recent">
            <summary>{t('session.lifecycle.recentSessions')}</summary>
            {recent.map(o => <button type="button" className="tt-lifecycle-row" key={o.operationId} onClick={() => setSelected(o.operationId)}>
              <strong>{o.intent.name || taskNameFromPrompt(lifecycleInitialTask(o)) || o.resourceId}</strong>
            </button>)}
          </details>}
        </div>
      </div>
    </AdaptivePanel>
  </>
}

export function PendingSessionLifecycle({ name, onOpen }: { name: string; onOpen?: (name: string) => void }) {
  const { value } = useSessionLifecycle()
  const op = blockingLifecycle(value, name)
  return op?.kind === 'create' ? <div className="tt-lifecycle-guard"><LifecycleOperationView key={op.operationId} op={op} onOpen={onOpen} /></div> : null
}

export function SessionLifecycleDraftNotice({ name }: { name: string }) {
  const { phone } = useLayout()
  const { value } = useSessionLifecycle()
  const { t } = useI18n()
  const [open, setOpen] = useState(false)
  const op = value.find(item => item.resourceId === name && item.kind === 'create' && item.state === 'succeeded')
  const { draft } = useLifecycleDraft(name)
  if (!op || !draft) return null
  return <>
    <Button className="tt-lifecycle-draft-notice" onClick={() => { if (!phone) revealInspector(); setOpen(true) }}>{t('session.lifecycle.savedDraft')}</Button>
    <LifecycleDraftPanel op={op} open={open} onClose={() => setOpen(false)} />
  </>
}

function LifecycleDraftPanel({ op, open, onClose }: { op: LifecycleOperation; open: boolean; onClose: () => void }) {
  const { t } = useI18n()
  return <AdaptivePanel open={open} title={t('session.lifecycle.draft')} onClose={onClose} layer="session" desktopHeader={<div className="tt-lifecycle-head"><strong>{t('session.lifecycle.draft')}</strong><button type="button" className="tt-act" aria-label={t('common.close')} onClick={onClose}><CloseIcon size={16} /></button></div>}>
    <div className="tt-lifecycle-scroll"><LifecycleOperationView key={op.operationId} op={op} onOpen={onClose} /></div>
  </AdaptivePanel>
}

export function SessionInitialTaskBanner({ name }: { name: string }) {
  const native = useSessionNativeId(name)
  const { value } = useSessionLifecycle(!native)
  const op = !native ? value.find(item => item.resourceId === name && lifecycleHandedOff(item)) : undefined
  const task = lifecycleInitialTask(op)
  if (!op || !task) return null
  const storageKey = initialTaskDismissalKey(op)
  return <InitialTaskHandoff key={storageKey} op={op} task={task} storageKey={storageKey} />
}

const dismissListeners = new Map<string, Set<() => void>>()

function initialTaskDismissalKey(op: LifecycleOperation) {
  return nodeApi('/sessions/' + op.resourceId) + ':initial-task-dismissed:' + op.operationId
}

function dismissInitialTask(key: string) {
  localStorage.setItem(key, '1')
  dismissListeners.get(key)?.forEach(listener => listener())
}

function InitialTaskHandoff({ op, task, storageKey }: { op: LifecycleOperation; task: string; storageKey: string }) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const { message } = AntApp.useApp()
  const { draft, setDraft } = useLifecycleDraft(op.resourceId)
  const [busy, setBusy] = useState(false)
  const [editing, setEditing] = useState(false)
  const subscribe = useCallback((listener: () => void) => {
    const subscribers = dismissListeners.get(storageKey) || new Set<() => void>()
    dismissListeners.set(storageKey, subscribers); subscribers.add(listener)
    const storage = (event: StorageEvent) => {
      if (event.key === storageKey || event.key === null) listener()
    }
    window.addEventListener('storage', storage)
    return () => {
      subscribers.delete(listener)
      if (!subscribers.size) dismissListeners.delete(storageKey)
      window.removeEventListener('storage', storage)
    }
  }, [storageKey])
  const dismissed = useSyncExternalStore(subscribe, () => localStorage.getItem(storageKey) === '1', () => false)
  const dismiss = () => dismissInitialTask(storageKey)
  const send = async () => {
    setBusy(true)
    try {
      await sendSessionPrompt(op.resourceId, task, { requireApplication: true })
      dismiss()
      message.success(t('session.lifecycle.initialTaskSent'))
    } catch (error) {
      message.error(promptSendError(error, t, 'session.lifecycle.sendFailed'))
    } finally {
      setBusy(false)
    }
  }
  const edit = () => {
    if (!draft.trim()) setDraft(task)
    if (!phone) revealInspector()
    setEditing(true)
    dismiss()
  }
  return <>
    {!dismissed && <div className="tt-lifecycle-handoff" role="status">
      <div className="copy">
        <span>{t('session.lifecycle.handoffNotice')}</span>
        <span className="tt-lifecycle-handoff-task">{task}</span>
      </div>
      <div className="actions">
        <Button size="small" type="primary" loading={busy} onClick={send}>{t('session.lifecycle.sendInitialTask')}</Button>
        <button type="button" className="tt-act" disabled={busy} onClick={edit}>{t('common.edit')}</button>
        <button type="button" className="tt-act" aria-label={t('common.close')} disabled={busy} onClick={dismiss}><CloseIcon size={14} /></button>
      </div>
    </div>}
    {editing && <LifecycleDraftPanel op={op} open={editing} onClose={() => setEditing(false)} />}
  </>
}
