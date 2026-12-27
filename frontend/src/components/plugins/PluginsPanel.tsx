import { usePageEffect } from '../../page-activity'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { nodeApi } from '../cluster/node-url'
import {
  Alert, Button, Card, Checkbox, Descriptions, Divider, Empty, Form, Input, List, Modal, Popconfirm, Select,
  Space, Spin, Switch, Table, Tabs, Tag, Typography, Upload, message,
} from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import HostMonitorPanel from './HostMonitorPanel'
import KeepalivePanel from './KeepalivePanel'
import ConnectorConfigDrawer, { type ConnectorAccountSummary } from './ConnectorConfigDrawer'
import PluginLogo from './plugin-logos'
import PluginWebview from './PluginWebview'
import type { PluginViewContrib } from './plugin-bridge'
import CronPage from '../cron/CronPage'
import { cronView } from '../cron/cron-api'
import { BackLink } from '../BackButton'
import MobileSubPage from '../MobileSubPage'
import { useLayout } from '../../layout'
import { pollWhileVisible } from '../../visible-poll'
import { ChatIcon, Disclosure, GearIcon, SearchIcon, UploadIcon } from '../../icons'
import { cronPluginId, cronRoute, decodeRouteSegment } from '../../route-hash'
import './plugins.css'

// 现有 builtin 宿主侧面板(Phase 2/3 将迁入插件自身 ui/ 后通过 contributes.views 渲染)
const HOST_MONITOR_ID = 'roam.host-monitor'
const KEEPALIVE_ID = 'roam.keepalive'

type LocaleText = Record<string, string> | undefined

type ConfigField = {
  key: string
  group?: string
  title?: LocaleText
  description?: LocaleText
  secret?: boolean
  options?: string[]
  placeholder?: string
}

type ConfigGroup = {
  key: string
  title?: LocaleText
  description?: LocaleText
}

type ConnectorCatalogEntry = {
  id: string
  connectorKind?: string
  icon?: string
  title?: LocaleText
  description?: LocaleText
  capabilities?: string[]
}

type Manifest = {
  id: string
  name: string
  category?: string
  icon?: string
  version: string
  displayName?: LocaleText
  description?: LocaleText
  runtime?: { kind?: string; resident?: boolean }
  permissions?: Record<string, any>
  contributes?: {
    commands?: { id: string; title?: LocaleText }[]
    notificationSinks?: { id: string; events?: string[] }[]
    configGroups?: ConfigGroup[]
    configFields?: ConfigField[]
    views?: PluginViewContrib[]
    connectors?: ConnectorCatalogEntry[]
  }
}

type RegisteredPlugin = { manifest: Manifest; enabled: boolean; installed: string }

const isBuiltin = (p: RegisteredPlugin) => (p.manifest.runtime?.kind || 'builtin') === 'builtin'

type AuditEntry = {
  time: string; plugin: string; actor: string; action: string
  target?: string; decision: string; result?: string
}

function lt(text: LocaleText, locale: string): string {
  if (!text) return ''
  return text[locale] || text['zh-CN'] || Object.values(text)[0] || ''
}

function sortedSubpageViews(manifest: Manifest, phone: boolean): PluginViewContrib[] {
  const views = manifest.contributes?.views || []
  return views
    .filter(v => (v.slot || 'subpage') !== 'nodeInspector')
    .filter(v => !phone || v.supportsMobile !== false)
    .slice()
    .sort((a, b) => (a.order ?? 0) - (b.order ?? 0))
}

const STANDARD_TABS = new Set(['config', 'commands', 'perms', 'audit'])

function resolvePluginTabFromSubPath(plugin: RegisteredPlugin, subPath: string[], phone: boolean, fallbackTab?: string): { tab: string; viewSubRoute: string } {
  const m = plugin.manifest
  if (m.id === cronPluginId) return { tab: 'jobs', viewSubRoute: '' }
  const views = sortedSubpageViews(m, phone)
  const first = decodeRouteSegment(subPath[0] || '')
  if (first) {
    if (views.some(v => v.id === first)) {
      const rest = subPath.slice(1).map(decodeRouteSegment).filter(Boolean).join('/')
      return { tab: `view:${first}`, viewSubRoute: rest }
    }
    if ((first === 'monitor' && m.id === HOST_MONITOR_ID)
      || (first === 'guards' && m.id === KEEPALIVE_ID)
      || STANDARD_TABS.has(first)) {
      return { tab: first, viewSubRoute: '' }
    }
  }
  if (fallbackTab) return { tab: fallbackTab, viewSubRoute: '' }
  if (views.length) return { tab: `view:${views[0].id}`, viewSubRoute: '' }
  if (m.id === HOST_MONITOR_ID) return { tab: 'monitor', viewSubRoute: '' }
  if (m.id === KEEPALIVE_ID) return { tab: 'guards', viewSubRoute: '' }
  return { tab: 'config', viewSubRoute: '' }
}

function pluginTabRouteSegment(tabKey: string): string {
  return tabKey.startsWith('view:') ? tabKey.slice(5) : tabKey
}

type PluginNavigation = { onNav: (route: string) => void; onOpenSession?: (name: string) => void }

