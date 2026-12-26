import { useEffect, useState } from 'react'
import { Button, Drawer, Form, Input, Select, Tag, message } from 'antd'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import PluginLogo from './plugin-logos'

export type ConnectorAccountSummary = {
  id: string
  platform: string
  name: string
  connected?: boolean
  is_default?: boolean
  send_policy?: string
  whitelist?: string[]
}

type Props = {
  open: boolean
  pluginId: string
  connectorId: string
  connectorIcon?: string
  title: string
  accounts: ConnectorAccountSummary[]
  onClose: () => void
  onChanged: () => void
  onOpenWorkspace: () => void
}

const EMAIL_PRESETS = [
  { id: 'gmail', label: 'Gmail', imapHost: 'imap.gmail.com', imapPort: '993', smtpHost: 'smtp.gmail.com', smtpPort: '465' },
  { id: 'exmail', label: 'Exmail / 腾讯企业邮', imapHost: 'imap.exmail.qq.com', imapPort: '993', smtpHost: 'smtp.exmail.qq.com', smtpPort: '465' },
  { id: 'alimail', label: 'Alimail / 阿里企业邮', imapHost: 'imap.qiye.aliyun.com', imapPort: '993', smtpHost: 'smtp.qiye.aliyun.com', smtpPort: '465' },
  { id: '163', label: '163 / 网易邮箱', imapHost: 'imap.163.com', imapPort: '993', smtpHost: 'smtp.163.com', smtpPort: '465' },
]

