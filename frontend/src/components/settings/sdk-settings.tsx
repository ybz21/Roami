import { useState } from 'react'
import { Alert, App as AntApp, Button, Input, Space, Switch, Tag } from 'antd'
import { api } from '../../api'
import { CopyIcon } from '../../icons'
import { useI18n } from '../../i18n'
import { useSettingsRead } from './settings-read'

interface SdkConfigData {
  enabled: boolean
  hasApiKey: boolean
  apiKeyHint?: string
  allowedOrigins: string[]
  frameAncestors: string[]
  allowedRoots: string[]
  allowedMcpHosts: string[]
  maxUploadBytes: number
  configPath?: string
  envOverrides?: Record<string, boolean>
}

function parseLines(raw: string): string[] {
  return raw
    .split(/[\r\n,]+/)
    .map((line) => line.trim())
    .filter(Boolean)
}

function joinLines(items?: string[]): string {
  return (items || []).join('\n')
}

export function SdkSettings() {
  const { message } = AntApp.useApp()
  const { t } = useI18n()
  const [data, setData] = useState<SdkConfigData | null>(null)
  const [enabled, setEnabled] = useState(false)
  const [apiKeyDraft, setApiKeyDraft] = useState('')
  const [originsDraft, setOriginsDraft] = useState('')
  const [ancestorsDraft, setAncestorsDraft] = useState('')
  const [rootsDraft, setRootsDraft] = useState('')
  const [mcpHostsDraft, setMcpHostsDraft] = useState('')
  const [generatedKey, setGeneratedKey] = useState('')
  const [busy, setBusy] = useState(false)

  const applyView = (view: SdkConfigData) => {
    setData(view)
    setEnabled(!!view.enabled)
    setOriginsDraft(joinLines(view.allowedOrigins))
    setAncestorsDraft(joinLines(view.frameAncestors))
    setRootsDraft(joinLines(view.allowedRoots))
    setMcpHostsDraft(joinLines(view.allowedMcpHosts))
  }

  const refresh = () =>
    api('GET', '/sdk/config').then((res) => {
      if (res?.data) applyView(res.data as SdkConfigData)
    })

  const readState = useSettingsRead(refresh)

  const save = async (extra?: { generateApiKey?: boolean; clearApiKey?: boolean }) => {
    setBusy(true)
    try {
      const origins = parseLines(originsDraft)
      const ancestors = parseLines(ancestorsDraft)
      const payload: Record<string, unknown> = {
        enabled: extra?.generateApiKey ? true : enabled,
        allowedOrigins: origins,
        frameAncestors: ancestors,
        allowedRoots: parseLines(rootsDraft),
        allowedMcpHosts: parseLines(mcpHostsDraft),
      }
      if (extra?.generateApiKey) {
        payload.generateApiKey = true
      } else if (extra?.clearApiKey) {
        payload.clearApiKey = true
      } else if (apiKeyDraft.trim()) {
        payload.apiKey = apiKeyDraft.trim()
      }
      const res = await api('PUT', '/sdk/config', payload)
      const result = res?.data
      if (result?.config) applyView(result.config as SdkConfigData)
      setApiKeyDraft('')
      if (result?.generatedApiKey) {
        setGeneratedKey(String(result.generatedApiKey))
        message.success(t('sdk.keyGenerated'))
      } else {
        setGeneratedKey('')
        message.success(t('sdk.savedHot'))
      }
    } catch (e: any) {
      message.error(e?.message || t('sdk.saveFailed'))
    } finally {
      setBusy(false)
    }
  }

  const copyGeneratedKey = async () => {
    if (!generatedKey) return
    try {
      if (!navigator.clipboard?.writeText) throw new Error('CLIPBOARD_UNAVAILABLE')
      await navigator.clipboard.writeText(generatedKey)
      message.success(t('common.copied'))
    } catch {
      message.error(t('twoFactor.copyFailed'))
    }
  }

  if (readState) return readState

  const envBlockedKeys = Object.entries(data?.envOverrides || {})
    .filter(([, active]) => active)
    .map(([key]) => key)

  return (
    <form autoComplete="off" onSubmit={(e) => e.preventDefault()}>
    <Space direction="vertical" size="middle" style={{ width: '100%', maxWidth: 560 }}>
      <div style={{ color: 'var(--text-dim)', fontSize: 'var(--fs-sm)' }}>
        {t('sdk.separateKeyNote')}
      </div>

      {envBlockedKeys.length > 0 && (
        <Alert
          type="warning"
          showIcon
          message={t('sdk.envOverrideWarning', { fields: envBlockedKeys.join(', ') })}
        />
      )}

      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 'var(--sp-3)' }}>
        <span style={{ fontWeight: 500 }}>{t('sdk.enabledLabel')}</span>
        <Switch checked={enabled} onChange={setEnabled} aria-label={t('sdk.enabledLabel')} />
      </div>

      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 'var(--sp-2)', flexWrap: 'wrap' }}>
        <Space size="small">
          <span style={{ fontWeight: 500 }}>{t('sdk.apiKeyLabel')}</span>
          <Tag color={data?.hasApiKey ? 'green' : 'default'}>
            {data?.hasApiKey
              ? t('sdk.apiKeyConfigured', { hint: data.apiKeyHint || '****' })
              : t('sdk.apiKeyUnset')}
          </Tag>
        </Space>
        <Button disabled={busy} onClick={() => void save({ generateApiKey: true })}>
          {t('sdk.generateKey')}
        </Button>
      </div>

      {generatedKey && (
        <Alert
          type="success"
          showIcon
          message={t('sdk.generatedOnceTitle')}
          description={
            <Space style={{ marginTop: 'var(--sp-1)' }} wrap>
              <code style={{ userSelect: 'all', wordBreak: 'break-all' }}>{generatedKey}</code>
              <Button size="small" icon={<CopyIcon />} onClick={() => void copyGeneratedKey()}>
                {t('common.copy')}
              </Button>
            </Space>
          }
        />
      )}

      <div>
        <label htmlFor="sdk-allowed-origins" style={{ display: 'block', fontWeight: 500, marginBottom: 'var(--sp-1)' }}>
          {t('sdk.allowedOriginsLabel')}
        </label>
        <Input.TextArea
          id="sdk-allowed-origins"
          rows={2}
          value={originsDraft}
          onChange={(e) => setOriginsDraft(e.target.value)}
          placeholder={t('sdk.allowedOriginsPlaceholder')}
        />
      </div>

      <div>
        <label htmlFor="sdk-allowed-roots" style={{ display: 'block', fontWeight: 500, marginBottom: 'var(--sp-1)' }}>
          {t('sdk.allowedRootsLabel')}
        </label>
        <Input.TextArea
          id="sdk-allowed-roots"
          rows={2}
          value={rootsDraft}
          onChange={(e) => setRootsDraft(e.target.value)}
          placeholder={t('sdk.allowedRootsPlaceholder')}
        />
      </div>

      <details>
        <summary style={{ cursor: 'pointer', color: 'var(--text-dim)', fontSize: 'var(--fs-sm)' }}>
          {t('sdk.advancedTitle')}
        </summary>
        <Space direction="vertical" size="middle" style={{ width: '100%', marginTop: 'var(--sp-3)' }}>
          <div>
            <label htmlFor="sdk-custom-key" style={{ display: 'block', fontWeight: 500, marginBottom: 'var(--sp-1)' }}>
              {t('sdk.customKeyLabel')}
            </label>
            <Space wrap>
              <Input.Password
                id="sdk-custom-key"
                name="sdk-custom-api-key"
                autoComplete="new-password"
                data-1p-ignore="true"
                data-lpignore="true"
                style={{ width: 280 }}
                value={apiKeyDraft}
                onChange={(e) => setApiKeyDraft(e.target.value)}
                placeholder={t('sdk.apiKeyKeepPlaceholder')}
              />
              {data?.hasApiKey && (
                <Button danger disabled={busy} onClick={() => void save({ clearApiKey: true })}>
                  {t('sdk.clearKey')}
                </Button>
              )}
            </Space>
          </div>

          <div>
            <label htmlFor="sdk-frame-ancestors" style={{ display: 'block', fontWeight: 500, marginBottom: 'var(--sp-1)' }}>
              {t('sdk.frameAncestorsLabel')}
            </label>
            <Input.TextArea
              id="sdk-frame-ancestors"
              rows={2}
              value={ancestorsDraft}
              onChange={(e) => setAncestorsDraft(e.target.value)}
              placeholder={t('sdk.allowedOriginsPlaceholder')}
            />
          </div>

          <div>
            <label htmlFor="sdk-allowed-mcp-hosts" style={{ display: 'block', fontWeight: 500, marginBottom: 'var(--sp-1)' }}>
              {t('sdk.allowedMcpHostsLabel')}
            </label>
            <Input.TextArea
              id="sdk-allowed-mcp-hosts"
              rows={2}
              value={mcpHostsDraft}
              onChange={(e) => setMcpHostsDraft(e.target.value)}
              placeholder={t('sdk.allowedMcpHostsPlaceholder')}
            />
          </div>
        </Space>
      </details>

      <div>
        <Button type="primary" loading={busy} onClick={() => void save()}>
          {t('sdk.saveAndApply')}
        </Button>
      </div>
    </Space>
    </form>
  )
}
