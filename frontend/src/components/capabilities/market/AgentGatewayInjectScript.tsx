import { useEffect, useRef, useState } from 'react'
import { Alert, Button, Spin, Switch, message } from 'antd'
import { type AgentKind } from '../../../agent-kind'
import {
  agentGatewayInject,
  previewAgentGatewayInject,
  runAgentGatewayInject,
  saveAgentGatewayInject,
  type AgentGatewayInjectResult,
  type AgentGatewayInjectView,
} from '../../../agent-registry'
import { useI18n } from '../../../i18n'

const envVars = [
  'ROAMI_GATEWAY_BASE_URL',
  'ROAMI_GATEWAY_MODELS_URL',
  'ROAMI_GATEWAY_API_KEY',
  'ROAMI_GATEWAY_PROVIDER_ID',
  'ROAMI_GATEWAY_DEFAULT_MODEL',
  'ROAMI_AGENT_CONFIG_PATH',
  'ROAMI_AGENT_MODELS_PATH',
  'ROAMI_INJECT_DRY_RUN',
]

function diffLineClass(line: string) {
  if (line.startsWith('+++') || line.startsWith('---')) return 'tt-diff-meta'
  if (line.startsWith('@@')) return 'tt-diff-hunk'
  if (line.startsWith('+')) return 'tt-diff-add'
  if (line.startsWith('-')) return 'tt-diff-del'
  return ''
}

