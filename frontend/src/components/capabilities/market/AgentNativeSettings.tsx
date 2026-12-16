import { useEffect, useRef, useState } from 'react'
import { Alert, Button, Segmented, Spin, message } from 'antd'
import { type AgentKind } from '../../../agent-kind'
import { agentSettings, saveAgentSettings, type AgentSettingsView } from '../../../agent-registry'
import { useI18n } from '../../../i18n'
import AgentGatewayInjectScript from './AgentGatewayInjectScript'

const errorKeys: Record<string, string> = {
  AGENT_CONFIG_CHANGED: 'changed',
  AGENT_CONFIG_INVALID: 'invalidConfig',
  AGENT_CONFIG_PATH_INVALID: 'invalidPath',
  AGENT_CONFIG_INLINE_OVERRIDE: 'inlineOverride',
  AGENT_CONFIG_READ_FAILED: 'readFailed',
  AGENT_CONFIG_WRITE_FAILED: 'writeFailed',
  AGENT_CONFIG_RECOVERY_REQUIRED: 'recovery',
  AGENT_CONFIG_TOO_LARGE: 'limit',
  MODEL_STORE_TOO_LARGE: 'limit',
}

function fileBasename(path: string, fallback: string) {
  const parts = path.split(/[\\/]/).filter(Boolean)
  return parts[parts.length - 1] || fallback
}