export default function PluginsPanel({ initialId, onSelect, subPath = [], onNav, onOpenSession }: PluginNavigation & {
  initialId?: string; onSelect?: (id: string, tab?: string) => void; subPath?: string[]
}) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const [plugins, setPlugins] = useState<RegisteredPlugin[]>([])
  const [daemon, setDaemon] = useState<boolean | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)
  const [query, setQuery] = useState('')
  const [categoryFilter, setCategoryFilter] = useState<'all' | 'connectors' | 'plugins'>('all')
  const [saving, setSaving] = useState('')
  const [selected, setSelected] = useState(initialId || '')
  const [detailTab, setDetailTab] = useState<string>()
  const [installOpen, setInstallOpen] = useState(false)
  const [connectorAccounts, setConnectorAccounts] = useState<ConnectorAccountSummary[]>([])
  const [drawerTarget, setDrawerTarget] = useState<{ pluginId: string; entry: ConnectorCatalogEntry; title: string } | null>(null)

  const loadConnectorAccounts = useCallback(async (rows: RegisteredPlugin[]) => {
    const bridge = rows.find(p => (p.manifest.contributes?.connectors?.length || 0) > 0 && p.enabled)
    if (!bridge) { setConnectorAccounts([]); return }
    try {
      const res: { items?: ConnectorAccountSummary[] } = await api('POST', `/plugins/${encodeURIComponent(bridge.manifest.id)}/run`, { command: 'im-bridge.accounts-list', args: {} })
      setConnectorAccounts(res?.items || [])
    } catch {
      setConnectorAccounts([])
    }
  }, [])

  const reload = useCallback(async () => {
    setError(false)
    try {
      const rows: RegisteredPlugin[] = await api('GET', '/plugins')
      setPlugins(rows || [])
      void loadConnectorAccounts(rows || [])
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }, [loadConnectorAccounts])
  useEffect(() => { void reload() }, [reload])
  usePageEffect(() => {
    const poll = pollWhileVisible(async signal => {
      const status = await api('GET', '/plugin/status', undefined, { signal })
      if (!signal.aborted) setDaemon(!!status?.daemon)
    }, 5000)
    return poll.stop
  }, [])
  useEffect(() => { setSelected(initialId || '') }, [initialId])

  const current = useMemo(() => plugins.find(p => p.manifest.id === selected), [plugins, selected])
  const name = (p: RegisteredPlugin) => lt(p.manifest.displayName, locale) || p.manifest.name
  const q = query.trim().toLowerCase()
  const connectorEntries = useMemo(() => {
    const out: { plugin: RegisteredPlugin; entry: ConnectorCatalogEntry; title: string; desc: string }[] = []
    for (const p of plugins) {
      if (p.manifest.category !== 'connector') continue
      for (const entry of p.manifest.contributes?.connectors || []) {
        const title = lt(entry.title, locale) || entry.id
        const desc = lt(entry.description, locale)
        if (!q || `${title} ${desc} ${entry.id} ${entry.connectorKind || ''} ${p.manifest.id} ${name(p)}`.toLowerCase().includes(q)) {
          out.push({ plugin: p, entry, title, desc })
        }
      }
    }
    return out
  }, [plugins, locale, q])
  const hasConnectors = useMemo(() => plugins.some(p => p.manifest.category === 'connector' && (p.manifest.contributes?.connectors?.length || 0) > 0), [plugins])
  const filtered = plugins.filter(p => {
    if (p.manifest.category === 'connector' && (p.manifest.contributes?.connectors?.length || 0) > 0) return false
    return `${name(p)} ${p.manifest.id} ${lt(p.manifest.description, locale)}`.toLowerCase().includes(q)
  })
  const showConnectors = hasConnectors && (categoryFilter === 'all' || categoryFilter === 'connectors') && connectorEntries.length > 0
  const showPlugins = (categoryFilter === 'all' || categoryFilter === 'plugins') && filtered.length > 0
  const hasAnyVisible = showConnectors || showPlugins
  const open = (id: string, tab?: string) => {
    setDetailTab(tab)
    setSelected(id)
    onSelect?.(id, tab)
  }
  const close = () => { setDetailTab(undefined); setSelected(''); onSelect?.('') }
  const toggle = async (p: RegisteredPlugin, enabled: boolean) => {
    if (saving) return
    setSaving(p.manifest.id)
    try {
      await api('POST', `/plugins/${encodeURIComponent(p.manifest.id)}/${enabled ? 'enable' : 'disable'}`)
      setPlugins(rows => rows.map(row => row.manifest.id === p.manifest.id ? { ...row, enabled } : row))
      message.success(t(enabled ? 'plugins.enabled' : 'plugins.disabled'))
    } catch (e: any) {
      message.error(e.message)
    } finally {
      setSaving('')
    }
  }

  // URL-backed 独立二级全页面:桌面端铺满整个工作区(无弹窗 Modal),手机端复用 MobileSubPage(单返回栏+单滚动容器)
  if (selected) {
    if (!current) {
      const fallbackBody = loading
        ? <div className="tt-plugin-loading"><Spin /></div>
        : error
          ? <div className="tt-plugin-subpage-pane"><Alert type="error" showIcon message={t('plugins.loadFailed')}
              action={<Button onClick={() => { void reload() }}>{t('agent.retry')}</Button>} /></div>
          : <div className="tt-plugin-subpage-pane"><Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('plugins.noResults')} /></div>
      if (phone) {
        return <MobileSubPage title={selected} onBack={close} manageHistory={!onSelect} search={false}>
          <div className="tt-capability-detail-scroll">{fallbackBody}</div>
        </MobileSubPage>
      }
      return <section className="tt-plugin-subpage" aria-label={selected}>
        <div className="tt-plugin-subpage-head">
          <BackLink href="#/capabilities/plugins" onClick={e => { e.preventDefault(); close() }} />
          <h2 className="tt-plugin-subpage-title">{selected}</h2>
        </div>
        <div className="tt-plugin-subpage-body">{fallbackBody}</div>
      </section>
    }

    const isCron = current.manifest.id === cronPluginId
    const cronTitle = isCron ? cronView(subPath, t).title : undefined
    const resolved = resolvePluginTabFromSubPath(current, subPath, phone, detailTab)
    const activeView = resolved.tab.startsWith('view:')
      ? sortedSubpageViews(current.manifest, phone).find(v => `view:${v.id}` === resolved.tab)
      : undefined
    const mobileWebviewFill = phone && !!activeView && (activeView.slot || 'subpage') === 'subpage'
    const detail = <PluginSubPageContent
      key={current.manifest.id}
      plugin={current}
      initialTab={detailTab}
      subPath={subPath}
      urlBacked={!!onSelect}
      locale={locale}
      phone={phone}
      t={t}
      cronDetail={!!cronTitle}
      saving={saving === current.manifest.id}
      onToggle={enabled => { void toggle(current, enabled) }}
      onBack={close}
      onNav={onNav}
      onOpenSession={onOpenSession}
      onChanged={() => { close(); void reload() }}
      connectorAccounts={connectorAccounts}
      onReloadConnectors={() => { void loadConnectorAccounts(plugins) }}
    />

    if (phone) {
      return <MobileSubPage
        title={cronTitle ?? name(current)}
        onBack={cronTitle ? () => onNav(cronRoute) : close}
        manageHistory={!onSelect}
        search={isCron ? undefined : false}
        keepBottomNav={isCron}
      >
        <div className={mobileWebviewFill ? 'tt-plugin-mobile-webview' : 'tt-capability-detail-scroll'} key={isCron ? subPath.join('/') : current.manifest.id}>
          {detail}
        </div>
      </MobileSubPage>
    }

    return detail
  }

  return (
    <section className="tt-capability-catalog tt-plugin-catalog" data-kind="plugins">
      <div className="tt-capability-toolbar">
        <Input prefix={<SearchIcon size={16} />} aria-label={t('plugins.search')} placeholder={t('plugins.search')}
          value={query} onChange={event => setQuery(event.target.value)} allowClear />
        <div className="tt-capability-toolbar-actions">
          {hasConnectors && (
            <div className="tt-plugin-cat-tabs" role="tablist" aria-label={t('plugins.title')}>
              {(['all', 'connectors', 'plugins'] as const).map(key => (
                <button
                  key={key}
                  type="button"
                  role="tab"
                  aria-selected={categoryFilter === key}
                  className={categoryFilter === key ? 'tt-plugin-cat-tab active' : 'tt-plugin-cat-tab'}
                  onClick={() => setCategoryFilter(key)}
                >
                  {t(`plugins.filter.${key}`)}
                </button>
              ))}
            </div>
          )}
          <Button type="primary" icon={<UploadIcon size={16} />} onClick={() => setInstallOpen(true)}>{t('plugins.install')}</Button>
        </div>
      </div>
      {daemon === false && <Alert className="tt-plugin-alert" type="warning" showIcon message={t('plugins.daemonStopped')} />}
      {error && <Alert className="tt-plugin-alert" type="error" showIcon message={t('plugins.loadFailed')}
        action={<Button onClick={() => { void reload() }}>{t('agent.retry')}</Button>} />}
      {loading ? <div className="tt-plugin-loading"><Spin /></div>
        : !hasAnyVisible ? !error && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t(query.trim() ? 'plugins.noResults' : 'plugins.empty')} />
          : <div className="tt-plugin-sections">
            {showConnectors && (
              <section className="tt-plugin-section" aria-label={t('plugins.category.connectors')}>
                <div className="tt-plugin-section-head">
                  <div className="tt-plugin-section-title-row">
                    <h3 className="tt-plugin-section-title">{t('plugins.category.connectors')}</h3>
                    {connectorEntries[0] && (
                      <button
                        type="button"
                        className="tt-plugin-workspace-pill"
                        onClick={() => open(connectorEntries[0].plugin.manifest.id)}
                      >
                        <ChatIcon size={13} />
                        <span>{t('plugins.connector.openWorkspace')}</span>
                        {connectorAccounts.length > 0 && (
                          <span className="tt-plugin-workspace-count">{connectorAccounts.length}</span>
                        )}
                      </button>
                    )}
                  </div>
                  <p className="tt-plugin-section-desc">{t('plugins.category.connectorsDesc')}</p>
                </div>
                <div className="tt-plugin-flat-grid">
                  {connectorEntries.map(({ plugin, entry, title, desc }) => {
                    const count = connectorAccounts.filter(a => a.platform === entry.id).length
                    return (
                      <article className="tt-plugin-flat-row" key={`${plugin.manifest.id}:${entry.id}`} aria-label={title}>
                        <span className="tt-plugin-row-logo" aria-hidden="true">
                          <PluginLogo pluginId={plugin.manifest.id} icon={entry.icon} connectorId={entry.id} size={22} />
                        </span>
                        <div className="tt-plugin-row-main">
                          <div className="tt-plugin-row-title">
                            <button
                              type="button"
                              className="tt-capability-open tt-plugin-row-name"
                              onClick={() => setDrawerTarget({ pluginId: plugin.manifest.id, entry, title })}
                            >
                              <strong>{title}</strong>
                            </button>
                            <span className={count > 0 ? 'tt-plugin-row-pill ok' : 'tt-plugin-row-pill'}>
                              {count > 0 ? t('plugins.connector.connectedCount', { n: count }) : t('plugins.connector.notConnected')}
                            </span>
                          </div>
                          {desc && <p className="tt-plugin-row-desc">{desc}</p>}
                        </div>
                        <div className="tt-plugin-row-end">
                          {count > 0 && (
                            <button
                              type="button"
                              className="tt-act"
                              onClick={() => open(plugin.manifest.id)}
                            >
                              {t('plugins.connector.viewMessages')}
                            </button>
                          )}
                          <button
                            type="button"
                            className="tt-act"
                            onClick={() => setDrawerTarget({ pluginId: plugin.manifest.id, entry, title })}
                          >
                            {count > 0 ? t('plugins.connector.open') : t('plugins.connector.connect')}
                          </button>
                        </div>
                      </article>
                    )
                  })}
                </div>
              </section>
            )}
            {showPlugins && (
              <section className="tt-plugin-section" aria-label={t('plugins.category.plugins')}>
                {hasConnectors && (
                  <div className="tt-plugin-section-head">
                    <h3 className="tt-plugin-section-title">{t('plugins.category.plugins')}</h3>
                    <p className="tt-plugin-section-desc">{t('plugins.category.pluginsDesc')}</p>
                  </div>
                )}
                <div className="tt-plugin-flat-grid">
                  {filtered.map(plugin => (
                    <article className="tt-plugin-flat-row" key={plugin.manifest.id} aria-label={name(plugin)}>
                      <span className="tt-plugin-row-logo" aria-hidden="true">
                        <PluginLogo pluginId={plugin.manifest.id} icon={plugin.manifest.icon} size={24} />
                      </span>
                      <div className="tt-plugin-row-main">
                        <div className="tt-plugin-row-title">
                          <button type="button" className="tt-capability-open tt-plugin-row-name" onClick={() => open(plugin.manifest.id)}>
                            <strong>{name(plugin)}</strong>
                          </button>
                          <span className="tt-plugin-row-pill">{t(isBuiltin(plugin) ? 'capabilities.source.builtin' : 'capabilities.source.managed')}</span>
                          <span className="tt-plugin-row-ver">{plugin.manifest.version}</span>
                        </div>
                        <p className="tt-plugin-row-desc">{lt(plugin.manifest.description, locale)}</p>
                      </div>
                      <div className="tt-plugin-row-end">
                        {!isBuiltin(plugin) && (
                          <Switch
                            size="small"
                            aria-label={t('agent.capabilities.enable', { name: name(plugin) })}
                            checked={plugin.enabled}
                            disabled={!!saving}
                            loading={saving === plugin.manifest.id}
                            onChange={enabled => { void toggle(plugin, enabled) }}
                          />
                        )}
                        {!!plugin.manifest.contributes?.configFields?.length && (
                          <button type="button" className="tt-act" onClick={() => open(plugin.manifest.id, 'config')}>
                            <GearIcon size={14} />{t('plugins.tabConfig')}
                          </button>
                        )}
                      </div>
                    </article>
                  ))}
                </div>
              </section>
            )}
          </div>}
      <ConnectorConfigDrawer
        open={!!drawerTarget}
        pluginId={drawerTarget?.pluginId || ''}
        connectorId={drawerTarget?.entry.id || ''}
        connectorIcon={drawerTarget?.entry.icon}
        title={drawerTarget?.title || ''}
        accounts={connectorAccounts}
        onClose={() => setDrawerTarget(null)}
        onChanged={() => { void loadConnectorAccounts(plugins) }}
        onOpenWorkspace={() => { if (drawerTarget) open(drawerTarget.pluginId) }}
      />
      <InstallModal open={installOpen} locale={locale} t={t} onClose={() => setInstallOpen(false)}
        onDone={() => { setInstallOpen(false); void reload() }} />
    </section>
  )
}