export default function AgentGatewayInjectScript({
  kind,
  onApplied,
}: {
  kind: AgentKind
  onApplied?: () => void
}) {
  const { t } = useI18n()
  const [view, setView] = useState<AgentGatewayInjectView | null>(null)
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState<'load' | 'save' | 'preview' | 'run' | 'reset' | 'toggle' | ''>('')
  const [error, setError] = useState('')
  const [result, setResult] = useState<AgentGatewayInjectResult | null>(null)
  const live = useRef(true)

  const formatError = (cause: unknown, fallbackKey: string) => {
    const apiError = (cause as { apiError?: { code?: string; message?: string }; message?: string })?.apiError
    const code = apiError?.code || ''
    if (code === 'MODEL_GATEWAY_KEY_DISABLED') return t('capabilities.settings.inject.keyDisabled')
    if (code === 'MODEL_GATEWAY_UNAVAILABLE') return t('capabilities.settings.inject.gatewayUnavailable')
    const detail = apiError?.message?.trim()
    const base = t(fallbackKey)
    return detail ? `${base} (${detail})` : base
  }

  const hydrate = (next: AgentGatewayInjectView, keepDraft = false) => {
    setView(next)
    if (!keepDraft) setDraft(next.script)
  }

  const load = async (signal?: AbortSignal) => {
    setError('')
    try {
      const next = await agentGatewayInject(kind, signal)
      if (live.current) hydrate(next)
    } catch (cause) {
      if (!signal?.aborted && live.current) {
        setError(formatError(cause, 'capabilities.settings.inject.loadFailed'))
      }
    }
  }

  useEffect(() => {
    live.current = true
    const controller = new AbortController()
    setView(null)
    setResult(null)
    void load(controller.signal)
    return () => { live.current = false; controller.abort() }
  }, [kind])

  const dirty = !!view && draft !== view.script

  const saveScript = async () => {
    if (!view || busy || !dirty) return
    setBusy('save')
    setError('')
    try {
      const next = await saveAgentGatewayInject(kind, { script: draft })
      if (!live.current) return
      hydrate(next)
      message.success(t('capabilities.settings.inject.saved'))
    } catch (cause) {
      if (live.current) setError(formatError(cause, 'capabilities.settings.inject.loadFailed'))
    } finally {
      if (live.current) setBusy('')
    }
  }

  const resetScript = async () => {
    if (!view || busy) return
    setBusy('reset')
    setError('')
    setResult(null)
    try {
      const next = await saveAgentGatewayInject(kind, { reset: true })
      if (!live.current) return
      hydrate(next)
      message.success(t('capabilities.settings.inject.resetDone'))
    } catch (cause) {
      if (live.current) setError(formatError(cause, 'capabilities.settings.inject.loadFailed'))
    } finally {
      if (live.current) setBusy('')
    }
  }

  const toggleFlag = async (field: 'enabled' | 'autoSync' | 'autoOnLaunch', value: boolean) => {
    if (!view || busy) return
    setBusy('toggle')
    setError('')
    try {
      const next = await saveAgentGatewayInject(kind, { [field]: value })
      if (!live.current) return
      hydrate(next, true)
    } catch (cause) {
      if (live.current) setError(formatError(cause, 'capabilities.settings.inject.loadFailed'))
    } finally {
      if (live.current) setBusy('')
    }
  }

  const execute = async (dryRun: boolean) => {
    if (!view || busy) return
    setBusy(dryRun ? 'preview' : 'run')
    setError('')
    try {
      const res = dryRun
        ? await previewAgentGatewayInject(kind, draft)
        : await runAgentGatewayInject(kind, draft)
      if (!live.current) return
      setResult(res)
      if (!dryRun) {
        if (res.errorCode) {
          setError(res.errorDetail || t('capabilities.settings.inject.runFailed'))
        } else {
          message.success(t(res.applied ? 'capabilities.settings.inject.applied' : 'capabilities.settings.inject.appliedUnchanged'))
          onApplied?.()
          window.dispatchEvent(new Event('roam:agent-models-changed'))
        }
        const refreshed = await agentGatewayInject(kind).catch(() => null)
        if (refreshed && live.current) hydrate(refreshed, true)
      }
    } catch (cause) {
      if (live.current) setError(formatError(cause, 'capabilities.settings.inject.runFailed'))
    } finally {
      if (live.current) setBusy('')
    }
  }

  if (!view) {
    return <div className="tt-agent-inject-body">
      {error ? <Alert type="error" showIcon message={error} action={<Button disabled={!!busy} onClick={() => { void load() }}>{t('capabilities.models.reread')}</Button>} /> : <Spin />}
    </div>
  }

  const canRun = view.gatewayReady && !view.keyDisabled
  const gatewayBadge = view.keyDisabled
    ? t('capabilities.settings.inject.keyDisabled')
    : !view.gatewayReady
      ? t('capabilities.settings.inject.gatewayUnavailable')
      : view.gatewayConnected
        ? t('capabilities.settings.inject.gatewayConnected')
        : t('capabilities.settings.inject.gatewayReady')

  return <div className="tt-agent-inject-body">
    <div className="tt-agent-inject-scroll">
      <div className="tt-agent-settings-header">
        <div className="tt-agent-settings-meta">
          <span className="tt-agent-settings-format">{t(view.isDefault ? 'capabilities.settings.inject.defaultBadge' : 'capabilities.settings.inject.customBadge')}</span>
          <span className={'tt-agent-inject-gateway' + (view.gatewayConnected ? ' connected' : !canRun ? ' warn' : '')}>{gatewayBadge}</span>
          {view.targetPaths.length > 0 && <code className="tt-agent-settings-path">{view.targetPaths.join(', ')}</code>}
        </div>
        <div className="tt-agent-inject-switches">
          <label className="tt-agent-inject-switch">
            <Switch size="small" checked={view.enabled} disabled={!!busy} onChange={checked => { void toggleFlag('enabled', checked) }} />
            <span>{t('capabilities.settings.inject.enabled')}</span>
          </label>
          <label className="tt-agent-inject-switch">
            <Switch size="small" checked={view.autoSync} disabled={!!busy || !view.enabled} onChange={checked => { void toggleFlag('autoSync', checked) }} />
            <span>{t('capabilities.settings.inject.autoSync')}</span>
          </label>
          <label className="tt-agent-inject-switch">
            <Switch size="small" checked={view.autoOnLaunch} disabled={!!busy || !view.enabled} onChange={checked => { void toggleFlag('autoOnLaunch', checked) }} />
            <span>{t('capabilities.settings.inject.autoOnLaunch')}</span>
          </label>
        </div>
        <details className="tt-agent-inject-vars">
          <summary>{t('capabilities.settings.inject.envSummary')}</summary>
          <div className="tt-agent-inject-varlist">
            {envVars.map(name => <code key={name}>{name}</code>)}
          </div>
        </details>
      </div>

      {error && <Alert type="error" showIcon message={error} />}

      <textarea
        className="tt-agent-settings-editor tt-agent-inject-editor"
        aria-label={t('capabilities.settings.inject.editorLabel')}
        value={draft}
        disabled={!!busy}
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        onChange={event => setDraft(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Tab') {
            event.preventDefault()
            const target = event.currentTarget
            const start = target.selectionStart
            const end = target.selectionEnd
            const next = draft.slice(0, start) + '  ' + draft.slice(end)
            setDraft(next)
            requestAnimationFrame(() => {
              target.selectionStart = target.selectionEnd = start + 2
            })
          } else if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') {
            event.preventDefault()
            void saveScript()
          }
        }}
      />

      {result && <div className="tt-agent-inject-result">
        <div className="tt-agent-inject-result-head">
          <strong>{t(result.dryRun ? 'capabilities.settings.inject.previewTitle' : 'capabilities.settings.inject.runTitle')}</strong>
          <span>{result.durationMs}ms</span>
        </div>
        {result.errorCode && <Alert type="error" showIcon message={result.errorDetail || result.errorCode} />}
        {!result.errorCode && !result.changed && <p className="tt-agent-settings-hint">{t('capabilities.settings.inject.noChanges')}</p>}
        {result.files.filter(f => f.changed && f.diff).map(file => <div key={file.name} className="tt-agent-inject-diff">
          <code className="tt-agent-settings-path">{file.path}</code>
          <pre>{file.diff.split('\n').map((line, i) => <span key={i} className={diffLineClass(line)}>{line}{'\n'}</span>)}</pre>
        </div>)}
        {(result.stdout.trim() || result.stderr.trim()) && <div className="tt-agent-inject-output">
          <span>{t('capabilities.settings.inject.outputLabel')}</span>
          <pre>{[result.stdout.trim(), result.stderr.trim()].filter(Boolean).join('\n')}</pre>
        </div>}
      </div>}

      {!result && view.lastRun && <p className={'tt-agent-inject-lastrun' + (view.lastRun.status === 'error' ? ' error' : '')}>
        {t(view.lastRun.status === 'error' ? 'capabilities.settings.inject.lastRunError' : 'capabilities.settings.inject.lastRunOk')}
        {view.lastRun.summary ? ` · ${view.lastRun.summary}` : view.lastRun.error ? ` · ${view.lastRun.error}` : ''}
      </p>}

      <p className="tt-agent-settings-hint">{t('capabilities.settings.inject.hint')}</p>
    </div>

    <div className="tt-agent-settings-actions">
      <span className="tt-agent-settings-state" role="status">{t(dirty ? 'capabilities.settings.unsaved' : 'capabilities.settings.savedState')}</span>
      <div className="tt-agent-settings-buttons">
        {!view.isDefault && <Button disabled={!!busy} loading={busy === 'reset'} onClick={() => { void resetScript() }}>{t('capabilities.settings.inject.reset')}</Button>}
        <Button disabled={!canRun || !!busy} loading={busy === 'preview'} onClick={() => { void execute(true) }}>{t('capabilities.settings.inject.preview')}</Button>
        <Button disabled={!canRun || !!busy} loading={busy === 'run'} onClick={() => { void execute(false) }}>{t('capabilities.settings.inject.run')}</Button>
        <Button type="primary" disabled={!dirty || !!busy} loading={busy === 'save'} onClick={() => { void saveScript() }}>{t('capabilities.save')}</Button>
      </div>
    </div>
  </div>
}