export default function AgentNativeSettings({ kind }: { kind: AgentKind }) {
  const { t } = useI18n()
  const [tab, setTab] = useState<'native' | 'inject'>('native')
  const [view, setView] = useState<AgentSettingsView | null>(null)
  const [selectedName, setSelectedName] = useState('')
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState<'load' | 'save' | ''>('')
  const [error, setError] = useState('')
  const [errorCode, setErrorCode] = useState('')
  const live = useRef(true)

  const formatError = (cause: unknown) => {
    const apiError = (cause as { apiError?: { code?: string; message?: string }; message?: string })?.apiError
    const code = apiError?.code || (cause as Error)?.message || ''
    const base = errorKeys[code] ? t('capabilities.models.error.' + errorKeys[code]) : t('capabilities.settings.loadFailed')
    const detail = apiError?.message?.trim()
    return { code, text: detail ? `${base} (${detail})` : base }
  }

  const hydrate = (next: AgentSettingsView) => {
    setView(next)
    setDrafts(Object.fromEntries(next.files.map(file => [file.name, file.content])))
    setSelectedName(current => next.files.some(file => file.name === current) ? current : (next.files[0]?.name || ''))
  }

  useEffect(() => {
    live.current = true
    const controller = new AbortController()
    setTab('native')
    setView(null)
    setError('')
    setErrorCode('')
    void agentSettings(kind, controller.signal)
      .then(result => { if (live.current) hydrate(result) })
      .catch(cause => {
        if (!controller.signal.aborted && live.current) {
          const parsed = formatError(cause)
          setErrorCode(parsed.code)
          setError(parsed.text)
        }
      })
    return () => { live.current = false; controller.abort() }
  }, [kind])

  const reload = async () => {
    if (busy) return
    setBusy('load')
    setError('')
    setErrorCode('')
    try {
      const result = await agentSettings(kind)
      if (live.current) hydrate(result)
    } catch (cause) {
      if (live.current) {
        const parsed = formatError(cause)
        setErrorCode(parsed.code)
        setError(parsed.text)
      }
    } finally {
      if (live.current) setBusy('')
    }
  }

  const activeFile = view?.files.find(file => file.name === selectedName) || view?.files[0]
  const content = activeFile ? (drafts[activeFile.name] ?? activeFile.content) : ''
  const dirty = !!activeFile && content !== activeFile.content

  const save = async () => {
    if (!view || !activeFile || busy || !dirty) return
    setBusy('save')
    setError('')
    setErrorCode('')
    try {
      const next = await saveAgentSettings(kind, { name: activeFile.name, content, revision: view.revision })
      if (!live.current) return
      setView(next)
      setDrafts(prev => {
        const updated = { ...prev }
        for (const file of next.files) {
          if (file.name === activeFile.name) updated[file.name] = file.content
        }
        return updated
      })
      message.success(t('capabilities.settings.saved'))
      window.dispatchEvent(new Event('roam:agent-models-changed'))
    } catch (cause) {
      if (live.current) {
        const parsed = formatError(cause)
        setErrorCode(parsed.code)
        setError(parsed.text)
      }
    } finally {
      if (live.current) setBusy('')
    }
  }

  const formatJson = () => {
    if (!activeFile || activeFile.format !== 'json' || busy) return
    try {
      const parsed = JSON.parse(content || '{}')
      if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setError(t('capabilities.settings.formatFailed'))
        setErrorCode('AGENT_CONFIG_INVALID')
        return
      }
      setDrafts(prev => ({ ...prev, [activeFile.name]: JSON.stringify(parsed, null, 2) + '\n' }))
      setError('')
      setErrorCode('')
    } catch {
      setError(t('capabilities.settings.formatFailed'))
      setErrorCode('AGENT_CONFIG_INVALID')
    }
  }

  const discard = () => {
    if (!activeFile || busy) return
    setDrafts(prev => ({ ...prev, [activeFile.name]: activeFile.content }))
    setError('')
    setErrorCode('')
  }

  const modeSwitch = <div className="tt-agent-settings-tabs">
    <Segmented
      value={tab}
      options={[
        { value: 'native', label: t('capabilities.settings.tabNative') },
        { value: 'inject', label: t('capabilities.settings.tabInject') },
      ]}
      onChange={value => setTab(value === 'inject' ? 'inject' : 'native')}
    />
  </div>

  if (tab === 'inject') {
    return <div className="tt-agent-settings">
      {modeSwitch}
      <AgentGatewayInjectScript kind={kind} onApplied={() => { void reload() }} />
    </div>
  }

  if (!view) {
    return <div className="tt-agent-settings">
      {modeSwitch}
      {error ? <Alert type="error" showIcon message={error} action={<Button disabled={!!busy} loading={busy === 'load'} onClick={() => { void reload() }}>{t('capabilities.models.reread')}</Button>} /> : <Spin />}
    </div>
  }

  return <div className="tt-agent-settings">
    {modeSwitch}
    <div className="tt-agent-settings-header">
      {view.files.length > 1 && <Segmented
        value={activeFile?.name}
        options={view.files.map(file => ({ value: file.name, label: fileBasename(file.path, file.name) }))}
        onChange={value => { setSelectedName(String(value)); setError(''); setErrorCode('') }}
      />}
      {activeFile && <div className="tt-agent-settings-meta">
        <code className="tt-agent-settings-path">{activeFile.path}</code>
        <span className="tt-agent-settings-format">{activeFile.format.toUpperCase()}</span>
        {!activeFile.exists && <span className="tt-agent-settings-status">{t('capabilities.settings.fileNotCreated')}</span>}
      </div>}
    </div>
    {error && <Alert type="error" showIcon message={error} action={errorCode === 'AGENT_CONFIG_CHANGED' || errorCode === '' ? <Button disabled={!!busy} loading={busy === 'load'} onClick={() => { void reload() }}>{t('capabilities.models.reread')}</Button> : undefined} />}
    {activeFile && <textarea
      className="tt-agent-settings-editor"
      aria-label={t('capabilities.settings.editorLabel')}
      value={content}
      disabled={!!busy}
      spellCheck={false}
      autoCapitalize="off"
      autoCorrect="off"
      placeholder={activeFile.format === 'json' || activeFile.format === 'jsonc' ? '{\n}\n' : ''}
      onChange={event => {
        const next = event.target.value
        setDrafts(prev => ({ ...prev, [activeFile.name]: next }))
      }}
      onKeyDown={event => {
        if (event.key === 'Tab') {
          event.preventDefault()
          const target = event.currentTarget
          const start = target.selectionStart
          const end = target.selectionEnd
          const next = content.slice(0, start) + '  ' + content.slice(end)
          setDrafts(prev => ({ ...prev, [activeFile.name]: next }))
          requestAnimationFrame(() => {
            target.selectionStart = target.selectionEnd = start + 2
          })
        } else if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') {
          event.preventDefault()
          void save()
        }
      }}
    />}
    <p className="tt-agent-settings-hint">{t('capabilities.settings.effectHint')}</p>
    <div className="tt-agent-settings-actions">
      <span className="tt-agent-settings-state" role="status">{t(dirty ? 'capabilities.settings.unsaved' : 'capabilities.settings.savedState')}</span>
      <div className="tt-agent-settings-buttons">
        {activeFile?.format === 'json' && <Button disabled={!!busy} onClick={formatJson}>{t('capabilities.settings.formatJson')}</Button>}
        <Button disabled={!dirty || !!busy} onClick={discard}>{t('capabilities.settings.discard')}</Button>
        <Button type="primary" disabled={!dirty || !!busy} loading={busy === 'save'} onClick={() => { void save() }}>{t('capabilities.save')}</Button>
      </div>
    </div>
  </div>
}
