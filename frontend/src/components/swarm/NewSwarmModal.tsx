import { useEffect, useRef, useState } from 'react'
import { App, Input, Modal, Select } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { DirPicker } from '../sessions/DirPicker'

export function NewSwarmModal({ open, onClose, onDone, initialDir, projectId }: { open: boolean; onClose: () => void; onDone: (name?: string) => void; initialDir?: string; projectId?: string }) {
  const { t } = useI18n(), { message } = App.useApp()
  const [name, setName] = useState(''), [goal, setGoal] = useState(''), [dir, setDir] = useState(initialDir || '')
  const [cid, setCid] = useState(''), [conversations, setConversations] = useState<{ id: string; title: string }[]>([])
  const [busy, setBusy] = useState(false), [pick, setPick] = useState(false), [failed, setFailed] = useState(false)
  const key = useRef(crypto.randomUUID()), payload = useRef('')
  useEffect(() => {
    if (!open || projectId) return
    let active = true; setFailed(false)
    void Promise.all([api('GET', '/agent/conversations'), api('POST', '/agent/main-conversation')]).then(([list, main]) => {
      if (!active) return
      setConversations(list.data || []); setCid(value => value || main.data.id)
      setDir(value => value || initialDir || '')
    }).catch(() => { if (active) setFailed(true) })
    return () => { active = false }
  }, [open, initialDir, projectId])
  const canCreate = Boolean(name.trim() && goal.trim() && (projectId || cid))
  const create = async () => {
    if (!canCreate) return
    setBusy(true)
    try {
      const directory = dir.trim()
      const target = projectId ? { kind: 'project', projectId } : { kind: 'new_session', directory: directory || undefined }
      const body = { name: name.trim(), goal: goal.trim(), ...(!projectId && { mainConversationId: cid }), target }
      const identity = JSON.stringify(body)
      if (payload.current && payload.current !== identity) key.current = crypto.randomUUID()
      payload.current = identity
      const result = await api('POST', '/agent/swarms', { ...body, commandKey: key.current })
      key.current = crypto.randomUUID(); payload.current = ''; setName(''); setGoal('')
      onClose(); onDone(result.data.id)
    } catch { message.error(t('swarm.managed.createFailed')) } finally { setBusy(false) }
  }
  return <><Modal open={open} title={t('swarm.new')} onCancel={onClose} onOk={create} confirmLoading={busy} okText={t('file.create')} okButtonProps={{ disabled: !canCreate }}>
    <div className="swarm-create-fields">
      <label>{t('swarm.managed.name')}<Input value={name} onChange={e => setName(e.target.value)} /></label>
      <label>{t('swarm.managed.goal')}<Input.TextArea rows={3} value={goal} onChange={e => setGoal(e.target.value)} /></label>
      {!projectId && <label>{t('swarm.managed.main')}<Select value={cid || undefined} onChange={setCid} options={conversations.map(c => ({ value: c.id, label: c.title }))} /></label>}
      <label>{t('swarm.managed.directory')}<Input value={dir} readOnly={Boolean(projectId)} onChange={e => setDir(e.target.value)} addonAfter={!projectId && <button type="button" className="tt-act" onClick={() => setPick(true)}>{t('common.browse')}</button>} /></label>
      <p className="swarm-note" role={failed ? 'alert' : undefined}>{t(failed ? 'swarm.managed.unavailable' : 'swarm.managed.createHint')}</p>
    </div>
  </Modal><DirPicker open={pick} start={dir || undefined} onPick={value => { setDir(value); setPick(false) }} onClose={() => setPick(false)} /></>
}
