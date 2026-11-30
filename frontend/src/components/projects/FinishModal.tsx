import { useEffect, useState } from 'react'
import { App as AntApp, Checkbox, Modal, Radio, Select, Space } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { currentNodeId, useCurrentNodeId } from '../cluster/node-url'
import { dirTailName } from '../files/dir-name'
import { worktreeChangeCount } from './merged-worktree-cleanup'

export type FinishWorktree = {
  path: string; branch: string; head: string; base?: string; committedAhead: number
  dirty: number; untracked: number; statusUnavailable?: boolean; mergedInto?: string
  isMain?: boolean; external?: boolean; directoryOnly?: boolean; adopted?: boolean
  locked?: boolean; prunable?: boolean; sessions?: unknown[] | null
}

export function canFinishWorktree(w: FinishWorktree) {
  const changes = worktreeChangeCount(w)
  return Boolean(w.path && w.head && !w.isMain && !w.external && !w.directoryOnly && !w.locked && !w.prunable
    && (w.sessions === null || w.sessions?.length === 0) && changes !== null
    && (changes > 0 || (!w.mergedInto && w.committedAhead > 0)))
}

type FinishMode = 'merge' | 'revive' | 'discard'
type Strategy = 'squash' | 'merge' | 'rebase'
type ChangedFile = { path: string; adds: number; dels: number; binary?: boolean }

export default function FinishModal({ w, base, onClose, onDone, onRevive }: {
  w: FinishWorktree; base?: string
  onClose: () => void; onDone: (path: string) => void; onRevive: (w: FinishWorktree) => void | Promise<void>
}) {
  const { t } = useI18n()
  const { message } = AntApp.useApp()
  const node = useCurrentNodeId()
  const changes = worktreeChangeCount(w)
  const canMerge = !w.mergedInto && changes === 0 && !!w.branch && !!w.base && !!w.head
  const [mode, setMode] = useState<FinishMode>(canMerge ? 'merge' : 'revive')
  const [strategy, setStrategy] = useState<Strategy>('squash')
  const [deleteBranch, setDeleteBranch] = useState(!!w.branch && !w.adopted)
  const [files, setFiles] = useState<ChangedFile[]>([])
  const [busy, setBusy] = useState(false)
  const wtBase = w.base || base || '?'

  useEffect(() => {
    if (w.mergedInto) return
    const controller = new AbortController()
    api('GET', `/git/worktree/diff?path=${encodeURIComponent(w.path)}`, undefined, { signal: controller.signal })
      .then(r => { if (!controller.signal.aborted) setFiles(r?.data?.committed?.files ?? []) })
      .catch(() => {})
    return () => controller.abort()
  }, [node, w.path, w.mergedInto])

  const ok = async () => {
    if (busy || currentNodeId() !== node) return
    setBusy(true)
    try {
      if (mode === 'revive') {
        await onRevive(w)
      } else if (mode === 'merge' && canMerge) {
        await api('POST', '/git/worktree/finish', {
          path: w.path, strategy, expectedHead: w.head, deleteBranch, committedOnly: true,
        })
        message.success(t('project.finish.merged', { base: wtBase }))
      } else if (mode === 'discard') {
        await api('POST', '/git/worktree/remove', {
          path: w.path, forceWorktree: true, deleteBranch, forceDeleteBranch: deleteBranch,
        })
        message.success(t('project.finish.discarded'))
      } else {
        return
      }
      if (currentNodeId() !== node) return
      onClose()
      if (mode !== 'revive') onDone(w.path)
    } catch (e: any) {
      const code = e.apiError?.code
      const stage = e.apiError?.stage
      if (code === 'SESSIONS_INSIDE') message.error(t('project.cleanupInUse'))
      else if (code === 'WORKTREE_SESSIONS_UNKNOWN') message.error(t('project.cleanupSessionsUnknown'))
      else if (code === 'WORKTREE_DIRTY') message.error(t('project.cleanupDirty'))
      else message.error(stage ? t('worktree.close.failedAtStage', { stage, msg: e.message }) : e.message)
    } finally {
      setBusy(false)
    }
  }
  const discard = mode === 'discard'
  const discardDescription = w.mergedInto
    ? t('project.finish.discardLocal', { count: changes ?? 0 })
    : t('project.finish.optDiscardDesc', { ahead: w.committedAhead })

  return (
    <Modal open onCancel={onClose} onOk={ok} confirmLoading={busy} closable={!busy} keyboard={!busy} maskClosable={false}
      wrapClassName="tt-worktree-finish" cancelButtonProps={{ disabled: busy }}
      okButtonProps={{ danger: discard }}
      okText={t(discard ? 'project.finish.optDiscard' : mode === 'revive' ? 'project.finish.optRevive' : 'project.finish.ok')}
      title={`${t('project.finish.title')} · ${w.branch || dirTailName(w.path)}`}>
      <Space direction="vertical" size="middle" style={{ width: '100%' }}>
        <div style={{ color: 'var(--text-dim)', fontSize: 'var(--fs-meta)' }}>
          <div className="prj-mono" title={w.path} style={{ overflowWrap: 'anywhere' }}>{w.path}</div>
          {w.mergedInto
            ? <div style={{ color: 'var(--ok)' }}>{t('project.mergedInto', { target: w.mergedInto })}</div>
            : <div>{t('project.finish.stats', { base: wtBase, ahead: w.committedAhead, dirty: changes ?? 0 })}</div>}
          {w.mergedInto && changes !== null && changes > 0 && <div style={{ color: 'var(--warn)' }}>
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
        <Radio.Group value={mode} disabled={busy} onChange={e => setMode(e.target.value)}>
          <Space direction="vertical" size="middle">
            {canMerge && <Radio value="merge">{t('project.finish.optMerge', { base: wtBase })}</Radio>}
            <Radio value="revive">
              <b>{t('project.finish.optRevive')}</b>
              <div style={{ color: 'var(--text-dim)' }}>{t('project.finish.optReviveDesc')}</div>
            </Radio>
            <Radio value="discard">
              <b style={{ color: 'var(--danger)' }}>{t('project.finish.optDiscard')}</b>
              <div style={{ color: 'var(--text-dim)' }}>{discardDescription}</div>
            </Radio>
          </Space>
        </Radio.Group>
        {mode === 'merge' && <Select value={strategy} disabled={busy} onChange={setStrategy} aria-label={t('worktree.strategyMerge')}
          options={[{ value: 'squash', label: 'squash' }, { value: 'merge', label: 'merge' }, { value: 'rebase', label: 'rebase' }]} />}
        {mode !== 'revive' && w.branch && (
          <Checkbox checked={deleteBranch} disabled={busy} onChange={e => setDeleteBranch(e.target.checked)}>
            {t('project.finish.delBranch', { branch: w.branch })}
          </Checkbox>
        )}
      </Space>
    </Modal>
  )
}
