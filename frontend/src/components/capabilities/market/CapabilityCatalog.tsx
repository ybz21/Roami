import { useEffect, useState, type ReactNode } from 'react'
import { Alert, Button, Empty, Input, Modal, Popconfirm, Spin, Switch, Tag } from 'antd'
import { api } from '../../../api'
import { ArrowToBottom, CheckIcon, FileTextIcon, GearIcon, PlusIcon, SearchIcon, UploadIcon, TerminalIcon, PlugIcon, PencilIcon } from '../../../icons'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import Markdown from '../../markdown/Markdown'
import MobileSubPage from '../../MobileSubPage'
import CapabilityEditor, { capabilityError } from './CapabilityEditor'
import InstalledSkillDetail, { type SkillInstallState, type SkillTargetInfo } from './InstalledSkillDetail'
import type { ManagedCatalog, ManagedEntry, ManagedKind } from './capability-format'

type Skill = { name: string; description?: string; text: string; version: string; source: string; enabled: boolean; mutable?: boolean; references?: Record<string, { text: string; version: string }>; installedTargets?: Record<string, SkillInstallState> }
type Tool = { name: string; description: string; schema?: unknown; effect?: string; enabled: boolean; mutable?: boolean; source?: string; skill?: string; commands?: { argv: string[] }[] }
type Server = { name: string; displayName?: string; description?: string; transport: string; state: string; tools: number; toolNames?: string[] }
export type Catalog = { skills: Skill[]; skillTargets?: SkillTargetInfo[]; tools: Tool[]; cli?: { name: string; commands: Tool[] }[]; mcp: Server[]; mcpTools?: Tool[]; managed?: ManagedCatalog }
type Entry = { name: string; displayName?: string; description: string; source: string; enabled?: boolean; mutable?: boolean; text?: string; schema?: unknown; references?: Skill['references']; installedTargets?: Skill['installedTargets']; state?: string; tools?: number; toolNames?: string[]; effect?: string; managed?: ManagedEntry; skill?: string; commands?: { argv: string[] }[] }
const DEFAULT_SKILL_TARGETS = ['local', 'claude', 'codex', 'antigravity', 'opencode', 'pi', 'mcode']

