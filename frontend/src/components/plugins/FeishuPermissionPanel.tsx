import { useMemo, useState } from 'react'
import { Alert, Button, Checkbox, Spin, Tag } from 'antd'
import { useI18n } from '../../i18n'
import { CheckIcon, Disclosure, RefreshIcon } from '../../icons'

export type PermissionScopeItem = {
  scope: string
  name?: string
  default?: boolean
  granted: boolean
  app_enabled?: boolean | null
}

export type PermissionGroupState = {
  id: string
  name?: string
  description?: string
  tier?: 'basic' | 'advanced' | string
  ready: boolean
  granted: number
  total: number
  scopes: PermissionScopeItem[]
}

export type PermissionsResponse = {
  account_id?: string
  app_configured?: boolean
  user_available?: boolean
  granted_scopes?: string[]
  default_scopes?: string[]
  groups?: PermissionGroupState[]
}

export const FEISHU_DEFAULT_SCOPES: string[] = [
  'offline_access',
  'im:chat:read',
  'search:message',
  'im:message:readonly',
  'im:message.p2p_msg:get_as_user',
  'im:message.group_msg:get_as_user',
]

export const FEISHU_DEFAULT_GROUPS: PermissionGroupState[] = [
  {
    id: 'connection',
    tier: 'advanced',
    ready: false,
    granted: 0,
    total: 3,
    scopes: [
      { scope: 'offline_access', default: true, granted: false, app_enabled: null },
      { scope: 'im:chat:read', default: true, granted: false, app_enabled: null },
      { scope: 'im:chat.members:read', default: false, granted: false, app_enabled: null },
    ],
  },
  {
    id: 'messages_read',
    tier: 'basic',
    ready: false,
    granted: 0,
    total: 4,
    scopes: [
      { scope: 'search:message', default: true, granted: false, app_enabled: null },
      { scope: 'im:message:readonly', default: true, granted: false, app_enabled: null },
      { scope: 'im:message.p2p_msg:get_as_user', default: true, granted: false, app_enabled: null },
      { scope: 'im:message.group_msg:get_as_user', default: true, granted: false, app_enabled: null },
    ],
  },
  {
    id: 'messages_send',
    tier: 'basic',
    ready: false,
    granted: 0,
    total: 2,
    scopes: [
      { scope: 'im:message', default: false, granted: false, app_enabled: null },
      { scope: 'im:message.send_as_user', default: false, granted: false, app_enabled: null },
    ],
  },
  {
    id: 'contacts',
    tier: 'advanced',
    ready: false,
    granted: 0,
    total: 2,
    scopes: [
      { scope: 'contact:user.basic_profile:readonly', default: false, granted: false, app_enabled: null },
      { scope: 'contact:user:search', default: false, granted: false, app_enabled: null },
    ],
  },
  {
    id: 'documents',
    tier: 'advanced',
    ready: false,
    granted: 0,
    total: 3,
    scopes: [
      { scope: 'docx:document:readonly', default: false, granted: false, app_enabled: null },
      { scope: 'docs:document.content:read', default: false, granted: false, app_enabled: null },
      { scope: 'drive:drive.metadata:readonly', default: false, granted: false, app_enabled: null },
    ],
  },
  {
    id: 'tasks',
    tier: 'advanced',
    ready: false,
    granted: 0,
    total: 2,
    scopes: [
      { scope: 'task:task:read', default: false, granted: false, app_enabled: null },
      { scope: 'task:task:write', default: false, granted: false, app_enabled: null },
    ],
  },
]

const GROUP_I18N: Record<string, { title: string; desc: string }> = {
  messages_read: { title: 'plugins.connector.permReadTitle', desc: 'plugins.connector.permReadDesc' },
  messages_send: { title: 'plugins.connector.permSendTitle', desc: 'plugins.connector.permSendDesc' },
  connection: { title: 'plugins.connector.permGroupConnection', desc: 'plugins.connector.permGroupConnectionDesc' },
  contacts: { title: 'plugins.connector.permGroupContacts', desc: 'plugins.connector.permGroupContactsDesc' },
  documents: { title: 'plugins.connector.permGroupDocuments', desc: 'plugins.connector.permGroupDocumentsDesc' },
  tasks: { title: 'plugins.connector.permGroupTasks', desc: 'plugins.connector.permGroupTasksDesc' },
}