// ── 安装入口:上传 .tgz 插件包,或安装开发机上的本地目录 ──
function InstallModal({ open, onClose, onDone, locale, t }: {
  open: boolean; onClose: () => void; onDone: () => void; locale: string
  t: (k: string, vars?: Record<string, string | number>) => string
}) {
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState(false)

  const finish = () => {
    message.success(t('plugins.installedOk'))
    setPath('')
    onDone()
  }

  const uploadPkg = async (file: File) => {
    setBusy(true)
    try {
      const form = new FormData()
      form.append('file', file)
      const r = await fetch(nodeApi('/plugin/install'), { method: 'POST', body: form })
      const data = await r.json().catch(() => null)
      if (!r.ok) throw new Error(data?.error?.message || data?.error?.code || 'HTTP ' + r.status)
      finish()
    } catch (e: any) {
      message.error(e.message)
    } finally {
      setBusy(false)
    }
  }

  const installPath = async () => {
    if (!path.trim()) return
    setBusy(true)
    try {
      await api('POST', '/plugin/install', { path: path.trim() })
      finish()
    } catch (e: any) {
      message.error(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal open={open} onCancel={onClose} footer={null} title={t('plugins.installTitle')} destroyOnHidden>
      <Spin spinning={busy}>
        <Upload.Dragger className="tt-capability-dropzone" accept=".tgz,.tar.gz" showUploadList={false} disabled={busy}
          beforeUpload={(f) => { uploadPkg(f as unknown as File); return false }}>
          <div className="tt-capability-drop-content"><span className="tt-capability-upload-icon"><UploadIcon size={24} /></span>
            <strong>{t('plugins.uploadHint')}</strong><span>{t('plugins.uploadSub')}</span></div>
        </Upload.Dragger>
        <Divider plain style={{ fontSize: 'var(--fs-meta)' }}>{t('plugins.orLocalPath')}</Divider>
        <Space.Compact style={{ width: '100%' }}>
          <Input placeholder={t('plugins.pathPlaceholder')} value={path}
            onChange={(e) => setPath(e.target.value)} onPressEnter={installPath} />
          <Button type="primary" disabled={!path.trim()} onClick={installPath}>{t('plugins.installFromPath')}</Button>
        </Space.Compact>
      </Spin>
    </Modal>
  )
}

function PluginSubPageContent({
  plugin, initialTab, subPath, urlBacked, locale, phone, t, onChanged, onBack, onToggle, saving, cronDetail, onNav, onOpenSession, connectorAccounts, onReloadConnectors,
}: PluginNavigation & {
  plugin: RegisteredPlugin; initialTab?: string; subPath: string[]; urlBacked: boolean; locale: string; phone: boolean; saving: boolean
  onChanged: () => void; onBack: () => void; onToggle: (enabled: boolean) => void
  cronDetail: boolean
  connectorAccounts: ConnectorAccountSummary[]
  onReloadConnectors: () => void
  t: (k: string, vars?: Record<string, string | number>) => string
}) {
  const m = plugin.manifest
  const builtin = isBuiltin(plugin)
  const isCron = m.id === cronPluginId
  const title = lt(m.displayName, locale) || m.name
  const views = useMemo(() => sortedSubpageViews(m, phone), [m, phone])
  const resolved = useMemo(() => resolvePluginTabFromSubPath(plugin, subPath, phone, initialTab), [plugin, subPath, phone, initialTab])
  const [localTab, setLocalTab] = useState(() => resolved.tab)
  useEffect(() => { setLocalTab(resolved.tab) }, [resolved.tab])
  const activeTab = cronDetail ? 'jobs' : localTab
  const activeView = activeTab.startsWith('view:') ? views.find(v => `view:${v.id}` === activeTab) : undefined
  const isMobileWebviewFill = phone && !!activeView && (activeView.slot || 'subpage') === 'subpage'

  const handleTabChange = (nextTab: string) => {
    setLocalTab(nextTab)
    if (urlBacked && !isCron) {
      const seg = pluginTabRouteSegment(nextTab)
      onNav(`capabilities/plugins/${encodeURIComponent(m.id)}/${encodeURIComponent(seg)}`)
    }
  }

  const fields = m.contributes?.configFields || []
  const connectors = m.contributes?.connectors || []
  const commands = m.contributes?.commands || []
  const [purge, setPurge] = useState(false)
  const [drawerTarget, setDrawerTarget] = useState<{ entry: ConnectorCatalogEntry; title: string } | null>(null)
  const [legacyOpen, setLegacyOpen] = useState(false)
  const uninstall = async () => {
    try {
      await api('DELETE', `/plugins/${encodeURIComponent(m.id)}${purge ? '?purge=1' : ''}`)
      message.success(t('plugins.uninstalled'))
      onChanged()
    } catch (e: any) {
      message.error(e.message)
    }
  }

  const paneWrap = (children: React.ReactNode) => phone
    ? children
    : <div className="tt-plugin-subpage-pane">{children}</div>

  const tabItems = [
    ...(isCron ? [{
      key: 'jobs', label: t('capabilities.tab.cron'),
      children: activeTab === 'jobs' && paneWrap(<CronPage path={subPath} onNav={onNav} onOpenSession={onOpenSession} embedded />),
    }] : []),
    ...views.map(v => {
      const viewKey = `view:${v.id}`
      const viewTitle = lt(v.title, locale) || v.id
      const handleSubRouteChange = (nextPath: string) => {
        const base = `capabilities/plugins/${encodeURIComponent(m.id)}/${encodeURIComponent(v.id)}`
        if (!nextPath) {
          onNav(base)
          return
        }
        const encoded = nextPath.split('/').map(encodeURIComponent).join('/')
        onNav(`${base}/${encoded}`)
      }
      return {
        key: viewKey,
        label: viewTitle,
        children: activeTab === viewKey && (
          <PluginWebview
            pluginId={m.id}
            view={v}
            title={viewTitle}
            active={activeTab === viewKey}
            subRoute={resolved.tab === viewKey ? resolved.viewSubRoute : ''}
            onNav={onNav}
            onOpenSession={onOpenSession}
            onSubRouteChange={handleSubRouteChange}
          />
        ),
      }
    }),
    ...(m.id === HOST_MONITOR_ID ? [{
      key: 'monitor', label: t('plugins.monitor.tab'),
      children: activeTab === 'monitor' && paneWrap(
        <HostMonitorPanel pluginId={m.id} enabled={plugin.enabled} active={activeTab === 'monitor'} t={t} onOpenSession={onOpenSession} />,
      ),
    }] : []),
    ...(m.id === KEEPALIVE_ID ? [{
      key: 'guards', label: t('ka.tab'),
      children: activeTab === 'guards' && paneWrap(<KeepalivePanel pluginId={m.id} enabled={plugin.enabled} t={t} />),
    }] : []),
    {
      key: 'config', label: t('plugins.tabConfig'),
      children: paneWrap(connectors.length > 0
        ? (
          <div className="tt-plugin-config-stack">
            <ConnectorAccountsSection
              pluginId={m.id}
              connectors={connectors}
              accounts={connectorAccounts}
              locale={locale}
              t={t}
              onOpenConnector={(entry, entryTitle) => setDrawerTarget({ entry, title: entryTitle })}
              onOpenWorkspace={views.length > 0 ? () => handleTabChange(`view:${views[0].id}`) : undefined}
            />
            {fields.length > 0 && (
              <section className="tt-plugin-legacy-section" aria-label={t('plugins.connector.legacyConfigTitle')}>
                <button
                  type="button"
                  className="tt-plugin-legacy-toggle"
                  aria-expanded={legacyOpen}
                  onClick={() => setLegacyOpen(open => !open)}
                >
                  <Disclosure open={legacyOpen} size={14} />
                  <span className="tt-plugin-legacy-toggle-title">{t('plugins.connector.legacyConfigTitle')}</span>
                </button>
                {legacyOpen && (
                  <div className="tt-plugin-legacy-body">
                    <p className="tt-plugin-legacy-hint">{t('plugins.connector.legacyConfigDesc')}</p>
                    <ConfigForm pluginId={m.id} fields={fields} groups={m.contributes?.configGroups || []} locale={locale} t={t} />
                  </div>
                )}
              </section>
            )}
            <ConnectorConfigDrawer
              open={!!drawerTarget}
              pluginId={m.id}
              connectorId={drawerTarget?.entry.id || ''}
              connectorIcon={drawerTarget?.entry.icon}
              title={drawerTarget?.title || ''}
              accounts={connectorAccounts}
              onClose={() => setDrawerTarget(null)}
              onChanged={onReloadConnectors}
              onOpenWorkspace={() => {
                setDrawerTarget(null)
                if (views.length > 0) handleTabChange(`view:${views[0].id}`)
              }}
            />
          </div>
        )
        : fields.length
          ? <ConfigForm pluginId={m.id} fields={fields} groups={m.contributes?.configGroups || []} locale={locale} t={t} />
          : <Empty description={t('plugins.noConfig')} image={Empty.PRESENTED_IMAGE_SIMPLE} />),
    },
    {
      key: 'commands', label: t('plugins.tabCommands'),
      children: paneWrap(<CommandList pluginId={m.id} commands={commands} enabled={plugin.enabled} locale={locale} t={t} />),
    },
    {
      key: 'perms', label: t('plugins.tabPerms'),
      children: paneWrap(<Descriptions size="small" column={1} bordered
        items={Object.entries(m.permissions || {}).map(([k, v]) => ({
          key: k, label: k, children: <Typography.Text code>{JSON.stringify(v)}</Typography.Text>,
        }))} />),
    },
    { key: 'audit', label: t('plugins.tabAudit'), children: paneWrap(<AuditTable pluginId={m.id} t={t} />) },
  ]

  const uninstallAction = !builtin && (
    <Popconfirm title={t('plugins.uninstallConfirm')}
      description={<Checkbox checked={purge} onChange={e => setPurge(e.target.checked)}>{t('plugins.uninstallPurge')}</Checkbox>}
      onConfirm={uninstall} onOpenChange={open => { if (!open) setPurge(false) }}>
      <Button size="small" danger>{t('plugins.uninstall')}</Button>
    </Popconfirm>
  )

  if (phone) {
    return (
      <div className={isMobileWebviewFill ? 'tt-plugin-detail is-webview-fill' : 'tt-plugin-detail'}>
        {!cronDetail && (
          <div className="tt-plugin-detail-meta">
            <Space wrap>
              {builtin && <Tag>{t('capabilities.source.builtin')}</Tag>}
              <Tag>{t(plugin.enabled ? 'plugins.stateEnabled' : 'plugins.stateDisabled')}</Tag>
              <Tag>{m.version}</Tag>
              <Tag>{m.id}</Tag>
            </Space>
            {uninstallAction}
          </div>
        )}
        <Tabs className={isMobileWebviewFill ? 'tt-plugin-subpage-tabs' : undefined} activeKey={activeTab} onChange={handleTabChange} renderTabBar={cronDetail ? () => <></> : undefined} items={tabItems} />
      </div>
    )
  }

  return (
    <section className="tt-plugin-subpage" aria-label={title}>
      {!cronDetail && (
        <header className="tt-plugin-subpage-head">
          <BackLink href="#/capabilities/plugins" onClick={e => { e.preventDefault(); onBack() }} />
          <PluginLogo pluginId={m.id} icon={m.icon} size={22} />
          <h2 className="tt-plugin-subpage-title">{title}</h2>
          <div className="tt-plugin-subpage-meta">
            {builtin && <Tag>{t('capabilities.source.builtin')}</Tag>}
            <Tag>{t(plugin.enabled ? 'plugins.stateEnabled' : 'plugins.stateDisabled')}</Tag>
            <Tag>{m.version}</Tag>
            <Tag>{m.id}</Tag>
          </div>
          <div className="tt-plugin-subpage-actions">
            {!builtin && (
              <Switch size="small" aria-label={t('agent.capabilities.enable', { name: title })}
                checked={plugin.enabled} disabled={saving} loading={saving} onChange={onToggle} />
            )}
            {uninstallAction}
          </div>
        </header>
      )}
      <div className="tt-plugin-subpage-body">
        <Tabs
          className="tt-plugin-subpage-tabs"
          activeKey={activeTab}
          onChange={handleTabChange}
          renderTabBar={cronDetail ? () => <></> : undefined}
          items={tabItems}
        />
      </div>
    </section>
  )
}

function ConnectorAccountsSection({
  pluginId, connectors, accounts, locale, t, onOpenConnector, onOpenWorkspace,
}: {
  pluginId: string
  connectors: ConnectorCatalogEntry[]
  accounts: ConnectorAccountSummary[]
  locale: string
  t: (k: string, vars?: Record<string, string | number>) => string
  onOpenConnector: (entry: ConnectorCatalogEntry, title: string) => void
  onOpenWorkspace?: () => void
}) {
  return (
    <section className="tt-plugin-section" aria-label={t('plugins.connector.accountsTitle')}>
      <div className="tt-plugin-section-head">
        <div className="tt-plugin-section-title-row">
          <h3 className="tt-plugin-section-title">{t('plugins.connector.accountsTitle')}</h3>
          {onOpenWorkspace && (
            <button type="button" className="tt-plugin-workspace-pill" onClick={onOpenWorkspace}>
              <ChatIcon size={13} />
              <span>{t('plugins.connector.openWorkspace')}</span>
              {accounts.length > 0 && (
                <span className="tt-plugin-workspace-count">{accounts.length}</span>
              )}
            </button>
          )}
        </div>
        <p className="tt-plugin-section-desc">{t('plugins.connector.accountsDesc')}</p>
      </div>
      <div className="tt-plugin-flat-grid">
        {connectors.map(entry => {
          const title = lt(entry.title, locale) || entry.id
          const desc = lt(entry.description, locale)
          const platformAccounts = accounts.filter(a => a.platform === entry.id)
          const count = platformAccounts.length
          const connectedCount = platformAccounts.filter(a => a.connected).length
          const pendingCount = count - connectedCount
          return (
            <article className="tt-plugin-flat-row" key={entry.id} aria-label={title}>
              <span className="tt-plugin-row-logo" aria-hidden="true">
                <PluginLogo pluginId={pluginId} icon={entry.icon} connectorId={entry.id} size={22} />
              </span>
              <div className="tt-plugin-row-main">
                <div className="tt-plugin-row-title">
                  <button
                    type="button"
                    className="tt-capability-open tt-plugin-row-name"
                    onClick={() => onOpenConnector(entry, title)}
                  >
                    <strong>{title}</strong>
                  </button>
                  {count === 0 ? (
                    <span className="tt-plugin-row-pill">{t('plugins.connector.notConnected')}</span>
                  ) : (
                    <>
                      <span className={connectedCount > 0 ? 'tt-plugin-row-pill ok' : 'tt-plugin-row-pill'}>
                        {t('plugins.connector.connectedCount', { n: count })}
                      </span>
                      {pendingCount > 0 && (
                        <span className="tt-plugin-row-pill warn">
                          {connectedCount > 0
                            ? t('plugins.connector.pendingAuthCount', { n: pendingCount })
                            : t('plugins.connector.pendingAuth')}
                        </span>
                      )}
                    </>
                  )}
                </div>
                {desc && <p className="tt-plugin-row-desc">{desc}</p>}
              </div>
              <div className="tt-plugin-row-end">
                <button
                  type="button"
                  className="tt-act"
                  onClick={() => onOpenConnector(entry, title)}
                >
                  {count > 0 ? t('plugins.connector.manage') : t('plugins.connector.connect')}
                </button>
              </div>
            </article>
          )
        })}
      </div>
    </section>
  )
}

function ConfigForm({ pluginId, fields, groups, locale, t }: {
  pluginId: string; fields: ConfigField[]; groups: ConfigGroup[]; locale: string
  t: (k: string, vars?: Record<string, string | number>) => string
}) {
  const [form] = Form.useForm()
  const [initial, setInitial] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState(false)
  const [loadState, setLoadState] = useState<'loading' | 'ready' | 'error'>('loading')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const abort = new AbortController()
    setLoadState('loading')
    void api('GET', `/plugins/${encodeURIComponent(pluginId)}/config`, undefined, { signal: abort.signal })
      .then(cfg => {
        if (abort.signal.aborted) return
        setInitial(cfg || {}); form.setFieldsValue(cfg || {}); setLoadState('ready')
      })
      .catch(() => { if (!abort.signal.aborted) setLoadState('error') })
    return () => abort.abort()
  }, [pluginId, form, attempt])

  const save = async () => {
    const values: Record<string, string> = form.getFieldsValue()
    // secret 字段展示的是掩码:只提交用户真正改动过的项,避免掩码写回。
    const set: Record<string, string> = {}
    for (const f of fields) {
      const v = values[f.key] ?? ''
      if (v !== (initial[f.key] ?? '')) set[f.key] = v
    }
    if (!Object.keys(set).length) { message.info(t('plugins.nothingChanged')); return }
    setSaving(true)
    try {
      await api('PUT', `/plugins/${encodeURIComponent(pluginId)}/config`, { set })
      message.success(t('plugins.saved'))
      const cfg = await api('GET', `/plugins/${encodeURIComponent(pluginId)}/config`)
      setInitial(cfg || {})
      form.setFieldsValue(cfg || {})
    } catch (e: any) {
      message.error(e.message)
    } finally {
      setSaving(false)
    }
  }

  if (loadState === 'loading') return <Spin />
  if (loadState === 'error') return <Alert type="error" showIcon message={t('plugins.configLoadFailed')}
    action={<Button onClick={() => setAttempt(value => value + 1)}>{t('agent.retry')}</Button>} />

  const renderField = (f: ConfigField) => (
    <Form.Item key={f.key} name={f.key}
      label={lt(f.title, locale) || f.key}
      extra={lt(f.description, locale) || undefined}>
      {f.options?.length
        ? <Select options={f.options.map((o) => ({ value: o, label: o === '' ? t('plugins.optionAuto') : o }))} />
        : f.secret
          ? <Input.Password placeholder={f.placeholder} autoComplete="new-password" />
          : <Input placeholder={f.placeholder} />}
    </Form.Item>
  )

  // 按 manifest 的 configGroups 分节:组标题 + 多行引导说明 + 该组字段;
  // 未归组的字段渲染在最前(与旧 manifest 兼容)。
  const grouped = groups.filter((g) => fields.some((f) => f.group === g.key))
  const ungrouped = fields.filter((f) => !f.group || !grouped.some((g) => g.key === f.group))
  return (
    <Form form={form} layout="vertical" disabled={saving} style={{ maxWidth: 560 }}>
      {ungrouped.map(renderField)}
      {grouped.map((g, i) => (
        <div key={g.key}>
          <Divider orientation="left" orientationMargin={0} style={{ marginTop: i === 0 && !ungrouped.length ? 0 : 8 }}>
            <Typography.Text strong>{lt(g.title, locale) || g.key}</Typography.Text>
          </Divider>
          {lt(g.description, locale) && (
            <Typography.Paragraph type="secondary" style={{ whiteSpace: 'pre-line', fontSize: 'var(--fs-sm)', marginBottom: 'var(--sp-4)' }}>
              {lt(g.description, locale)}
            </Typography.Paragraph>
          )}
          {fields.filter((f) => f.group === g.key).map(renderField)}
        </div>
      ))}
      <Button type="primary" loading={saving} onClick={save}>{t('plugins.save')}</Button>
    </Form>
  )
}

