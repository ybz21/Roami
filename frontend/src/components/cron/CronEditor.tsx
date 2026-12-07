import { useEffect, useMemo, useState } from 'react'
import { Alert, Button, Checkbox, Form, Input, Select } from 'antd'
import { useI18n } from '../../i18n'
import { discoverAgents, type RegisteredAgent } from '../../agent-registry'
import { usePageEffect } from '../../page-activity'
import { useViewRetention, useViewScope, useViewState } from '../../view-state'
import { cronApi, cronError, formatCronTime, type CronConfig, type CronJob } from './cron-api'

const presets = [
  { label: 'cron.presetMinutes', value: '*/5 * * * *' },
  { label: 'cron.presetHourly', value: '0 * * * *' },
  { label: 'cron.presetDaily', value: '0 9 * * *' },
  { label: 'cron.presetWeekdays', value: '0 9 * * 1-5' },
]

const initial: CronConfig = {
  name: '', cron: '0 9 * * *', timezone: '', action: 'agent',
  provider: '', prompt: '', command: '', workdir: '', artifact: '', interactive: false, notify: false,
}

export default function CronEditor({ job, onSaved, onCancel, onRemove }: {
  job?: CronJob
  onSaved: (job: CronJob) => void
  onCancel: () => void
  onRemove?: () => void
}) {
  const { t } = useI18n()
  const parent = useViewScope()
  const scope = useMemo(() => job ? parent.child('cron-editor', 'job', job.name) : parent.child('cron-editor', 'new'), [parent, job?.name])
  const [draft, setDraft] = useViewState<CronConfig | null>('config', null, {
    scope, policy: value => value ? 'draft' : 'view',
  })
  const retain = useViewRetention()
  const [form] = Form.useForm<CronConfig>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [agents, setAgents] = useState<RegisteredAgent[]>([])
  const action = Form.useWatch('action', form) ?? draft?.action ?? job?.action ?? initial.action
  const cron = Form.useWatch('cron', form) ?? draft?.cron ?? job?.cron ?? initial.cron
  const timezone = Form.useWatch('timezone', form) ?? draft?.timezone ?? job?.timezone ?? ''

  usePageEffect(() => {
    if (action !== 'agent') return
    const controller = new AbortController()
    discoverAgents(controller.signal).then(rows => {
      if (!controller.signal.aborted) setAgents(rows)
    }).catch(() => {})
    return () => controller.abort()
  }, [action])

  const cancel = () => {
    scope.delete('config')
    onCancel()
  }

  const save = async () => {
    if (busy) return
    const release = retain()
    setBusy(true)
    setError('')
    try {
      const values = form.getFieldsValue(true)
      const { name, cron, timezone, action, provider, prompt, command, workdir, interactive, notify, artifact } = values
      const saved = await cronApi.save({
        name: name.trim(), cron, timezone, action, provider, prompt, command, workdir, interactive, notify, artifact,
      }, job?.name)
      scope.delete('config')
      onSaved(saved)
    } catch (err) {
      setError(cronError(err))
    } finally {
      setBusy(false)
      release()
    }
  }

  const provider = job?.provider
  return <Form form={form} className="tt-cron-form" layout="vertical" initialValues={draft ?? { ...initial, ...job }}
    onValuesChange={(_, values) => setDraft({ ...form.getFieldsValue(true), ...values })} onFinish={save}>
    <div className="tt-cron-editor-grid">
      <div className="tt-cron-editor-fields">
        <Form.Item name="name" label={t('cron.fieldName')} rules={[{ whitespace: true, required: true, message: t('cron.nameRequired') }]}>
          <Input autoComplete="off" disabled={!!job} />
        </Form.Item>
        <Form.Item name="action" label={t('cron.fieldAction')}>
          <Select options={[
            { value: 'agent', label: t('cron.action.agent') },
            { value: 'exec', label: t('cron.action.exec') },
          ]} />
        </Form.Item>
        {action === 'agent' ? <>
          <Form.Item name="provider" label={t('cron.fieldProvider')}>
            <Select options={[
              { value: '', label: t('cron.providerAuto') },
              ...(provider && !agents.some(a => a.kind === provider) ? [{ value: provider, label: provider }] : []),
              ...agents.map(a => ({ value: a.kind, label: a.displayName || a.kind, disabled: !a.installed })),
            ]} />
          </Form.Item>
          <Form.Item name="prompt" label={t('cron.fieldPrompt')} rules={[{ whitespace: true, required: true, message: t('cron.promptRequired') }]}>
            <Input.TextArea rows={3} />
          </Form.Item>
          <Form.Item name="interactive" valuePropName="checked"><Checkbox>{t('cron.fieldInteractive')}</Checkbox></Form.Item>
        </> : <Form.Item name="command" label={t('cron.fieldCommand')} rules={[{ whitespace: true, required: true, message: t('cron.commandRequired') }]}>
          <Input.TextArea rows={3} className="tt-cron-code" spellCheck={false} />
        </Form.Item>}
        <Form.Item name="workdir" label={t('cron.fieldWorkdir')}><Input /></Form.Item>
      </div>
      <div className="tt-cron-editor-fields">
        <Form.Item label={t('cron.schedulePreset')}>
          <Select aria-label={t('cron.schedulePreset')} value={presets.some(p => p.value === cron) ? cron : ''}
            options={[...presets.map(p => ({ value: p.value, label: t(p.label) })), { value: '', label: t('cron.freq.custom') }]}
            onChange={value => {
              form.setFieldValue('cron', value)
              setDraft(form.getFieldsValue(true))
            }} />
        </Form.Item>
        <Form.Item name="cron" label={t('cron.fieldExpression')} rules={[{ whitespace: true, required: true, message: t('cron.cronRequired') }]}
          extra={t('cron.expressionOrder')}>
          <Input className="tt-cron-code" spellCheck={false} autoComplete="off" />
        </Form.Item>
        <Form.Item name="timezone" label={t('cron.fieldTimezone')} extra={t('cron.timezoneHint')}>
          <Input placeholder={t('cron.timezoneExample')} spellCheck={false} autoComplete="off" />
        </Form.Item>
        <SchedulePreview cron={cron} timezone={timezone} />
      </div>
    </div>
    <div className="tt-cron-editor-fields tt-cron-delivery">
      <Form.Item name="notify" valuePropName="checked" extra={t('cron.inboxHint')}><Checkbox>{t('cron.fieldNotify')}</Checkbox></Form.Item>
      <Form.Item name="artifact" label={t('cron.fieldArtifact')} extra={t('cron.artifactPathHint')}>
        <Input placeholder={t('cron.artifactPlaceholder')} />
      </Form.Item>
    </div>
    {error && <Alert type="error" message={t(error)} />}
    <div className="tt-cron-editor-actions">
      {onRemove && <button type="button" className="tt-act danger" disabled={busy} onClick={onRemove}>{t('cron.remove')}</button>}
      <span />
      <Button disabled={busy} onClick={cancel}>{t('cron.cancel')}</Button>
      <Button type="primary" htmlType="submit" loading={busy}>{t('cron.save')}</Button>
    </div>
  </Form>
}

