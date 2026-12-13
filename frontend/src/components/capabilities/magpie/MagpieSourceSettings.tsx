import { useEffect, useId, useRef, useState } from 'react'
import { App } from 'antd'
import { Alert, Button, Checkbox, Input, Popconfirm, Select, Spin } from '../models/model-controls'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import { LogoutIcon, RefreshIcon } from '../../../icons'
import { pluginFailure } from './MagpiePluginImport'
import { pluginCapabilityLabels, type PluginOption, type PluginProvider } from './magpie-provider'
import MagpieAccountCapabilities from './MagpieAccountCapabilities'

type Prompt = { key: string; message: string; type: string; placeholder?: string; options?: { label: string; value: string }[] }
type SignIn = { session: string; url: string; instructions: string; method: string }
export default function MagpieSourceSettings({ sourceId, onChanged, initiallyOpen = false }: {
  sourceId: string
  onChanged: (modelFilterChanged: boolean) => void
  initiallyOpen?: boolean
}) {
  const { t, locale } = useI18n(), { message } = App.useApp()
  const filterHintId = useId()
  const language = locale.split('-')[0]
  const path = '/agent/model-gateway/plugins/sources/' + encodeURIComponent(sourceId)
  const fresh = useRef(false)
  const authSection = useRef<HTMLDetailsElement | null>(null)
  const keyInput = useRef<HTMLInputElement | null>(null)
  const [info, setInfo] = useState<{ provider: PluginProvider; options: Record<string, boolean>; desktopUnavailable: boolean; desktopAppMissing?: boolean } | null>(null)
  const [version, setVersion] = useState(0), [authVersion, setAuthVersion] = useState(0), [error, setError] = useState(''), [busy, setBusy] = useState(false), [signingOut, setSigningOut] = useState(false)
  const [authOpen, setAuthOpen] = useState(initiallyOpen)
  const [method, setMethod] = useState(0), [key, setKey] = useState(''), [code, setCode] = useState(''), [signIn, setSignIn] = useState<SignIn | null>(null), [job, setJob] = useState('')
  const [prompt, setPrompt] = useState<Prompt | null>(null), [inputs, setInputs] = useState<Record<string, string>>({}), [answer, setAnswer] = useState('')
  const reload = (modelFilterChanged = false) => { setVersion(previous => previous + 1); onChanged(modelFilterChanged) }
  useEffect(() => {
    const abort = new AbortController()
    const query = fresh.current ? '?refresh=1' : ''; fresh.current = false
    void api('GET', path + '/info' + query, undefined, { signal: abort.signal }).then(({ data }) => { if (!abort.signal.aborted) { setInfo(data); setError('') } }).catch(cause => { if (!abort.signal.aborted) setError(pluginFailure(cause)) })
    return () => abort.abort()
  }, [path, version])
  useEffect(() => {
    if (!job) return
    const abort = new AbortController(); let timer: ReturnType<typeof setTimeout>, delay = 1000
    const read = async () => {
      if (abort.signal.aborted) return
      if (document.visibilityState === 'hidden') { timer = setTimeout(read, 1000); return }
      try {
        const { data } = await api('GET', path + '/auth-jobs/' + job, undefined, { signal: abort.signal })
        if (abort.signal.aborted) return
        if (data.done) {
          setJob(''); setSignIn(null)
          if (data.ok) {
            setKey(''); setInputs({}); setPrompt(null); setAnswer(''); setCode(''); setAuthOpen(false)
            setAuthVersion(value => value + 1)
            message.success(t('hub.plugin.signedIn'))
            reload()
          } else setError('hub.plugin.signInFailed')
          return
        }
        delay = 1000
      } catch (cause) { if (abort.signal.aborted) return; setError(pluginFailure(cause)); delay = Math.min(delay * 2, 30000) }
      timer = setTimeout(read, delay)
    }
    timer = setTimeout(read, delay)
    return () => { abort.abort(); clearTimeout(timer); void api('DELETE', path + '/auth-jobs/' + job).catch(() => {}) }
  }, [job, path])
  const callback = async (flow: SignIn) => {
    const { data } = await api('POST', path + '/auth', { action: 'callback', session: flow.session, code })
    setJob(data.jobId)
  }
  const login = async (override?: { methodIndex?: number; currentPrompt?: Prompt | null; currentInputs?: Record<string, string>; currentKey?: string }) => {
    if (busy || job || !info) return
    const activeMethod = override?.methodIndex ?? method
    const selected = info.provider.methods[activeMethod]
    if (!selected) return
    const activePrompt = override && 'currentPrompt' in override ? override.currentPrompt : prompt
    const activeInputs = override?.currentInputs ?? inputs
    const activeKey = override?.currentKey ?? key
    setBusy(true); setError('')
    try {
      let next = activeInputs
      if (activePrompt) {
        const { data } = await api('POST', path + '/auth', { action: 'validate', method: activeMethod, key: activePrompt.key, value: answer })
        if (data.invalid) { setError('hub.plugin.invalidAnswer'); return }
        next = { ...activeInputs, [activePrompt.key]: answer }; setInputs(next)
      }
      const { data: question } = await api('POST', path + '/auth', { action: 'prompt', method: activeMethod, inputs: next })
      if (question.prompt) { setPrompt(question.prompt); setAnswer(''); return }
      setPrompt(null)
      const { data } = await api('POST', path + '/auth', { action: selected.type === 'api' ? 'apiKey' : 'authorize', method: activeMethod, key: activeKey, inputs: next })
      if (!data.ok) { setError('hub.plugin.signInFailed'); return }
      if (selected.type === 'api') {
        setKey(''); setInputs({}); setAnswer(''); setAuthOpen(false)
        setAuthVersion(value => value + 1)
        reload()
        message.success(t('hub.plugin.signedIn'))
      } else { const flow = data as SignIn; setSignIn(flow); if (flow.method === 'auto') await callback(flow) }
    } catch (cause) { setError(pluginFailure(cause)) }
    finally { setBusy(false) }
  }
  const reSignIn = () => {
    if (busy || job || signIn || !info || !info.provider.methods.length) return
    setError(''); setPrompt(null); setInputs({}); setAnswer(''); setSignIn(null); setKey(''); setCode('')
    setAuthOpen(true)
    authSection.current?.scrollIntoView?.({ block: 'nearest' })
    if (info.provider.methods.length === 1) {
      setMethod(0)
      const only = info.provider.methods[0]
      if (only.type !== 'api' || only.keyless) void login({ methodIndex: 0, currentPrompt: null, currentInputs: {}, currentKey: '' })
      else requestAnimationFrame(() => keyInput.current?.focus())
    }
  }
  const signOut = async () => {
    if (busy || job || !info) return false
    setBusy(true); setSigningOut(true); setError('')
    try {
      const { data } = await api('POST', path + '/auth', { action: 'signOut' })
      if (data && data.ok === false) { setError('hub.plugin.signOutFailed'); return false }
      setSignIn(null); setPrompt(null); setInputs({}); setAnswer(''); setKey(''); setCode('')
      setAuthOpen(true)
      setAuthVersion(value => value + 1)
      reload()
      message.success(t('hub.plugin.signedOut'))
      return true
    } catch (cause) {
      setError(pluginFailure(cause))
      return false
    } finally {
      setBusy(false); setSigningOut(false)
    }
  }
  const option = async (row: PluginOption, enabled: boolean) => {
    if (!info || busy || job) return
    setBusy(true); setError('')
    const options = { ...info.options, [row.key]: enabled }
    try {
      await api('POST', path + '/options', { options })
      setInfo({ ...info, options })
      reload(row.filtersModels)
    }
    catch (cause) { setError(pluginFailure(cause)) }
    finally { setBusy(false) }
  }
  let loginURL = ''
  try { if (signIn?.url && new URL(signIn.url).protocol === 'https:') loginURL = signIn.url } catch { /* Only browser URLs may be opened. */ }
  const provider = info?.provider
  const selectedMethod = provider?.methods[method] ?? provider?.methods[0]
  const modelFilters = provider?.options?.filter(row => row.filtersModels) ?? []
  const accountOptions = provider?.options?.filter(row => !row.filtersModels) ?? []
  const optionControl = (row: PluginOption, descriptionId?: string) => <Checkbox key={row.key}
    disabled={busy || !!job} checked={info?.options?.[row.key] ?? row.default ?? false}
    aria-describedby={descriptionId} onChange={event => void option(row, event.target.checked)}>
    {row.labels?.[locale] || row.labels?.[language] || row.label}
  </Checkbox>
  const hasActions = provider?.usage || provider?.checkin || provider?.calls
  return <section className="tt-model-plugin-settings" aria-label={t('hub.plugin.settings')} onKeyDown={event=>{if(event.key==='Enter'&&event.target instanceof HTMLInputElement)event.preventDefault()}}>
    {error && <Alert type="error" role="alert" message={t(error)} action={<Button disabled={busy || !!job} onClick={() => { fresh.current = true; setVersion(previous => previous + 1) }}>{t('capabilities.models.reread')}</Button>} />}
    {!info ? !error && <Spin /> : <>
      {info.provider.fellBack && <Alert type="warning" message={t('hub.plugin.refreshRequired')} />}
      {info.desktopUnavailable && <Alert type="warning" message={t('hub.plugin.desktopUnavailable')} />}
      {info.desktopAppMissing && <Alert type="warning" message={t('hub.plugin.desktopMissing')} />}
      {modelFilters.length > 0 && <div className="tt-model-plugin-options" role="group" aria-label={t('hub.plugin.modelFilters')}>
        {modelFilters.map(row => {
          const description = row.descriptions?.[locale] || row.descriptions?.[language] || row.description
          const descriptionId = description ? filterHintId + row.key : undefined
          return <div className="tt-model-plugin-filter" key={row.key}>
            {optionControl(row, descriptionId)}
            {description && <p className="agent-settings-hint" id={descriptionId}>{description}</p>}
          </div>
        })}
      </div>}
      <div className="tt-model-plugin-status">
        <p role="status">{t(info.provider.signedIn ? 'hub.plugin.signedIn' : 'hub.plugin.notSignedIn')}</p>
        {info.provider.signedIn && <div className="tt-model-plugin-status-actions">
          {!authOpen && !signIn && info.provider.methods.length > 0 && <Button icon={<RefreshIcon size={14} />}
            disabled={busy || !!job || info.desktopUnavailable || info.desktopAppMissing}
            onClick={reSignIn}>{t('hub.plugin.reSignIn')}</Button>}
          <Popconfirm title={t('hub.plugin.signOutConfirm')} description={t('hub.plugin.signOutHint')}
            okText={t('hub.plugin.signOut')} onConfirm={signOut}>
            <Button danger icon={<LogoutIcon size={14} />} disabled={busy || !!job || info.desktopUnavailable}
              loading={signingOut}>{t('hub.plugin.signOut')}</Button>
          </Popconfirm>
        </div>}
      </div>
      {!info.provider.signedIn && <p className="agent-settings-hint">{pluginCapabilityLabels(info.provider).map(label => t(label)).join(' · ') || t('hub.plugin.noAccountCapabilities')}</p>}
      {info.provider.signedIn && !info.desktopUnavailable && !info.desktopAppMissing && hasActions && <MagpieAccountCapabilities key={`${path}:${authVersion}`} path={path} provider={info.provider} disabled={busy || !!job} />}
      <details ref={authSection} className="tt-model-source-authorization" open={authOpen || !info.provider.signedIn}
        onToggle={event => { if (info.provider.signedIn) setAuthOpen(event.currentTarget.open) }}>
        <summary>{t('modelInteraction.authorization')}</summary>
        <div hidden={!authOpen && info.provider.signedIn}>
          {info.provider.signedIn && info.provider.renews && <p className="agent-settings-hint">{t('hub.plugin.renewsCredentials')}</p>}
          {info.provider.methods.length > 0 && <label className="agent-settings-field">{t('hub.plugin.loginMethod')}<Select<number> virtual={false} classNames={{ popup: { root: 'tt-capability-select-popup' } }} aria-label={t('hub.plugin.loginMethod')} value={method} disabled={busy || !!job} options={info.provider.methods.map((row, index) => ({ value: index, label: row.labels?.[locale] || row.labels?.[locale.startsWith('zh') ? 'zh' : 'en'] || row.label }))} onChange={value => { setMethod(value); setPrompt(null); setInputs({}); setSignIn(null); setKey(''); setCode('') }} /></label>}
          {selectedMethod?.type === 'api' && !selectedMethod.keyless && <label className="agent-settings-field">{t('agent.models.apiKey')}<Input.Password ref={keyInput} aria-label={t('agent.models.apiKey')} autoComplete="new-password" value={key} visibilityToggle={false} onChange={event => setKey(event.target.value)} /></label>}
          {prompt && <label className="agent-settings-field">{prompt.message}{prompt.type === 'select' ? <Select<string> virtual={false} classNames={{ popup: { root: 'tt-capability-select-popup' } }} aria-label={prompt.message} value={answer || undefined} options={prompt.options} onChange={setAnswer} /> : <Input aria-label={prompt.message} placeholder={prompt.placeholder} value={answer} onChange={event => setAnswer(event.target.value)} />}</label>}
          {!signIn && info.provider.methods.length > 0 && <Button type="primary" disabled={busy || info.desktopUnavailable || info.desktopAppMissing || (!prompt && selectedMethod?.type === 'api' && !selectedMethod.keyless && !key.trim())} loading={busy && !signingOut} onClick={() => void login()}>{t(prompt ? 'hub.plugin.next' : info.provider.signedIn ? 'hub.plugin.reSignIn' : 'hub.plugin.signIn')}</Button>}
          {signIn && <div className="tt-model-plugin-signin">{signIn.instructions && <p>{signIn.instructions}</p>}{loginURL && <a href={loginURL} target="_blank" rel="noreferrer">{t('hub.plugin.openLogin')}</a>}{signIn.method === 'code' && <><Input aria-label={t('hub.plugin.loginCode')} value={code} onChange={event => setCode(event.target.value)} /><Button disabled={!code || !!job} onClick={() => void callback(signIn).catch(cause => setError(pluginFailure(cause)))}>{t('hub.plugin.finishLogin')}</Button></>}{job && <Spin />}<Button onClick={() => { setJob(''); setSignIn(null); setCode('') }}>{t('common.cancel')}</Button></div>}
          {accountOptions.length > 0 && <div className="tt-model-plugin-options">{accountOptions.map(row => optionControl(row))}</div>}
        </div>
      </details>
    </>}
  </section>
}