const SCOPE_I18N: Record<string, string> = {
  'offline_access': 'plugins.connector.scope.offline_access',
  'im:chat:read': 'plugins.connector.scope.im_chat_read',
  'im:chat.members:read': 'plugins.connector.scope.im_chat_members_read',
  'search:message': 'plugins.connector.scope.search_message',
  'im:message:readonly': 'plugins.connector.scope.im_message_readonly',
  'im:message.p2p_msg:get_as_user': 'plugins.connector.scope.im_message_p2p',
  'im:message.group_msg:get_as_user': 'plugins.connector.scope.im_message_group',
  'im:message': 'plugins.connector.scope.im_message',
  'im:message.send_as_user': 'plugins.connector.scope.im_message_send_as_user',
  'contact:user.basic_profile:readonly': 'plugins.connector.scope.contact_basic_profile',
  'contact:user:search': 'plugins.connector.scope.contact_search',
  'docx:document:readonly': 'plugins.connector.scope.docx_readonly',
  'docs:document.content:read': 'plugins.connector.scope.docs_content_read',
  'drive:drive.metadata:readonly': 'plugins.connector.scope.drive_metadata_readonly',
  'task:task:read': 'plugins.connector.scope.task_read',
  'task:task:write': 'plugins.connector.scope.task_write',
}

type Props = {
  groups: PermissionGroupState[]
  defaultScopes: string[]
  selectedScopes: string[]
  loading: boolean
  error: string | null
  locked?: boolean
  cliDisabled?: boolean
  requesting?: boolean
  activeRequestRunning?: boolean
  activeRequestScopes?: string[]
  onChangeSelected: (scopes: string[]) => void
  onRequest: () => void
  onRefresh?: () => void
}

function isPrimaryGroup(group: PermissionGroupState): boolean {
  return group.tier === 'basic' || group.id === 'messages_read' || group.id === 'messages_send'
}

