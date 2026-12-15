import { usePageEffect } from '../../../page-activity'
import { useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react'
import { Input, Modal, Spin, type InputRef } from 'antd'
import { CheckIcon, ChevronDown, CloseIcon, GearIcon, SearchIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import MobileSubPage from '../../MobileSubPage'
import { useBackDismiss } from '../../shell/useBackDismiss'
import { modelFailure } from './agent-models'
import { reasoningChoices, reasoningCustom, reasoningKnown, reasoningLabel, reasoningValue } from './agent-reasoning'
import { directoryModelId } from '../../capabilities/gateway/gateway-model-catalog'
import ModelCapabilities from '../../capabilities/models/ModelCapabilities'
import type { useAgentModels } from './useAgentModels'
import './agent-model-picker.css'

type Panel = 'model' | 'reasoning'
type Choice = { model: string; effort: string }

export default function AgentModelPicker({ models, disabled, node, openRequest = 0, selectedModel: controlledModel, onSelectModel, hideReasoning = false }: {
  models: ReturnType<typeof useAgentModels>; disabled: boolean; node: string | null; openRequest?: number
  selectedModel?: string; onSelectModel?: (model: string) => Promise<boolean>; hideReasoning?: boolean
}) {
  const { t } = useI18n(), { phone } = useLayout(), optionPrefix = useId()
  const [open, setOpen] = useState<Panel | null>(null), [query, setQuery] = useState('')
  const [pending, setPending] = useState<Choice | null>(null)
  const [localError, setLocalError] = useState<unknown>(null)
  const [geometry, setGeometry] = useState<{ left: number; bottom: number; width: number; height: number }>()
  const handledRequest = useRef(0)
  const modelTrigger = useRef<HTMLButtonElement>(null), effortTrigger = useRef<HTMLButtonElement>(null)
  const search = useRef<InputRef>(null), returnFocus = useRef<HTMLButtonElement | null>(null)
  const choices = useRef<HTMLDivElement>(null)
  const retry = useRef<Choice | null>(null), saving = useRef(false), saveSequence = useRef(0)
  const roleKey = models.role || 'main', role = models.settings?.[roleKey], model = controlledModel || role?.model || '', effort = reasoningValue(role?.reasoningEffort)
  const selectedModel = controlledModel || models.selectedOption || model
  const options = reasoningChoices(role)
  const close = () => setOpen(null)
  useBackDismiss(phone && open === 'reasoning', close)
  useEffect(() => { close(); retry.current = null; saving.current = false; saveSequence.current++; setPending(null); setLocalError(null) }, [node])
  useEffect(() => {
    if (open) return
    returnFocus.current?.focus({ preventScroll: true })
  }, [open])
  usePageEffect(() => {
    if (!open || (phone && open === 'model')) return
    const measure = () => {
      const button = returnFocus.current, card = button?.closest('.agent-compose-card, .tt-composer')
      if (!button || !card) return
      const gap = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--sp-4')) || 0
      const width = Math.min(gap * 32, document.documentElement.clientWidth - gap * 2)
      const top = card.getBoundingClientRect().top
      setGeometry({ width, left: Math.max(gap, Math.min(button.getBoundingClientRect().right - width, document.documentElement.clientWidth - width - gap)), bottom: document.documentElement.clientHeight - top + gap, height: Math.max(0, top - (window.visualViewport?.offsetTop || 0) - gap * 2) })
    }
    measure(); window.addEventListener('resize', measure); window.visualViewport?.addEventListener('resize', measure)
    return () => { window.removeEventListener('resize', measure); window.visualViewport?.removeEventListener('resize', measure) }
  }, [open, phone])
  const show = (panel: Panel) => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    returnFocus.current = (panel === 'model' ? modelTrigger : effortTrigger).current
    retry.current = null; models.clearError?.(); setLocalError(null); setPending(null); setQuery(''); setOpen(panel)
    if (panel === 'model') void models.load?.()
  }
  useEffect(() => {
    if (!openRequest || openRequest === handledRequest.current || disabled || models.busy) return
    handledRequest.current = openRequest
    show('model')
  }, [openRequest, disabled, models.busy])
  const choose = async (choice: Choice) => {
    if (saving.current || models.busy) return
    if (!onSelectModel && choice.model === model && choice.effort === effort) { close(); return }
    const sequence = ++saveSequence.current
    saving.current = true; retry.current = choice; setPending(choice); setLocalError(null)
    try {
      const ok = onSelectModel ? await onSelectModel(choice.model) : await models.apply(choice.model, choice.effort)
      if (ok && sequence === saveSequence.current) close()
    } catch (error) {
      if (sequence === saveSequence.current) setLocalError(error)
    } finally { if (sequence === saveSequence.current) { saving.current = false; setPending(null) } }
  }
  const chooseModel = (name: string) => { if (name === selectedModel) { close(); return }; void choose({ model: name, effort: name === model ? effort : 'default' }) }
  const settings = () => { if (!phone) close(); location.hash = '#/capabilities/models/gateway' }
  const displayName = (id: string) => models.modelNames?.[id] || id
  const callId = (id: string) => {
    const row = models.modelDetails?.[id]
    return row ? directoryModelId(row) : id.replace(/^gateway:/, '')
  }
  const visibleCallId = (id: string) => {
    const value = callId(id)
    if (models.modelKinds?.[id] === 'aggregate' || displayName(id) === value || value.startsWith('roami.gateway/')) return ''
    return value
  }
  const kindLabel = (id: string) => t('agent.models.kind.' + (models.modelKinds?.[id] || 'unknown'))
  const names = [...new Set([selectedModel, ...models.models].filter(Boolean))].filter(name => [name, displayName(name), callId(name), models.modelDetails?.[name]?.name, models.modelDetails?.[name]?.sourceName].some(value => value?.toLowerCase().includes(query.trim().toLowerCase()))).sort((a, b) => Number(models.modelKinds?.[b] === 'aggregate') - Number(models.modelKinds?.[a] === 'aggregate'))
  const title = t(open === 'reasoning' ? 'agent.reasoning.title' : 'agent.composer.model')
  const move = (event: KeyboardEvent<HTMLElement>) => {
    if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
    const buttons = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')]
    if (!buttons.length) return
    event.preventDefault()
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement)
    buttons[event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (event.key === 'ArrowUp' ? -1 : 1) + buttons.length) % buttons.length].focus()
  }
  const content = <div className="agent-model-picker-body" aria-busy={models.busy}>
    {open === 'reasoning' && <>
      {reasoningCustom(effort) && <p className="agent-reasoning-note">{t('agent.reasoning.customCurrent')}</p>}
      {!reasoningKnown(role) && <p className="agent-reasoning-note">{t('agent.reasoning.unknown')}</p>}
    </>}
    {open === 'model' && <Input ref={search} allowClear prefix={<SearchIcon size={16} />} aria-label={t('agent.models.search')} placeholder={t('agent.models.search')} value={query} disabled={models.busy}
      onChange={event => setQuery(event.target.value)} onKeyDown={event => {
        if (event.key === 'Enter' && (names.length || !models.catalogAvailable && query.trim())) { event.preventDefault(); chooseModel(names[0] || query.trim()) }
        if (event.key === 'ArrowDown') { event.preventDefault(); event.currentTarget.closest('.agent-model-picker-body')?.querySelector<HTMLButtonElement>('[role="option"]')?.focus() }
      }} />}
    {(localError || models.error) && <div className="agent-model-picker-error" role="alert"><span>{modelFailure(localError || models.error, t)}</span><button type="button" className="tt-act" disabled={models.busy || models.loading} onClick={() => { if (retry.current) void choose(retry.current); else void models.load?.() }}>{t('agent.retry')}</button></div>}
    {open === 'model' && models.directoryFailed && <div className="agent-model-picker-warning" role="status"><span>{t('modelCapabilities.loadFailed')}</span><button type="button" className="tt-act" onClick={models.retryDirectory}>{t('agent.retry')}</button></div>}
    {open === 'model' && models.loading && <div className="agent-model-picker-loading" role="status" aria-label={t('common.loading')}><Spin size="small" /></div>}
    <div ref={choices} className="agent-model-picker-list" role={open === 'model' ? 'listbox' : 'menu'} aria-label={title} onKeyDown={move}>
      {open === 'model' ? <>
        {names.map(name => <button type="button" role="option" aria-selected={name === selectedModel} aria-label={displayName(name)} aria-describedby={optionPrefix + encodeURIComponent(name) + '-facts ' + optionPrefix + encodeURIComponent(name) + '-kind'} aria-description={visibleCallId(name) ? [kindLabel(name), t('modelIdentity.callId', { model: visibleCallId(name) })].join(', ') : kindLabel(name)} key={name} disabled={models.busy || (!onSelectModel && !role)} onClick={() => chooseModel(name)}>
          <span className="agent-model-identity">
            <span>{displayName(name)}</span>
            {models.modelDetails?.[name] && <small className="tt-model-option-facts">{[visibleCallId(name), models.modelDetails[name].sourceName].filter(Boolean).join(' · ')}</small>}
            <span id={optionPrefix + encodeURIComponent(name) + '-facts'}><ModelCapabilities model={models.modelDetails?.[name]} /></span>
          </span>
          <small id={optionPrefix + encodeURIComponent(name) + '-kind'} className="agent-model-kind">{kindLabel(name)}</small>
          {pending?.model === name ? <Spin size="small" /> : name === selectedModel && <CheckIcon size={18} />}
        </button>)}
        {!models.catalogAvailable && !names.length && !!query.trim() && <button type="button" role="option" aria-selected={false} disabled={models.busy || (!onSelectModel && !role)} onClick={() => chooseModel(query.trim())}><span>{t('agent.models.use', { name: query.trim() })}</span>{pending && <Spin size="small" />}</button>}
        {models.catalogAvailable && !names.length && !models.loading && !models.error && <p className="agent-menu-note">{t('directory.noMatches')}</p>}
        {!models.catalogAvailable && !names.length && !query.trim() && !models.loading && !models.error && <p className="agent-menu-note">{t('agent.models.manual')}</p>}
      </> : options.map(value => <button type="button" role="menuitemradio" aria-label={t(reasoningLabel(value))} aria-checked={effort === value} key={value} disabled={models.busy || !role} onClick={() => { void choose({ model, effort: value }) }}>
        <span className="agent-reasoning-copy"><span>{t(reasoningLabel(value))}</span><small>{t('agent.reasoning.description.' + value)}</small></span><span className="agent-reasoning-mark">{pending?.effort === value ? <Spin size="small" /> : effort === value && <CheckIcon size={18} />}</span>
      </button>)}
    </div>
    {open === 'model' && <p className="agent-menu-note">{t(onSelectModel ? 'composer.sessionModelHint' : roleKey === 'worker' ? 'composer.nativeModelHint' : 'composer.mainModelHint')}</p>}
  </div>
  return <>
    <button type="button" ref={modelTrigger} className="tt-pill conversation-model agent-model-trigger" disabled={disabled || models.busy} aria-label={t('agent.models.trigger', { name: displayName(selectedModel) || t('agent.models.notConfigured') })} aria-haspopup="dialog" aria-expanded={open === 'model'} onClick={() => show('model')}><span>{displayName(selectedModel) || t('agent.composer.model')}</span>{selectedModel && <small className="agent-model-kind">{kindLabel(selectedModel)}</small>}<ChevronDown size={14} /></button>
    {!hideReasoning && !onSelectModel && role && (role.reasoningSupport !== 'unsupported' || effort !== 'default') && <button type="button" ref={effortTrigger} className="tt-pill agent-thinking-trigger" disabled={disabled || models.busy} aria-label={t('agent.reasoning.picker', { effort: t(reasoningLabel(effort)) })} aria-haspopup="dialog" aria-expanded={open === 'reasoning'} onClick={() => show('reasoning')}><span>{t(reasoningLabel(effort))}</span></button>}
    {phone && open === 'model' ? <MobileSubPage title={title} dialogLabel={title} onBack={close} search={false} action={{ label: t('agent.models.settings'), icon: <GearIcon size={20} />, onClick: settings }}>
      <section className="agent-model-picker-page" aria-label={title}>{content}</section>
    </MobileSubPage> : <Modal open={!!open} onCancel={close} footer={null} title={<div className="agent-model-picker-head"><strong>{title}</strong>{open === 'model' && <button type="button" className="tt-act" aria-label={t('agent.models.settings')} onClick={settings}><GearIcon size={18} /></button>}<button type="button" className="tt-act" aria-label={t('common.close')} onClick={close}><CloseIcon size={18} /></button></div>} closable={false} destroyOnClose focusTriggerAfterClose={false}
      width={geometry?.width} className="agent-model-picker-dialog" wrapClassName="agent-model-picker-wrap" style={{ ...(phone ? {} : { left: geometry?.left, bottom: geometry?.bottom }), '--agent-picker-available': geometry ? geometry.height + 'px' : undefined } as CSSProperties}
      afterOpenChange={visible => {
        if (!visible) return
        if (!phone && open === 'model') search.current?.focus()
        if (open === 'reasoning') (choices.current?.querySelector<HTMLButtonElement>('[aria-checked="true"]') || choices.current?.querySelector<HTMLButtonElement>('button'))?.focus({ preventScroll: true })
      }}>
      <div className="agent-model-picker-content" style={{ '--agent-picker-available': geometry ? geometry.height + 'px' : undefined } as CSSProperties}>{content}</div>
    </Modal>}
  </>
}
