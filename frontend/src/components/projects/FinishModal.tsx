import { useEffect, useRef, useState } from 'react'
import { App as AntApp, Checkbox, Modal, Radio, Select, Space } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { dirTailName } from '../files/dir-name'
import { canCleanupMergedWorktree, worktreeChangeCount } from './merged-worktree-cleanup'

export type FinishWorktree = {
  path: string; branch: string; head: string; base?: string; committedAhead: number
  dirty: number; untracked: number; statusUnavailable?: boolean; mergedInto?: string; mergedKind?: string
  isMain?: boolean; external?: boolean; directoryOnly?: boolean; adopted?: boolean
  locked?: boolean; prunable?: boolean; sessions?: unknown[] | null
}

export function canFinishWorktree(w: FinishWorktree) {
  const changes = worktreeChangeCount(w)
  return Boolean(w.path && w.head && !w.isMain && !w.external && !w.directoryOnly && !w.locked && !w.prunable
    && (w.sessions === null || w.sessions?.length === 0) && changes !== null
    && (changes > 0 || (!w.mergedInto && w.committedAhead > 0)))
}

type FinishMode = 'cleanup' | 'merge' | 'revive' | 'discard'
type VerifyState = 'idle' | 'checking' | 'verified' | 'failed' | 'drifted'
type Strategy = 'squash' | 'merge' | 'rebase'
type ChangedFile = { path: string; adds: number; dels: number; binary?: boolean }