export default function FeishuPermissionPanel({
  groups,
  defaultScopes,
  selectedScopes,
  loading,
  error,
  locked = false,
  cliDisabled = false,
  requesting = false,
  activeRequestRunning = false,
  activeRequestScopes,
  onChangeSelected,
  onRequest,
  onRefresh,
}: Props) {
  const { t } = useI18n()
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({})
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [helpOpen, setHelpOpen] = useState(false)

  const selectedSet = useMemo(() => new Set(selectedScopes), [selectedScopes])
  const primaryGroups = useMemo(() => groups.filter(isPrimaryGroup), [groups])
  const advancedGroups = useMemo(() => groups.filter(g => !isPrimaryGroup(g)), [groups])

  const allItems = useMemo(() => groups.flatMap(g => g.scopes), [groups])
  const selectedItems = useMemo(
    () => allItems.filter(item => selectedSet.has(item.scope)),
    [allItems, selectedSet],
  )
  const appMissingCount = useMemo(
    () => selectedItems.filter(item => item.app_enabled === false).length,
    [selectedItems],
  )
  const userMissingCount = useMemo(
    () => selectedItems.filter(item => item.scope !== 'offline_access' && !item.granted).length,
    [selectedItems],
  )

  const advancedCounts = useMemo(() => {
    const scopes = advancedGroups.flatMap(g => g.scopes.map(s => s.scope))
    const checked = scopes.filter(s => selectedSet.has(s)).length
    return { checked, total: scopes.length }
  }, [advancedGroups, selectedSet])

  const selectionChangedFromActive = useMemo(() => {
    if (!activeRequestRunning || !activeRequestScopes || activeRequestScopes.length === 0) return false
    const a = [...new Set(selectedScopes)].sort().join(' ')
    const b = [...new Set(activeRequestScopes)].sort().join(' ')
    return a !== b
  }, [activeRequestRunning, activeRequestScopes, selectedScopes])

  const toggleScopes = (scopes: string[], checked: boolean) => {
    if (checked) {
      onChangeSelected([...new Set([...selectedScopes, ...scopes])])
    } else {
      const remove = new Set(scopes)
      onChangeSelected(selectedScopes.filter(s => !remove.has(s)))
    }
  }

  const getGroupTitle = (group: PermissionGroupState) => {
    const mapped = GROUP_I18N[group.id]
    return mapped ? t(mapped.title) : (group.name || group.id)
  }

  const getGroupDesc = (group: PermissionGroupState) => {
    const mapped = GROUP_I18N[group.id]
    return mapped ? t(mapped.desc) : (group.description || '')
  }

  const getScopeLabel = (item: PermissionScopeItem) => {
    const key = SCOPE_I18N[item.scope]
    return key ? t(key) : (item.name || item.scope)
  }

  const renderGroupCard = (group: PermissionGroupState) => {
    const scopes = group.scopes.map(s => s.scope)
    const selectedCount = scopes.filter(s => selectedSet.has(s)).length
    const allChecked = scopes.length > 0 && selectedCount === scopes.length
    const indeterminate = selectedCount > 0 && selectedCount < scopes.length
    const expanded = !!expandedGroups[group.id]
    const statusColor = group.ready ? 'success' : selectedCount > 0 ? 'processing' : 'default'
    const statusLabel = group.ready
      ? t('plugins.connector.permGranted')
      : selectedCount > 0
        ? t('plugins.connector.permPending')
        : t('plugins.connector.permUnselected')

    return (
      <section
        key={group.id}
        className={selectedCount > 0 ? 'tt-connector-perm-card selected' : 'tt-connector-perm-card'}
      >
        <div className="tt-connector-perm-head">
          <label className="tt-connector-perm-check">
            <Checkbox
              checked={allChecked}
              indeterminate={indeterminate}
              aria-label={getGroupTitle(group)}
              onChange={e => toggleScopes(scopes, e.target.checked)}
            />
            <span className="tt-connector-perm-title-wrap">
              <span className="tt-connector-perm-title">{getGroupTitle(group)}</span>
              {getGroupDesc(group) && (
                <span className="tt-connector-perm-desc">{getGroupDesc(group)}</span>
              )}
            </span>
          </label>
          <Tag color={statusColor}>{statusLabel}</Tag>
        </div>

        <div className="tt-connector-perm-foot">
          <button
            type="button"
            className="tt-connector-perm-toggle"
            aria-expanded={expanded}
            onClick={() => setExpandedGroups(prev => ({ ...prev, [group.id]: !prev[group.id] }))}
          >
            <Disclosure open={expanded} size={12} />
            <span>
              {t('plugins.connector.permSelectItems')} ({selectedCount}/{scopes.length})
            </span>
          </button>
        </div>

        {expanded && (
          <div className="tt-connector-perm-scopes">
            {group.scopes.map(item => {
              const checked = selectedSet.has(item.scope)
              const isAppMissing = item.app_enabled === false
              const isGranted = !isAppMissing && item.granted
              const stateText = isAppMissing
                ? t('plugins.connector.permScopeAppMissing')
                : isGranted
                  ? t('plugins.connector.permScopeGranted')
                  : locked
                    ? (item.default ? t('plugins.connector.permScopeDefault') : t('plugins.connector.permScopeOptional'))
                    : t('plugins.connector.permScopeUserPending')
              const stateClass = isAppMissing
                ? 'tt-connector-perm-scope-state warn'
                : isGranted
                  ? 'tt-connector-perm-scope-state ok'
                  : 'tt-connector-perm-scope-state'
              return (
                <label key={item.scope} className="tt-connector-perm-scope-row">
                  <Checkbox
                    checked={checked}
                    onChange={e => toggleScopes([item.scope], e.target.checked)}
                  />
                  <span className="tt-connector-perm-scope-meta">
                    <span className="tt-connector-perm-scope-name">{getScopeLabel(item)}</span>
                    <code className="tt-connector-perm-scope-code">{item.scope}</code>
                  </span>
                  <span className={stateClass}>
                    {isGranted && <CheckIcon size={12} />}
                    <span>{stateText}</span>
                  </span>
                </label>
              )
            })}
          </div>
        )}
      </section>
    )
  }

  const requestButtonLabel = activeRequestRunning && selectionChangedFromActive
    ? t('plugins.connector.reRequestPermissions')
    : activeRequestRunning
      ? t('plugins.connector.requestingPermissions')
      : t('plugins.connector.requestPermissions')

  return (
    <div className="tt-connector-perm-list">
      <div className="tt-connector-perm-bar">
        <div className="tt-connector-perm-bar-left">
          <strong>{t('plugins.connector.permBasicHeading')}</strong>
          <span className="tt-connector-perm-summary">
            {t('plugins.connector.permSelectedCount', { n: selectedScopes.length })}
            {!locked && appMissingCount > 0 && ` · ${t('plugins.connector.permAppMissingCount', { n: appMissingCount })}`}
            {!locked && appMissingCount === 0 && userMissingCount > 0 && ` · ${t('plugins.connector.permUserPendingCount', { n: userMissingCount })}`}
          </span>
        </div>
        <div className="tt-connector-perm-bar-right">
          <button
            type="button"
            className="tt-act"
            onClick={() => onChangeSelected([...defaultScopes])}
          >
            {t('plugins.connector.permResetDefault')}
          </button>
          {!locked && onRefresh && (
            <button
              type="button"
              className="tt-act"
              disabled={loading}
              onClick={onRefresh}
            >
              <RefreshIcon size={12} />
              <span>{t('plugins.connector.permRefresh')}</span>
            </button>
          )}
        </div>
      </div>

      {error && <Alert type="warning" showIcon message={error} />}

      {loading ? (
        <div className="tt-connector-qr-loading">
          <Spin size="small" />
          <span>{t('plugins.connector.permissionsTitle')}</span>
        </div>
      ) : (
        <>
          <div className="tt-connector-perm-grid">
            {primaryGroups.map(renderGroupCard)}
          </div>

          {advancedGroups.length > 0 && (
            <div className="tt-connector-perm-ext">
              <button
                type="button"
                className="tt-connector-perm-toggle tt-connector-perm-ext-toggle"
                aria-expanded={advancedOpen}
                onClick={() => setAdvancedOpen(v => !v)}
              >
                <Disclosure open={advancedOpen} size={12} />
                <span>{t('plugins.connector.permAdvancedHeading')}</span>
                <span className="tt-connector-perm-ext-count">
                  {t('plugins.connector.permAdvancedCount', { selected: advancedCounts.checked, total: advancedCounts.total })}
                </span>
              </button>
              {advancedOpen && (
                <div className="tt-connector-perm-grid">
                  {advancedGroups.map(renderGroupCard)}
                </div>
              )}
            </div>
          )}
        </>
      )}

      <div className="tt-connector-perm-actions">
        {locked && (
          <span className="tt-connector-hint">{t('plugins.connector.permLockedHint')}</span>
        )}
        <Button
          type="primary"
          loading={requesting}
          disabled={
            locked ||
            cliDisabled ||
            selectedScopes.length === 0 ||
            (activeRequestRunning && !selectionChangedFromActive)
          }
          onClick={onRequest}
        >
          {requestButtonLabel}
        </Button>
      </div>

      <div className="tt-connector-perm-help">
        <button
          type="button"
          className="tt-connector-perm-toggle"
          aria-expanded={helpOpen}
          onClick={() => setHelpOpen(v => !v)}
        >
          <Disclosure open={helpOpen} size={12} />
          <span>{t('plugins.connector.permHelpTitle')}</span>
        </button>
        {helpOpen && (
          <div className="tt-connector-perm-help-body">
            <p className="tt-connector-hint">{t('plugins.connector.permHelpDesc')}</p>
            <div className="tt-connector-scope-tags">
              {selectedScopes.map(scope => (
                <code key={scope} className="tt-connector-scope-tag">{scope}</code>
              ))}
            </div>
          </div>
        )}
      </div>
    </div>
  )
}