function SchedulePreview({ cron, timezone }: { cron: string; timezone: string }) {
  const { t, locale } = useI18n()
  const [state, setState] = useState<{ key: string; times?: string[]; error?: string }>()
  const key = JSON.stringify([cron, timezone, locale])
  useEffect(() => {
    if (!cron.trim()) return
    const controller = new AbortController()
    const timer = setTimeout(async () => {
      try {
        const result = await cronApi.preview(cron, timezone, controller.signal)
        if (!controller.signal.aborted) {
          setState({ key, times: result.nextRuns.map((at, index) => formatCronTime(locale, at, result.next[index], timezone.trim())) })
        }
      } catch (err) {
        if (!controller.signal.aborted) {
          const status = (err as { status?: number })?.status
          setState({ key, error: status === 400 ? 'cron.invalidSchedule' : 'cron.previewFailed' })
        }
      }
    }, 350)
    return () => { clearTimeout(timer); controller.abort() }
  }, [cron, timezone, locale, key])

  if (!cron.trim()) return null
  if (state?.key !== key) return <p className="tt-cron-meta" role="status">{t('cron.previewLoading')}</p>
  if (state.error) return <Alert type="warning" message={t(state.error)} />
  return <div className="tt-cron-preview" role="status">
    <strong>{t('cron.previewTitle')}</strong>
    <ul>{state.times?.map((time, index) => <li key={index}>{time}</li>)}</ul>
  </div>
}