export default function FinishModal({ w, base, onClose, onDone, onRevive }: {
  w: FinishWorktree; base?: string
  onClose: () => void; onDone: (path: string) => void; onRevive: (w: FinishWorktree) => void | Promise<void>
}) {
  const { t } = useI18n()
  const { message } = AntApp.useApp()
  const node = useCurrentNodeId()
  // Freeze the opened snapshot per (node, path) so background list polls do not re-trigger heavy checks
  // or silently shift the target checkout underneath the user.
  const openedRef = useRef<{ node: string | null; snapshot: FinishWorktree }>({ node, snapshot: w })
  if (openedRef.current.node !== node || openedRef.current.snapshot.path !== w.path) {
    openedRef.current = { node, snapshot: w }
  }
  const opened = openedRef.current.snapshot
  const needsVerify = !opened.mergedInto && opened.committedAhead > 0 && !opened.external && !!opened.base

  const [verified, setVerified] = useState<FinishWorktree | null>(null)
  const [verifyState, setVerifyState] = useState<VerifyState>(needsVerify ? 'checking' : 'idle')
  const [checkNonce, setCheckNonce] = useState(0)
  const userChoseMode = useRef(false)

  const current = verified?.path === opened.path ? verified : opened
  const changes = worktreeChangeCount(current)
  const drifted = verifyState === 'drifted'
  const canCleanup = !drifted && (!needsVerify || verifyState === 'verified') && canCleanupMergedWorktree(current)
  const canMerge = !drifted && (!needsVerify || verifyState === 'verified') && !current.mergedInto && changes === 0 && !!current.branch && !!current.base && !!current.head
  const canDiscard = !drifted
  const [mode, setMode] = useState<FinishMode>(canCleanup ? 'cleanup' : canMerge ? 'merge' : 'revive')
  const [strategy, setStrategy] = useState<Strategy>('squash')
  const [deleteBranch, setDeleteBranch] = useState(!!opened.branch && !opened.adopted)
  const [files, setFiles] = useState<ChangedFile[]>([])
  const [busy, setBusy] = useState(false)
  const wtBase = current.base || base || '?'

  useEffect(() => {
    if (opened.mergedInto) return
    const controller = new AbortController()
    api('GET', `/git/worktree/diff?path=${encodeURIComponent(opened.path)}`, undefined, { signal: controller.signal })
      .then(r => { if (!controller.signal.aborted) setFiles(r?.data?.committed?.files ?? []) })
      .catch(() => {})
    return () => controller.abort()
  }, [node, opened.path, opened.mergedInto])

  // Explicit single-worktree authoritative check (covers squash merges omitted from lightweight list polling).
  // Keyed only on (node, opened.path, checkNonce) so list-poll prop updates cannot repeat heavy requests.
  useEffect(() => {
    if (!needsVerify) {
      setVerifyState('idle')
      setVerified(null)
      return
    }
    const controller = new AbortController()
    setVerifyState('checking')
    api('POST', '/git/worktree/check-merged', { path: opened.path }, { signal: controller.signal })
      .then(r => {
        if (controller.signal.aborted) return
        const data = r?.data
        if (!data || data.path !== opened.path || typeof data.head !== 'string' || typeof data.branch !== 'string') {
          setVerifyState('failed')
          setMode(cur => (cur === 'merge' || cur === 'cleanup' ? 'revive' : cur))
          return
        }
        if (data.head !== opened.head || data.branch !== opened.branch) {
          setVerifyState('drifted')
          setMode('revive')
          return
        }
        const next: FinishWorktree = { ...opened, ...data }
        setVerified(next)
        setVerifyState('verified')
        const nextCanCleanup = canCleanupMergedWorktree(next)
        const nextCanMerge = !next.mergedInto && worktreeChangeCount(next) === 0 && !!next.branch && !!next.base && !!next.head
        setMode(cur => {
          if (!userChoseMode.current) {
            if (nextCanCleanup) return 'cleanup'
            if (nextCanMerge) return 'merge'
            return 'revive'
          }
          if (cur === 'merge' && !nextCanMerge) return nextCanCleanup ? 'cleanup' : 'revive'
          if (cur === 'cleanup' && !nextCanCleanup) return nextCanMerge ? 'merge' : 'revive'
          return cur
        })
      })
      .catch(() => {
        if (controller.signal.aborted) return
        setVerifyState('failed')
        setMode(cur => (cur === 'merge' || cur === 'cleanup' ? 'revive' : cur))
      })
    return () => controller.abort()
  }, [node, opened.path, needsVerify, checkNonce])

  const ok = async () => {
    if (busy || currentNodeId() !== node) return
    setBusy(true)
    try {
      if (mode === 'revive') {
        await onRevive(current)
      } else if (mode === 'cleanup' && canCleanup) {
        await api('POST', '/git/worktree/cleanup-merged', {
          path: opened.path, branch: opened.branch, head: opened.head,
        })
        message.success(t('project.cleanedCount', { count: 1 }))
      } else if (mode === 'merge' && canMerge) {
        await api('POST', '/git/worktree/finish', {
          path: opened.path, strategy, expectedHead: opened.head, deleteBranch, committedOnly: true,
        })
        message.success(t('project.finish.merged', { base: wtBase }))
      } else if (mode === 'discard' && canDiscard) {
        await api('POST', '/git/worktree/remove', {
          path: opened.path, forceWorktree: true, deleteBranch, forceDeleteBranch: deleteBranch,
        })
        message.success(t('project.finish.discarded'))
      } else {
        return
      }
      if (currentNodeId() !== node) return
      onClose()
      if (mode !== 'revive') onDone(opened.path)
    } catch (e: any) {
      const code = e.apiError?.code
      const stage = e.apiError?.stage
      if (code === 'WORKTREE_BRANCH_RETAINED') {
        message.error(t('project.cleanupBranchRetained'))
        if (currentNodeId() === node) { onClose(); onDone(opened.path) }
      } else if (code === 'WORKTREE_CHANGED') message.error(t('project.cleanupChanged'))
      else if (code === 'WORKTREE_NOT_MERGED') message.error(t('project.cleanupNoLongerMerged'))
      else if (code === 'SESSIONS_INSIDE') message.error(t('project.cleanupInUse'))
      else if (code === 'WORKTREE_SESSIONS_UNKNOWN') message.error(t('project.cleanupSessionsUnknown'))
      else if (code === 'WORKTREE_DIRTY') message.error(t('project.cleanupDirty'))
      else message.error(stage ? t('worktree.close.failedAtStage', { stage, msg: e.message }) : e.message)
    } finally {
      setBusy(false)
    }
  }
  const discard = mode === 'discard'
  const discardDescription = current.mergedInto
    ? t('project.finish.discardLocal', { count: changes ?? 0 })
    : t('project.finish.optDiscardDesc', { ahead: current.committedAhead })

  return (
    <Modal open onCancel={onClose} onOk={ok} confirmLoading={busy} closable={!busy} keyboard={!busy} maskClosable={false}
      wrapClassName="tt-worktree-finish" cancelButtonProps={{ disabled: busy }}
      okButtonProps={{ danger: discard, disabled: (mode === 'merge' && !canMerge) || (mode === 'cleanup' && !canCleanup) || (mode === 'discard' && !canDiscard) }}
      okText={t(discard ? 'project.finish.optDiscard' : mode === 'cleanup' ? 'project.cleanup' : mode === 'revive' ? 'project.finish.optRevive' : 'project.finish.ok')}
      title={`${t('project.finish.title')} · ${opened.branch || dirTailName(opened.path)}`}>
      <Space direction="vertical" size="middle" style={{ width: '100%' }}>
        <div style={{ color: 'var(--text-dim)', fontSize: 'var(--fs-meta)' }}>
          <div className="prj-mono" title={opened.path} style={{ overflowWrap: 'anywhere' }}>{opened.path}</div>
          {current.mergedInto
            ? <div style={{ color: 'var(--ok)' }}>{t('project.mergedInto', { target: current.mergedInto })}{current.mergedKind ? ` · ${t('project.wt.mergedKind', { kind: current.mergedKind })}` : ''}</div>
            : <div>{t('project.finish.stats', { base: wtBase, ahead: current.committedAhead, dirty: changes ?? 0 })}</div>}
          {verifyState === 'checking' && <div role="status">{t('project.finish.checkingMerged')}</div>}
          {verifyState === 'failed' && (
            <div role="alert" style={{ color: 'var(--warn)', display: 'flex', alignItems: 'center', gap: 'var(--sp-2)', flexWrap: 'wrap', marginTop: 'var(--sp-1)' }}>
              <span>{t('project.finish.checkMergedFailed')}</span>
              <button type="button" className="tt-act" disabled={busy} onClick={() => setCheckNonce(n => n + 1)}>{t('error.retry')}</button>
            </div>
          )}
          {drifted && <div role="alert" style={{ color: 'var(--warn)', marginTop: 'var(--sp-1)' }}>{t('project.cleanupChanged')}</div>}
          {current.mergedInto && changes !== null && changes > 0 && <div style={{ color: 'var(--warn)' }}>
            {t('project.wt.uncommitted', { count: changes })}
          </div>}
        </div>
        {files.length > 0 && (
          <details style={{ color: 'var(--text-dim)', fontSize: 'var(--fs-meta)' }}>
            <summary>{t('project.finish.take', { base: wtBase })}</summary>
            <ul style={{ marginBlock: 'var(--sp-1)', paddingInlineStart: 'var(--sp-5)', overflowWrap: 'anywhere' }}>
              {files.slice(0, 20).map(f => <li key={f.path}>{f.path}</li>)}
            </ul>
          </details>
        )}
        <Radio.Group value={mode} disabled={busy} onChange={e => { userChoseMode.current = true; setMode(e.target.value) }}>
          <Space direction="vertical" size="middle">
            {canCleanup && (
              <Radio value="cleanup">
                <b>{t('project.cleanup')}</b>
                <div style={{ color: 'var(--text-dim)' }}>{t('project.wt.zeroLoss')}</div>
              </Radio>
            )}
            {canMerge && <Radio value="merge">{t('project.finish.optMerge', { base: wtBase })}</Radio>}
            <Radio value="revive">
              <b>{t('project.finish.optRevive')}</b>
              <div style={{ color: 'var(--text-dim)' }}>{t('project.finish.optReviveDesc')}</div>
            </Radio>
            {canDiscard && (
              <Radio value="discard">
                <b style={{ color: 'var(--danger)' }}>{t('project.finish.optDiscard')}</b>
                <div style={{ color: 'var(--text-dim)' }}>{discardDescription}</div>
              </Radio>
            )}
          </Space>
        </Radio.Group>
        {mode === 'merge' && canMerge && <Select value={strategy} disabled={busy} onChange={setStrategy} aria-label={t('worktree.strategyMerge')}
          options={[{ value: 'squash', label: 'squash' }, { value: 'merge', label: 'merge' }, { value: 'rebase', label: 'rebase' }]} />}
        {mode !== 'revive' && mode !== 'cleanup' && opened.branch && (
          <Checkbox checked={deleteBranch} disabled={busy} onChange={e => setDeleteBranch(e.target.checked)}>
            {t('project.finish.delBranch', { branch: opened.branch })}
          </Checkbox>
        )}
      </Space>
    </Modal>
  )
}
