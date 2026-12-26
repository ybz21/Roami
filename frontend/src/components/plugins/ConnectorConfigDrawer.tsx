import { useCallback, useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Steps, Tag, message } from 'antd'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '../../api'
import { useI18n } from '../../i18n'
import { ChatIcon, PlusIcon } from '../../icons'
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

type LocalDetectInfo = {
  feishu_cli_ready?: boolean
  dingtalk_cli_ready?: boolean
  superwork_found?: boolean
  superwork_db_path?: string
  superwork_accounts?: number
  superwork_messages?: number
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
  const [connectForm] = Form.useForm()
  const [policyForm] = Form.useForm()
  const [busy, setBusy] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testNotice, setTestNotice] = useState<{ ok: boolean; text: string } | null>(null)
  const [preset, setPreset] = useState('gmail')
  const [step, setStep] = useState<0 | 1 | 2>(0)
  const [wizardVisible, setWizardVisible] = useState(true)
  const [activeAccount, setActiveAccount] = useState<ConnectorAccountSummary | null>(null)
  const [authUrl, setAuthUrl] = useState('')
  const [authDone, setAuthDone] = useState(false)
  const [localInfo, setLocalInfo] = useState<LocalDetectInfo | null>(null)

  const isEmail = connectorId === 'email'
  const isOauth = connectorId === 'feishu' || connectorId === 'dingtalk'
  const platformAccounts = accounts.filter(a => a.platform === connectorId)

  const runPluginCmd = useCallback((command: string, args: Record<string, string> = {}) =>
    api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, { command, args }), [pluginId])

  useEffect(() => {
    if (!open || !pluginId) return
    setAuthUrl('')
    setAuthDone(false)
    setTestNotice(null)
    setActiveAccount(null)
    setStep(0)
    setWizardVisible(platformAccounts.length === 0)
    connectForm.resetFields()
    policyForm.resetFields()
    if (isEmail) {
      const p = EMAIL_PRESETS[0]
      setPreset(p.id)
      connectForm.setFieldsValue({
        mailbox: 'INBOX',
        imap_host: p.imapHost,
        imap_port: p.imapPort,
        smtp_host: p.smtpHost,
        smtp_port: p.smtpPort,
      })
    }
    void runPluginCmd('im-bridge.detect-local', {})
      .then((info: LocalDetectInfo) => setLocalInfo(info || null))
      .catch(() => setLocalInfo(null))
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, pluginId, connectorId])

  // Auto-poll OAuth status while QR code is displayed in Step 2
  useEffect(() => {
    if (!open || !authUrl || !activeAccount?.id) return
    const timer = window.setInterval(() => {
      void runPluginCmd('im-bridge.oauth-status', { account_id: activeAccount.id })
        .then((job: { state?: string; message?: string }) => {
          if (job?.state === 'completed') {
            setAuthUrl('')
            setAuthDone(true)
            message.success(job.message || t('plugins.connector.saved'))
            onChanged()
          }
        })
        .catch(() => {})
    }, 2500)
    return () => window.clearInterval(timer)
  }, [open, authUrl, activeAccount?.id, runPluginCmd, onChanged, t])

  const applyPreset = (id: string) => {
    setPreset(id)
    setTestNotice(null)
    const p = EMAIL_PRESETS.find(item => item.id === id)
    if (p) {
      connectForm.setFieldsValue({
        imap_host: p.imapHost,
        imap_port: p.imapPort,
        smtp_host: p.smtpHost,
        smtp_port: p.smtpPort,
      })
    }
  }

  const handleTestEmail = async () => {
    try {
      const vals = await connectForm.validateFields(['username', 'password', 'imap_host'])
      setTesting(true)
      setTestNotice(null)
      const res: { ok?: boolean; latency_ms?: number } = await runPluginCmd('im-bridge.email-test', {
        username: String(vals.username || '').trim(),
        password: String(vals.password || ''),
        imap_host: String(vals.imap_host || '').trim(),
        imap_port: String(connectForm.getFieldValue('imap_port') || '993').trim(),
        imap_security: 'tls',
      })
      const text = t('plugins.connector.testOk', { ms: res?.latency_ms ?? 0 })
      setTestNotice({ ok: true, text })
      message.success(text)
    } catch (e: any) {
      if (e?.errorFields) return
      const errText = e?.message || String(e)
      setTestNotice({ ok: false, text: errText })
      message.error(errText)
    } finally {
      setTesting(false)
    }
  }

  // Step 1 -> Step 2: create account with safe passive defaults (confirm), then start OAuth or initial sync
  const handleStep1Next = async () => {
    try {
      const vals = await connectForm.validateFields()
      setBusy(true)
      const fallbackName = `${title} #${platformAccounts.length + 1}`
      const accName = String(vals.name || '').trim() || (isEmail ? String(vals.username || '').trim() : fallbackName)
      const saved: ConnectorAccountSummary = await runPluginCmd('im-bridge.accounts-save', {
        platform: connectorId,
        name: accName,
        send_policy: 'confirm',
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
      setActiveAccount(saved)
      policyForm.setFieldsValue({ send_policy: saved.send_policy || 'confirm', whitelist: (saved.whitelist || []).join(', ') })
      onChanged()

      if (isOauth && saved?.id) {
        try {
          const job: { state?: string; authorization_url?: string } = await runPluginCmd('im-bridge.oauth-start', { account_id: saved.id })
          if (job?.authorization_url) setAuthUrl(job.authorization_url)
          if (job?.state === 'completed') setAuthDone(true)
        } catch {
          // Allow user to retry OAuth inside Step 2
        }
      } else if (saved?.id) {
        setAuthDone(true)
        void runPluginCmd('im-bridge.sync', { account_id: saved.id }).catch(() => {})
      }
      setStep(1)
    } catch (e: any) {
      if (e?.errorFields) return
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  // Step 3: optional outbound send policy & whitelist update
  const handleSavePolicy = async () => {
    if (!activeAccount?.id) return
    try {
      const vals = await policyForm.validateFields()
      setBusy(true)
      await runPluginCmd('im-bridge.accounts-save', {
        id: activeAccount.id,
        platform: activeAccount.platform,
        name: activeAccount.name,
        send_policy: String(vals.send_policy || 'confirm'),
        whitelist: String(vals.whitelist || '').trim(),
        is_default: activeAccount.is_default ? 'true' : 'false',
        connected: activeAccount.connected ? 'true' : 'false',
      })
      message.success(t('plugins.saved'))
      onChanged()
    } catch (e: any) {
      if (e?.errorFields) return
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const handleOauth = async (acc: ConnectorAccountSummary) => {
    setBusy(true)
    try {
      setActiveAccount(acc)
      setWizardVisible(true)
      setStep(1)
      const job: { state?: string; message?: string; authorization_url?: string } = await runPluginCmd('im-bridge.oauth-start', { account_id: acc.id })
      setAuthUrl(job?.authorization_url || '')
      setAuthDone(job?.state === 'completed')
      message.info(job?.message || job?.state || t('plugins.runDone'))
      onChanged()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const openPolicyFor = (acc: ConnectorAccountSummary) => {
    setActiveAccount(acc)
    policyForm.setFieldsValue({ send_policy: acc.send_policy || 'confirm', whitelist: (acc.whitelist || []).join(', ') })
    setWizardVisible(true)
    setStep(2)
  }

  const handleCopyAuthUrl = async () => {
    if (!authUrl) return
    try {
      await navigator.clipboard.writeText(authUrl)
      message.success(t('plugins.connector.copied'))
    } catch {
      message.info(authUrl)
    }
  }

  const handleImportSuperWork = async () => {
    if (!localInfo?.superwork_db_path) return
    setBusy(true)
    try {
      const res: { imported_accounts?: number; imported_messages?: number } = await runPluginCmd('im-bridge.import-superwork', {
        db: localInfo.superwork_db_path,
        limit: '500',
      })
      message.success(t('plugins.connector.imported', {
        accounts: res?.imported_accounts ?? 0,
        messages: res?.imported_messages ?? 0,
      }))
      onChanged()
      setWizardVisible(false)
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
      if (activeAccount?.id === accountId) {
        setActiveAccount(null)
        setStep(0)
      }
      onChanged()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const cliReady = connectorId === 'feishu' ? localInfo?.feishu_cli_ready : connectorId === 'dingtalk' ? localInfo?.dingtalk_cli_ready : undefined

  return (
    <Modal
      open={open}
      onCancel={onClose}
      width={620}
      centered
      destroyOnHidden
      title={
        <div className="tt-connector-drawer-title">
          <PluginLogo pluginId={pluginId} icon={connectorIcon} connectorId={connectorId} size={22} />
          <span>{title}</span>
          {isOauth && cliReady !== undefined && (
            <Tag color={cliReady ? 'success' : 'default'}>
              {t(cliReady ? 'plugins.connector.cliReady' : 'plugins.connector.cliMissing')}
            </Tag>
          )}
        </div>
      }
      footer={
        <div className="tt-connector-drawer-foot">
          <Button icon={<ChatIcon size={14} />} onClick={() => { onClose(); onOpenWorkspace() }}>
            {t('plugins.connector.openWorkspace')}
          </Button>
          <div className="tt-connector-drawer-foot-right">
            {wizardVisible && step > 0 && (
              <Button onClick={() => setStep((step - 1) as 0 | 1 | 2)}>
                {t('plugins.connector.prevStep')}
              </Button>
            )}
            {wizardVisible && step === 0 && isEmail && (
              <Button loading={testing} onClick={() => { void handleTestEmail() }}>
                {t('plugins.connector.testConnection')}
              </Button>
            )}
            {wizardVisible && step === 0 && (
              <Button type="primary" loading={busy} onClick={() => { void handleStep1Next() }}>
                {t(isOauth ? 'plugins.connector.nextOauth' : 'plugins.connector.nextSync')}
              </Button>
            )}
            {wizardVisible && step === 1 && (
              <Button type="primary" icon={<ChatIcon size={14} />} onClick={() => { onClose(); onOpenWorkspace() }}>
                {t('plugins.connector.goWorkspace')}
              </Button>
            )}
            {wizardVisible && step === 2 && (
              <Button type="primary" loading={busy} onClick={() => { void handleSavePolicy() }}>
                {t('plugins.connector.savePolicy')}
              </Button>
            )}
          </div>
        </div>
      }
    >
      <div className="tt-connector-drawer-body">
        {localInfo?.superwork_found && (localInfo.superwork_accounts || 0) > 0 && (
          <div className="tt-connector-detect-bar">
            <span>{t('plugins.connector.detectSuperWork', {
              accounts: localInfo.superwork_accounts || 0,
              messages: localInfo.superwork_messages || 0,
            })}</span>
            <Button size="small" type="primary" loading={busy} onClick={() => { void handleImportSuperWork() }}>
              {t('plugins.connector.importNow')}
            </Button>
          </div>
        )}

        {platformAccounts.length > 0 && (
          <section className="tt-connector-drawer-section">
            <div className="tt-connector-section-bar">
              <h4>{t('plugins.connector.boundAccounts')}</h4>
              {!wizardVisible && (
                <button
                  type="button"
                  className="tt-act"
                  onClick={() => { setWizardVisible(true); setStep(0); setActiveAccount(null); setAuthUrl(''); setAuthDone(false) }}
                >
                  <PlusIcon size={13} />{t('plugins.connector.addAnother')}
                </button>
              )}
            </div>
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
                    {isOauth && <button type="button" className="tt-act" disabled={busy} onClick={() => { void handleOauth(acc) }}>{t('plugins.connector.verifyOauth')}</button>}
                    <button type="button" className="tt-act" disabled={busy} onClick={() => { void handleSync(acc.id) }}>{t('plugins.connector.syncNow')}</button>
                    <button type="button" className="tt-act" disabled={busy} onClick={() => openPolicyFor(acc)}>{t('plugins.connector.editPolicy')}</button>
                    <button type="button" className="tt-act danger" disabled={busy} onClick={() => { void handleRemove(acc.id) }}>{t('plugins.connector.remove')}</button>
                  </div>
                </div>
              ))}
            </div>
          </section>
        )}

        {wizardVisible && (
          <section className="tt-connector-drawer-section">
            <Steps
              size="small"
              current={step}
              onChange={(next) => { if (next === 0 || activeAccount) setStep(next as 0 | 1 | 2) }}
              items={[
                { title: t('plugins.connector.stepConnect') },
                { title: t('plugins.connector.stepAuth') },
                { title: t('plugins.connector.stepPolicy') },
              ]}
            />

            {/* STEP 1: Minimal passive connection */}
            {step === 0 && (
              <div className="tt-connector-step-pane">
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

                {testNotice && <Alert type={testNotice.ok ? 'success' : 'error'} showIcon message={testNotice.text} />}

                <Form form={connectForm} layout="vertical" size="middle">
                  <Form.Item
                    name="name"
                    label={t(isOauth ? 'plugins.connector.accountNameOptional' : 'plugins.connector.accountName')}
                    rules={isOauth ? undefined : [{ required: !isEmail }]}
                  >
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

                  {isOauth && <p className="tt-connector-hint">{t('plugins.connector.oauthHint')}</p>}
                  {connectorId === 'slack' && <p className="tt-connector-hint">{t('plugins.connector.slackHint')}</p>}
                </Form>
              </div>
            )}

            {/* STEP 2: Authorize & Passive Read Ready */}
            {step === 1 && (
              <div className="tt-connector-step-pane">
                {authUrl ? (
                  <div className="tt-connector-qr-panel">
                    <div className="tt-connector-qr-box">
                      <QRCodeSVG value={authUrl} size={136} level="M" />
                    </div>
                    <div className="tt-connector-qr-info">
                      <p className="tt-connector-hint">{t('plugins.connector.qrHint')}</p>
                      <div className="tt-connector-qr-actions">
                        <a className="tt-act" href={authUrl} target="_blank" rel="noreferrer">{t('plugins.connector.openAuthPage')}</a>
                        <button type="button" className="tt-act" onClick={() => { void handleCopyAuthUrl() }}>{t('plugins.connector.copyAuthUrl')}</button>
                      </div>
                    </div>
                  </div>
                ) : (
                  <Alert
                    type={authDone || !isOauth ? 'success' : 'info'}
                    showIcon
                    message={t('plugins.connector.passiveReadyTitle')}
                    description={t('plugins.connector.passiveReadyDesc')}
                  />
                )}
                <div className="tt-connector-step2-actions">
                  {activeAccount && (
                    <Button loading={busy} onClick={() => { void handleSync(activeAccount.id) }}>
                      {t('plugins.connector.syncNow')}
                    </Button>
                  )}
                  <Button onClick={() => setStep(2)}>
                    {t('plugins.connector.configPolicyOptional')}
                  </Button>
                </div>
              </div>
            )}

            {/* STEP 3: Optional Outbound Send Policy & Whitelist */}
            {step === 2 && (
              <div className="tt-connector-step-pane">
                <p className="tt-connector-hint">{t('plugins.connector.policyOptionalHint')}</p>
                <Form form={policyForm} layout="vertical" size="middle">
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
                </Form>
              </div>
            )}
          </section>
        )}
      </div>
    </Modal>
  )
}