function CommandList({ pluginId, commands, enabled, locale, t }: {
  pluginId: string; commands: { id: string; title?: LocaleText }[]; enabled: boolean; locale: string
  t: (k: string, vars?: Record<string, string | number>) => string
}) {
  const [running, setRunning] = useState('')
  const [result, setResult] = useState<{ id: string; data: any } | null>(null)

  const run = async (id: string) => {
    setRunning(id)
    setResult(null)
    try {
      const data = await api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, { command: id, args: {} })
      setResult({ id, data })
      message.success(t('plugins.runDone'))
    } catch (e: any) {
      message.error(e.message)
    } finally {
      setRunning('')
    }
  }

  if (!commands.length) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} />
  return (
    <Space direction="vertical" style={{ width: '100%' }}>
      <List
        dataSource={commands}
        renderItem={(c) => (
          <List.Item actions={[
            <Button key="run" size="small" disabled={!enabled} loading={running === c.id}
              onClick={() => run(c.id)}>{t('plugins.run')}</Button>,
          ]}>
            <List.Item.Meta
              title={<Typography.Text code>{c.id}</Typography.Text>}
              description={lt(c.title, locale)}
            />
          </List.Item>
        )}
      />
      {result && (
        <Card size="small" title={<Typography.Text code>{result.id}</Typography.Text>}>
          <pre style={{ margin: 0, maxHeight: 320, overflow: 'auto', fontSize: 'var(--fs-meta)', whiteSpace: 'pre-wrap' }}>
            {JSON.stringify(result.data, null, 2)}
          </pre>
        </Card>
      )}
    </Space>
  )
}