export function CapabilityCatalog({ kind, toolbarLead }: { kind: 'skills' | 'cli' | 'mcp' | 'tools'; toolbarLead?: ReactNode }) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const [catalog, setCatalog] = useState<Catalog | null>(null)
  const [error, setError] = useState('')
  const [query, setQuery] = useState('')
  const [version, setVersion] = useState(0)
  const [saving, setSaving] = useState('')
  const [selectedName, setSelectedName] = useState('')
  const [reference, setReference] = useState('')
  const [installTargets, setInstallTargets] = useState<string[]>([])
  const [installingSkill, setInstallingSkill] = useState('')
  const [installNotice, setInstallNotice] = useState('')
  const [installError, setInstallError] = useState('')
  const [cardNotice, setCardNotice] = useState('')
  const [editor, setEditor] = useState<{ importing?: boolean; entry?: ManagedEntry } | null>(null)
  useEffect(() => {
    const abort = new AbortController()
    setError('')
    void api('GET', '/agent/capability-settings', undefined, { signal: abort.signal }).then(({ data }) => { if (!abort.signal.aborted) setCatalog(data) }).catch(() => { if (!abort.signal.aborted) setError(t('capabilities.error.failed')) })
    return () => abort.abort()
  }, [version, t])
  const managed = kind === 'tools' ? {} : catalog?.managed?.[kind] || {}
  const rows: Entry[] = kind === 'skills' ? (catalog?.skills || []).map(skill => ({ ...skill, description: ['roami', 'browser_use'].includes(skill.name) ? t('agent.capabilities.skillDescription.' + skill.name) : skill.description || t('agent.capabilities.skillFallback'), managed: managed[skill.name] }))
    : kind === 'mcp' ? (catalog?.mcp || []).map(server => ({ ...server, source: server.transport, displayName: server.displayName || managed[server.name]?.displayName, description: server.description || managed[server.name]?.description || '', managed: managed[server.name] }))
    : (kind === 'tools' ? catalog?.tools || [] : (catalog?.cli || []).flatMap(group => group.commands).filter(tool => !tool.name.startsWith('mcp_'))).map(tool => ({ ...tool, description: kind === 'tools' && ['read', 'bash', 'edit', 'write', 'tool_list', 'delegate', 'ask_user', 'computer_open', 'computer_observe', 'computer_act'].includes(tool.name) ? t('agent.capabilities.toolDescription.' + tool.name) : ['roami', 'roami chrome'].includes(tool.name) ? t('agent.capabilities.cliDescription.' + tool.name) : tool.description, source: tool.source || 'builtin', managed: managed[tool.name.replace(/^cli_/, '')] }))
  const filtered = rows.filter(row => `${row.displayName || row.name} ${row.name} ${row.description}`.toLowerCase().includes(query.trim().toLowerCase()))
  const selected = rows.find(row => row.name === selectedName)
  const change = async (row: Entry, enabled: boolean) => {
    if (saving) return
    setSaving(row.name); setError('')
    try {
      const { data } = await api('PUT', '/agent/capability-settings', { kind: kind === 'skills' ? 'skills' : 'tools', name: row.name, enabled })
      setCatalog(data)
    } catch (caught: any) { setError(capabilityError(caught.message, t)) }
    finally { setSaving('') }
  }
  const remove = async (row: Entry) => {
    if (!row.managed || saving) return
    setSaving(row.name); setError('')
    try {
      const { data } = await api('DELETE', '/agent/capability-imports/' + kind + '/' + encodeURIComponent(row.managed.name))
      setCatalog(data); setSelectedName('')
    } catch (caught: any) { setError(capabilityError(caught.message, t)) }
    finally { setSaving('') }
  }
  const connect = async (row: Entry) => {
    if (saving) return
    setSaving(row.name); setError('')
    try {
      const { data } = await api('POST', '/agent/capability-imports/mcp/' + encodeURIComponent(row.name) + '/connect')
      setCatalog(data)
    } catch (caught: any) {
      setError(capabilityError(caught.message, t))
      try { const { data } = await api('GET', '/agent/capability-settings'); setCatalog(data) } catch { /* Keep the current catalog during recovery. */ }
    }
    finally { setSaving('') }
  }
  const availableTargets: SkillTargetInfo[] = catalog?.skillTargets?.length
    ? catalog.skillTargets
    : DEFAULT_SKILL_TARGETS.map(id => ({ id, path: '', detected: id === 'local' }))
  const detectedTargetIds = (() => {
    const detected = availableTargets.filter(item => item.detected).map(item => item.id)
    return detected.length ? detected : ['local']
  })()
  const skillSyncSummary = (row: Entry) => {
    const states = detectedTargetIds.map(id => row.installedTargets?.[id] || 'missing')
    const installed = states.filter(state => state === 'installed').length
    const total = detectedTargetIds.length
    const state: SkillInstallState = installed === total ? 'installed' : states.some(item => item === 'installed' || item === 'outdated') ? 'outdated' : 'missing'
    return { state, installed, total }
  }
  const openDetail = (name: string) => {
    setSelectedName(name)
    setReference('')
    setInstallNotice('')
    setInstallError('')
    setInstallTargets(detectedTargetIds)
  }
  const installToAgents = async (row: Entry, targets: string[], fromCard = false) => {
    if (installingSkill || !targets.length) return
    setInstallingSkill(row.name); setError(''); setInstallError(''); setInstallNotice(''); setCardNotice('')
    try {
      const response = await api('POST', '/agent/capability-skills/' + encodeURIComponent(row.name) + '/install', { targets })
      if (response.catalog) setCatalog(response.catalog)
      const notice = t('capabilities.skills.installedCount', { name: label(row), count: targets.length })
      if (fromCard) setCardNotice(notice)
      else setInstallNotice(notice)
    } catch (caught: any) {
      const message = capabilityError(caught.message, t)
      if (fromCard) setError(message)
      else setInstallError(message)
    } finally {
      setInstallingSkill('')
    }
  }
  const source = (row: Entry) => kind === 'mcp' ? t('capabilities.transport.' + row.source) : t('capabilities.source.' + (row.managed ? 'managed' : row.source === 'builtin' ? 'builtin' : 'configured'))
  const label = (row: Entry) => row.displayName || row.managed?.displayName || row.managed?.name || row.name
  const actions = (row: Entry) => <div className="tt-capability-actions">
    {kind === 'mcp' && row.state !== 'connected' && <Button loading={saving === row.name} disabled={!!saving} onClick={() => { void connect(row) }}>{t('capabilities.connect')}</Button>}
    {row.managed && <>
      <Button disabled={!!saving} onClick={() => setEditor({ entry: row.managed })}>{t('capabilities.edit')}</Button>
      <Popconfirm title={t('capabilities.removeConfirm', { name: label(row) })} onConfirm={() => remove(row)}><Button danger disabled={!!saving}>{t('capabilities.remove')}</Button></Popconfirm>
    </>}
  </div>
  const detail = selected && kind !== 'skills' && <div className="tt-capability-detail">
    <div className="tt-capability-detail-meta"><Tag>{source(selected)}</Tag>{selected.state && <Tag>{t('agent.capabilities.mcp.' + selected.state)}</Tag>}</div>
    {selected.description && <p>{selected.description}</p>}
    {kind === 'mcp' && !!selected.tools && <p>{t('capabilities.toolCount', { count: new Intl.NumberFormat(locale).format(selected.tools) })}</p>}
    {actions(selected)}
    {selected.skill && <details><summary>{t('capabilities.relatedSkill', { name: selected.skill })}</summary><Markdown>{catalog?.skills.find(skill => skill.name === selected.skill)?.text.replace(/^---\n[\s\S]*?\n---\n/, '') || ''}</Markdown></details>}
    {kind === 'mcp' && !!selected.toolNames?.length && <div className="tt-capability-remote-tools">
      <h3>{t('capabilities.serverTools')}</h3>
      {(catalog?.mcpTools || (catalog?.cli || []).flatMap(group => group.commands)).filter(tool => selected.toolNames?.includes(tool.name)).map(tool => <div className="tt-capability-remote-tool" key={tool.name}><span><strong>{tool.name}</strong><small>{tool.description}</small></span><Switch aria-label={t('agent.capabilities.enable', { name: tool.name })} checked={tool.enabled} disabled={!!saving} loading={saving === tool.name} onChange={enabled => { void change({ ...tool, source: 'external' }, enabled) }} /></div>)}
    </div>}
    {error && <Alert type="error" message={error} />}
    <pre>{JSON.stringify(selected.managed || selected.schema || { transport: selected.source, state: selected.state, tools: selected.tools }, null, 2)}</pre>
  </div>
  const skillReader = selected && kind === 'skills' && <InstalledSkillDetail
    name={selected.name}
    title={label(selected)}
    sourceLabel={source(selected)}
    description={selected.description}
    text={selected.text || ''}
    references={selected.references}
    reference={reference}
    onReference={setReference}
    enabled={selected.enabled}
    mutable={selected.mutable}
    managed={selected.managed}
    saving={saving === selected.name}
    onToggle={enabled => { void change(selected, enabled) }}
    onEdit={() => selected.managed && setEditor({ entry: selected.managed })}
    onRemove={() => { void remove(selected) }}
    phone={phone}
    availableTargets={availableTargets}
    installedTargets={selected.installedTargets}
    selectedTargets={installTargets}
    onSelectedTargets={setInstallTargets}
    installing={installingSkill === selected.name}
    installNotice={installNotice}
    installError={installError}
    onInstallSelected={() => { void installToAgents(selected, installTargets) }}
    onInstallAll={() => { const allIds = availableTargets.map(item => item.id); setInstallTargets(allIds); void installToAgents(selected, allIds) }}
    onBack={() => setSelectedName('')}
  />
  return <section className={'tt-capability-catalog' + (kind === 'skills' ? ' tt-skills-catalog' : '')} data-kind={kind}>
    <div className="tt-capability-catalog-body" hidden={Boolean(skillReader && !phone)}>
      <div className="tt-capability-toolbar">
        {toolbarLead}
        <Input prefix={<SearchIcon size={16} />} aria-label={t('agent.capabilities.search')} placeholder={t('agent.capabilities.search')} value={query} onChange={event => setQuery(event.target.value)} allowClear />
        {kind !== 'tools' && <div className="tt-capability-toolbar-actions"><Button icon={<UploadIcon size={16} />} onClick={() => setEditor({ importing: true })}>{t('capabilities.uploadFile')}</Button><Button type="primary" icon={<PlusIcon size={16} />} onClick={() => setEditor({})}>{t('capabilities.createAction.' + kind)}</Button></div>}
      </div>
      {cardNotice && <Alert className="tt-capability-alert" type="success" showIcon closable message={cardNotice} onClose={() => setCardNotice('')} />}
      {error && <Alert className="tt-capability-alert" type="error" showIcon message={error} action={<Button onClick={() => setVersion(value => value + 1)}>{t('agent.retry')}</Button>} />}
      {!catalog && !error && <Spin />}
      {catalog && !filtered.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('agent.capabilities.empty')} />}
      <div className="tt-capability-list">{filtered.map(row => {
        const sync = kind === 'skills' ? skillSyncSummary(row) : null
        return <article className="tt-capability-row" key={row.name}>
          <div className="tt-capability-cardhead"><span className="tt-capability-icon">{kind === 'skills' ? <FileTextIcon size={24} /> : kind === 'cli' ? <TerminalIcon size={24} /> : kind === 'mcp' ? <PlugIcon size={24} /> : <GearIcon size={24} />}</span>
            <span className="tt-capability-source">{source(row)}</span>
            <div className="tt-capability-state">{row.mutable ? <Switch aria-label={t('agent.capabilities.enable', { name: row.name })} checked={row.enabled} disabled={!!saving} loading={saving === row.name} onChange={enabled => { void change(row, enabled) }} /> : row.state ? <span className={'tt-capability-connection ' + row.state}><i aria-hidden="true" />{t('agent.capabilities.mcp.' + row.state)}</span> : <span className="tt-capability-fixed">{t('capabilities.fixed')}</span>}</div>
          </div>
          <button type="button" className="tt-capability-open" onClick={() => openDetail(row.name)}><strong>{label(row)}</strong></button>
          {row.description && <p className="tt-capability-description">{row.description}</p>}
          {sync && <div className={'tt-skill-sync-line ' + sync.state}><i aria-hidden="true" /><span>{sync.state === 'installed' ? t('capabilities.skills.cardSynced', { count: sync.installed }) : sync.state === 'outdated' ? t('capabilities.skills.cardPartial', { installed: sync.installed, total: sync.total }) : t('capabilities.skills.cardNotInstalled')}</span></div>}
          <div className="tt-capability-cardfooter"><button type="button" className="tt-act" onClick={() => openDetail(row.name)}>{t(kind === 'skills' ? 'agent.capabilities.content' : kind === 'mcp' ? 'agent.capabilities.connectionDetails' : row.commands ? 'capabilities.commands' : 'agent.capabilities.parameters')}</button>
            <div>{sync && (sync.state === 'installed'
              ? <button type="button" className="tt-act ok" disabled={!!saving || !!installingSkill} onClick={() => openDetail(row.name)}><CheckIcon size={14} />{t('capabilities.skills.installedToAgents')}</button>
              : <button type="button" className="tt-act" disabled={!!saving || !!installingSkill} onClick={() => { void installToAgents(row, detectedTargetIds, true) }}><ArrowToBottom size={14} />{t(installingSkill === row.name ? 'capabilities.skills.installing' : sync.state === 'outdated' ? 'capabilities.skills.oneClickUpdate' : 'capabilities.skills.oneClickInstall')}</button>
            )}{kind === 'mcp' && row.state !== 'connected' && <button type="button" className="tt-act" disabled={!!saving} onClick={() => { void connect(row) }}>{t(saving === row.name ? 'capabilities.connecting' : 'capabilities.connect')}</button>}{row.managed && <button type="button" className="tt-act" disabled={!!saving} onClick={() => setEditor({ entry: row.managed })}><PencilIcon size={14} />{t('capabilities.edit')}</button>}</div>
          </div>
        </article>
      })}</div>
    </div>
    {skillReader && (phone ? <MobileSubPage title={label(selected)} search={false} onBack={() => setSelectedName('')}>{skillReader}</MobileSubPage> : skillReader)}
    {detail && (phone ? <MobileSubPage title={label(selected)} onBack={() => setSelectedName('')}><div className="tt-capability-detail-scroll">{detail}</div></MobileSubPage>
      : <Modal open title={label(selected)} footer={null} onCancel={() => setSelectedName('')} width="min(var(--content-form), calc(100vw - var(--sp-5) * 2))" className="tt-capability-modal">{detail}</Modal>)}
    {editor && kind !== 'tools' && <CapabilityEditor kind={kind as ManagedKind} {...editor} onClose={() => setEditor(null)} onSaved={data => { setCatalog(data); setEditor(null); setError('') }} />}
  </section>
}