export default function ConnectorConfigDrawer({
  open,
  pluginId,
  connectorId,
  connectorIcon,
  title,
  accounts,
  onClose,
  onChanged,
  onOpenWorkspace,
}: Props) {
  const { t } = useI18n()
  const [form] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const [preset, setPreset] = useState('gmail')
  const [authUrl, setAuthUrl] = useState('')

  const isEmail = connectorId === 'email'
  const isOauth = connectorId === 'feishu' || connectorId === 'dingtalk'
  const platformAccounts = accounts.filter(a => a.platform === connectorId)

  useEffect(() => {
    if (!open) return
    setAuthUrl('')
    form.resetFields()
    if (isEmail) {
      const p = EMAIL_PRESETS[0]
      setPreset(p.id)
      form.setFieldsValue({
        send_policy: 'confirm',
        mailbox: 'INBOX',
        imap_host: p.imapHost,
        imap_port: p.imapPort,
        smtp_host: p.smtpHost,
        smtp_port: p.smtpPort,
      })
    } else {
      form.setFieldsValue({ send_policy: 'confirm' })
    }
  }, [open, connectorId, isEmail, form])

  const runPluginCmd = (command: string, args: Record<string, string> = {}) =>
    api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, { command, args })

  const applyPreset = (id: string) => {
    setPreset(id)
    const p = EMAIL_PRESETS.find(item => item.id === id)
    if (p) {
      form.setFieldsValue({
        imap_host: p.imapHost,
        imap_port: p.imapPort,
        smtp_host: p.smtpHost,
        smtp_port: p.smtpPort,
      })
    }
  }

  const handleSave = async () => {
    try {
      const vals = await form.validateFields()
      setBusy(true)
      const saved: { id?: string } = await runPluginCmd('im-bridge.accounts-save', {
        platform: connectorId,
        name: String(vals.name || '').trim(),
        send_policy: String(vals.send_policy || 'confirm'),
        whitelist: String(vals.whitelist || '').trim(),
        is_default: platformAccounts.length === 0 ? 'true' : 'false',
        connected: 'true',
      })
      if (isEmail && saved?.id) {
        await runPluginCmd('im-bridge.email-config', {
          account_id: saved.id,
          username: String(vals.username || '').trim(),
          password: String(vals.password || ''),
          mailbox: String(vals.mailbox || 'INBOX').trim(),
          imap_host: String(vals.imap_host || '').trim(),
          imap_port: String(vals.imap_port || '993').trim(),
          imap_security: 'tls',
          smtp_host: String(vals.smtp_host || '').trim(),
          smtp_port: String(vals.smtp_port || '465').trim(),
          smtp_security: 'tls',
        })
      }
      message.success(t('plugins.connector.saved'))
      form.resetFields()
      onChanged()
    } catch (e: any) {
      if (e?.errorFields) return
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const handleOauth = async (accountId: string) => {
    setBusy(true)
    try {
      const job: { state?: string; message?: string; authorization_url?: string } = await runPluginCmd('im-bridge.oauth-start', { account_id: accountId })
      if (job?.authorization_url) setAuthUrl(job.authorization_url)
      message.info(job?.message || job?.state || t('plugins.runDone'))
      onChanged()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const handleSync = async (accountId: string) => {
    setBusy(true)
    try {
      const res: { pulled?: number; newItems?: number } = await runPluginCmd('im-bridge.sync', { account_id: accountId })
      message.success(t('plugins.connector.synced', { n: res?.pulled ?? res?.newItems ?? 0 }))
      onChanged()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const handleRemove = async (accountId: string) => {
    setBusy(true)
    try {
      await runPluginCmd('im-bridge.accounts-remove', { id: accountId })
      message.success(t('plugins.connector.removed'))
      onChanged()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={460}
      destroyOnHidden
      title={
        <div className="tt-connector-drawer-title">
          <PluginLogo pluginId={pluginId} icon={connectorIcon} connectorId={connectorId} size={22} />
          <span>{title}</span>
        </div>
      }
      footer={
        <div className="tt-connector-drawer-foot">
          <Button onClick={() => { onClose(); onOpenWorkspace() }}>{t('plugins.connector.openWorkspace')}</Button>
          <Button type="primary" loading={busy} onClick={() => { void handleSave() }}>{t('plugins.connector.saveAccount')}</Button>
        </div>
      }
    >
      <div className="tt-connector-drawer-body">
        {platformAccounts.length > 0 && (
          <section className="tt-connector-drawer-section">
            <h4>{t('plugins.connector.boundAccounts')}</h4>
            <div className="tt-connector-acc-list">
              {platformAccounts.map(acc => (
                <div className="tt-connector-acc-item" key={acc.id}>
                  <div className="tt-connector-acc-meta">
                    <strong>{acc.name}</strong>
                    <div className="tt-connector-acc-tags">
                      <Tag color={acc.connected ? 'success' : 'warning'}>{acc.connected ? t('plugins.stateEnabled') : t('plugins.connector.notConnected')}</Tag>
                      {acc.send_policy && <Tag>{acc.send_policy}</Tag>}
                    </div>
                  </div>
                  <div className="tt-connector-acc-ops">
                    {isOauth && <button type="button" className="tt-act" disabled={busy} onClick={() => { void handleOauth(acc.id) }}>{t('plugins.connector.verifyOauth')}</button>}
                    <button type="button" className="tt-act" disabled={busy} onClick={() => { void handleSync(acc.id) }}>{t('plugins.connector.syncNow')}</button>
                    <button type="button" className="tt-act danger" disabled={busy} onClick={() => { void handleRemove(acc.id) }}>{t('plugins.connector.remove')}</button>
                  </div>
                </div>
              ))}
            </div>
          </section>
        )}

        {authUrl && (
          <div className="tt-connector-oauth-box">
            <a href={authUrl} target="_blank" rel="noreferrer">{authUrl}</a>
          </div>
        )}

        <section className="tt-connector-drawer-section">
          <h4>{t('plugins.connector.addAccount')}</h4>
          {isEmail && (
            <div className="tt-connector-presets">
              <span className="tt-connector-presets-label">{t('plugins.connector.emailPresets')}</span>
              <div className="tt-connector-presets-row">
                {EMAIL_PRESETS.map(p => (
                  <button
                    key={p.id}
                    type="button"
                    className={preset === p.id ? 'tt-connector-preset active' : 'tt-connector-preset'}
                    onClick={() => applyPreset(p.id)}
                  >
                    {p.label}
                  </button>
                ))}
                <button
                  type="button"
                  className={preset === 'custom' ? 'tt-connector-preset active' : 'tt-connector-preset'}
                  onClick={() => applyPreset('custom')}
                >
                  {t('plugins.connector.presetCustom')}
                </button>
              </div>
            </div>
          )}

          <Form form={form} layout="vertical" size="middle">
            <Form.Item name="name" label={t('plugins.connector.accountName')} rules={[{ required: true }]}>
              <Input placeholder={t('plugins.connector.accountNamePlaceholder')} />
            </Form.Item>

            {isEmail && (
              <>
                <Form.Item name="username" label={t('plugins.connector.emailAddress')} rules={[{ required: true }]}>
                  <Input placeholder={t('plugins.connector.emailAddressPlaceholder')} />
                </Form.Item>
                <Form.Item name="password" label={t('plugins.connector.emailPassword')} rules={[{ required: true }]}>
                  <Input.Password placeholder={t('plugins.connector.emailPasswordPlaceholder')} />
                </Form.Item>
                <div className="tt-connector-grid-2">
                  <Form.Item name="imap_host" label={t('plugins.connector.imapHost')} rules={[{ required: true }]}>
                    <Input />
                  </Form.Item>
                  <Form.Item name="imap_port" label={t('plugins.connector.imapPort')}>
                    <Input />
                  </Form.Item>
                  <Form.Item name="smtp_host" label={t('plugins.connector.smtpHost')} rules={[{ required: true }]}>
                    <Input />
                  </Form.Item>
                  <Form.Item name="smtp_port" label={t('plugins.connector.smtpPort')}>
                    <Input />
                  </Form.Item>
                </div>
                <Form.Item name="mailbox" label={t('plugins.connector.mailbox')}>
                  <Input />
                </Form.Item>
              </>
            )}

            <Form.Item name="send_policy" label={t('plugins.connector.sendPolicy')}>
              <Select options={[
                { value: 'confirm', label: t('plugins.connector.policyConfirm') },
                { value: 'whitelist', label: t('plugins.connector.policyWhitelist') },
                { value: 'draft', label: t('plugins.connector.policyDraft') },
              ]} />
            </Form.Item>

            <Form.Item name="whitelist" label={t('plugins.connector.whitelist')}>
              <Input placeholder={t('plugins.connector.whitelistPlaceholder')} />
            </Form.Item>

            {isOauth && <p className="tt-connector-hint">{t('plugins.connector.oauthHint')}</p>}
            {connectorId === 'slack' && <p className="tt-connector-hint">{t('plugins.connector.slackHint')}</p>}
          </Form>
        </section>
      </div>
    </Drawer>
  )
}