function AuditTable({ pluginId, t }: {
  pluginId: string
  t: (k: string, vars?: Record<string, string | number>) => string
}) {
  const [rows, setRows] = useState<AuditEntry[]>([])
  const [loading, setLoading] = useState(true)
  useEffect(() => {
    api('GET', `/plugins/${encodeURIComponent(pluginId)}/audit`)
      .then((data) => setRows(data || []))
      .catch((e) => message.error(e.message))
      .finally(() => setLoading(false))
  }, [pluginId])
  return (
    <Table<AuditEntry> size="small" rowKey={(r, i) => `${r.time}-${i}`} loading={loading}
      dataSource={rows} pagination={{ pageSize: 15, hideOnSinglePage: true }}
      columns={[
        { title: t('plugins.auditTime'), dataIndex: 'time', width: 190, ellipsis: true },
        { title: t('plugins.auditAction'), dataIndex: 'action', width: 170,
          render: (v: string) => <Typography.Text code>{v}</Typography.Text> },
        { title: t('plugins.auditTarget'), dataIndex: 'target', ellipsis: true },
        { title: t('plugins.auditDecision'), dataIndex: 'decision', width: 90,
          render: (v: string) => <Tag color={v === 'denied' ? 'red' : 'green'}>{v}</Tag> },
        { title: t('plugins.auditResult'), dataIndex: 'result', ellipsis: true },
      ]}
    />
  )
}
