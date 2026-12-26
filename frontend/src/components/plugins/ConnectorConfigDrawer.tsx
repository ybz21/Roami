import { useCallback, useEffect, useState } from 'react'
import { Alert, Button, Form, Input, Modal, Select, Spin, Steps, Tag, message } from 'antd'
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

type OAuthJobState = {
  step?: string
  state?: string // idle | starting | waiting | completed | failed
  authorization_url?: string
  message?: string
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
  const [mode, setMode] = useState<'list' | 'wizard' | 'policy'>('wizard')
  const [step, setStep] = useState<0 | 1 | 2>(0)
  const [busy, setBusy] = useState(false)
  const [installingCli, setInstallingCli] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testNotice, setTestNotice] = useState<{ ok: boolean; text: string } | null>(null)
  const [preset, setPreset] = useState('gmail')
  const [activeAccount, setActiveAccount] = useState<ConnectorAccountSummary | null>(null)
  const [job, setJob] = useState<OAuthJobState | null>(null)
  const [localInfo, setLocalInfo] = useState<LocalDetectInfo | null>(null)

  const isFeishu = connectorId === 'feishu'
  const isDingTalk = connectorId === 'dingtalk'
  const isEmail = connectorId === 'email'
  const isOauth = isFeishu || isDingTalk
  const platformAccounts = accounts.filter(a => a.platform === connectorId)
  const cliReady = isFeishu ? localInfo?.feishu_cli_ready : isDingTalk ? localInfo?.dingtalk_cli_ready : true

  const runPluginCmd = useCallback((command: string, args: Record<string, string> = {}) =>
    api('POST', `/plugins/${encodeURIComponent(pluginId)}/run`, { command, args }), [pluginId])

  const refreshLocal = useCallback(() => {
    if (!pluginId) return
    void runPluginCmd('im-bridge.detect-local', {})
      .then((info: LocalDetectInfo) => setLocalInfo(info || null))
      .catch(() => setLocalInfo(null))
  }, [pluginId, runPluginCmd])

  useEffect(() => {
    if (!open || !pluginId) return
    setJob(null)
    setTestNotice(null)
    setActiveAccount(null)
    setStep(0)
    setMode(platformAccounts.length > 0 ? 'list' : 'wizard')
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
    refreshLocal()
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, pluginId, connectorId])

  const startOauthStep = useCallback(async (accountId: string, targetStep: 'config' | 'login') => {
    setJob({ step: targetStep, state: 'starting', message: t('plugins.connector.fetchingQr') })
    try {
      const res: OAuthJobState = await runPluginCmd('im-bridge.oauth-start', { account_id: accountId, step: targetStep })
      setJob(res || { step: targetStep, state: 'failed' })
    } catch (e: any) {
      setJob({ step: targetStep, state: 'failed', message: e?.message || String(e) })
    }
  }, [runPluginCmd, t])

  // Poll live OAuth status every 1.5s while QR step is starting or waiting
  useEffect(() => {
    if (!open || mode !== 'wizard' || !activeAccount?.id) return
    if (!job || (job.state !== 'starting' && job.state !== 'waiting')) return
    const timer = window.setInterval(() => {
      void runPluginCmd('im-bridge.oauth-status', { account_id: activeAccount.id })
        .then((next: OAuthJobState) => {
          if (!next) return
          setJob(next)
          if (next.state === 'completed') {
            if (isFeishu && next.step === 'config') {
              // QR 1 (app config) done -> automatically advance to QR 2 (user login)!
              setStep(2)
              void startOauthStep(activeAccount.id, 'login')
            } else {
              // Final user login done -> refresh accounts and trigger initial sync
              onChanged()
              void runPluginCmd('im-bridge.sync', { account_id: activeAccount.id }).catch(() => {})
            }
          }
        })
        .catch(() => {})
    }, 1500)
    return () => window.clearInterval(timer)
  }, [open, mode, activeAccount?.id, job, isFeishu, runPluginCmd, startOauthStep, onChanged])

  const handleInstallCli = async () => {
    setInstallingCli(true)
    try {
      await runPluginCmd('im-bridge.cli-install', { platform: connectorId })
      message.success(t('plugins.connector.cliInstalled'))
      refreshLocal()
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setInstallingCli(false)
    }
  }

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

  const handleStep0Next = async () => {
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
        connected: isOauth ? 'false' : 'true',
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
      onChanged()

      if (isOauth && saved?.id) {
        setStep(1)
        await startOauthStep(saved.id, isFeishu ? 'config' : 'login')
      } else if (saved?.id) {
        setStep(1)
        setJob({ step: 'login', state: 'completed', message: t('plugins.connector.authCompleted') })
        void runPluginCmd('im-bridge.sync', { account_id: saved.id }).catch(() => {})
      }
    } catch (e: any) {
      if (e?.errorFields) return
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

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
      setMode('list')
    } catch (e: any) {
      if (e?.errorFields) return
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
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
      setMode('list')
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
      if (platformAccounts.length <= 1) {
        setMode('wizard')
        setStep(0)
        setActiveAccount(null)
        setJob(null)
      }
    } catch (e: any) {
      message.error(e?.message || String(e))
    } finally {
      setBusy(false)
    }
  }

  const handleCopyAuthUrl = async () => {
    if (!job?.authorization_url) return
    try {
      await navigator.clipboard.writeText(job.authorization_url)
      message.success(t('plugins.connector.copied'))
    } catch {
      message.info(job.authorization_url)
    }
  }

  const wizardSteps = isFeishu
    ? [
        { title: t('plugins.connector.stepConnect') },
        { title: t('plugins.connector.stepConfigApp') },
        { title: t('plugins.connector.stepUserLogin') },
      ]
    : [
        { title: t('plugins.connector.stepConnect') },
        { title: t('plugins.connector.stepAuth') },
      ]

  const isFinalDone = (isFeishu ? step === 2 : step === 1) && job?.state === 'completed'

  return (
    <Modal
      open={open}
      onCancel={onClose}
      width={600}
      centered
      destroyOnHidden
      title={
        <div className="tt-connector-drawer-title">
          <PluginLogo pluginId={pluginId} icon={connectorIcon} connectorId={connectorId} size={22} />
          <span>{title}</span>
          {isOauth && localInfo && (
            <Tag color={cliReady ? 'success' : 'warning'}>
              {t(cliReady ? 'plugins.connector.cliReady' : 'plugins.connector.cliMissing')}
            </Tag>
          )}
        </div>
      }
      footer={
        <div className="tt-connector-drawer-foot">
          <div className="tt-connector-drawer-foot-left">
            {mode !== 'list' && platformAccounts.length > 0 ? (
              <Button onClick={() => { setMode('list'); setJob(null) }}>{t('plugins.connector.backToList')}</Button>
            ) : !isFinalDone ? (
              <Button icon={<ChatIcon size={14} />} onClick={() => { onClose(); onOpenWorkspace() }}>
                {t('plugins.connector.openWorkspace')}
              </Button>
            ) : <span />}
          </div>
          <div className="tt-connector-drawer-foot-right">
            {mode === 'wizard' && step === 0 && isEmail && (
              <Button loading={testing} onClick={() => { void handleTestEmail() }}>
                {t('plugins.connector.testConnection')}
              </Button>
            )}
            {mode === 'wizard' && step === 0 && (
              <Button type="primary" loading={busy} disabled={isOauth && cliReady === false} onClick={() => { void handleStep0Next() }}>
                {t(isFeishu ? 'plugins.connector.nextConfigApp' : isDingTalk ? 'plugins.connector.nextOauth' : 'plugins.connector.nextSync')}
              </Button>
            )}
            {mode === 'wizard' && isFinalDone && (
              <Button type="primary" icon={<ChatIcon size={14} />} onClick={() => { onClose(); onOpenWorkspace() }}>
                {t('plugins.connector.goWorkspace')}
              </Button>
            )}
            {mode === 'policy' && (
              <Button type="primary" loading={busy} onClick={() => { void handleSavePolicy() }}>
                {t('plugins.connector.savePolicy')}
              </Button>
            )}
          </div>
        </div>
      }
    >
      <div className="tt-connector-drawer-body">
        {/* VIEW 1: Bound Accounts List (Clean, zero wizard clutter) */}
        {mode === 'list' && (
          <>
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
            <section className="tt-connector-drawer-section">
              <div className="tt-connector-section-bar">
                <h4>{t('plugins.connector.boundAccounts')}</h4>
                <button
                  type="button"
                  className="tt-act"
                  onClick={() => { setMode('wizard'); setStep(0); setActiveAccount(null); setJob(null) }}
                >
                  <PlusIcon size={13} />{t('plugins.connector.addAnother')}
                </button>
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
                      {isOauth && (
                        <button
                          type="button"
                          className="tt-act"
                          disabled={busy}
                          onClick={() => {
                            setActiveAccount(acc)
                            setMode('wizard')
                            setStep(1)
                            void startOauthStep(acc.id, isFeishu ? 'config' : 'login')
                          }}
                        >
                          {t('plugins.connector.verifyOauth')}
                        </button>
                      )}
                      <button type="button" className="tt-act" disabled={busy} onClick={() => { void handleSync(acc.id) }}>{t('plugins.connector.syncNow')}</button>
                      <button
                        type="button"
                        className="tt-act"
                        disabled={busy}
                        onClick={() => {
                          setActiveAccount(acc)
                          policyForm.setFieldsValue({ send_policy: acc.send_policy || 'confirm', whitelist: (acc.whitelist || []).join(', ') })
                          setMode('policy')
                        }}
                      >
                        {t('plugins.connector.editPolicy')}
                      </button>
                      <button type="button" className="tt-act danger" disabled={busy} onClick={() => { void handleRemove(acc.id) }}>{t('plugins.connector.remove')}</button>
                    </div>
                  </div>
                ))}
              </div>
            </section>
          </>
        )}

        {/* VIEW 2: Focused Setup Wizard (2-QR for Feishu, 1-QR for DingTalk, IMAP/SMTP for Email) */}
        {mode === 'wizard' && (
          <section className="tt-connector-drawer-section">
            {localInfo?.superwork_found && (localInfo.superwork_accounts || 0) > 0 && step === 0 && (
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

            {isOauth && localInfo && !cliReady && (
              <Alert
                type="warning"
                showIcon
                message={t('plugins.connector.cliMissing')}
                description={t('plugins.connector.cliMissingDesc')}
                action={
                  <Button size="small" type="primary" loading={installingCli} onClick={() => { void handleInstallCli() }}>
                    {installingCli ? t('plugins.connector.installingCli') : t('plugins.connector.installCli')}
                  </Button>
                }
              />
            )}

            <Steps size="small" current={step} items={wizardSteps} />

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
                </Form>
              </div>
            )}

            {step >= 1 && (
              <div className="tt-connector-step-pane">
                {job?.state === 'starting' && (
                  <div className="tt-connector-qr-loading">
                    <Spin />
                    <span>{job.message || t('plugins.connector.fetchingQr')}</span>
                  </div>
                )}

                {job?.state === 'waiting' && job.authorization_url && (
                  <div className="tt-connector-qr-panel">
                    <div className="tt-connector-qr-box">
                      <QRCodeSVG value={job.authorization_url} size={156} level="M" />
                    </div>
                    <div className="tt-connector-qr-info">
                      <strong>{job.message || t('plugins.connector.qrHint')}</strong>
                      <p className="tt-connector-hint">{t('plugins.connector.qrHint')}</p>
                      <div className="tt-connector-qr-actions">
                        <a className="tt-act" href={job.authorization_url} target="_blank" rel="noreferrer">{t('plugins.connector.openAuthPage')}</a>
                        <button type="button" className="tt-act" onClick={() => { void handleCopyAuthUrl() }}>{t('plugins.connector.copyAuthUrl')}</button>
                      </div>
                    </div>
                  </div>
                )}

                {job?.state === 'failed' && (
                  <Alert
                    type="error"
                    showIcon
                    message={job.message || t('plugins.loadFailed')}
                    action={activeAccount && (
                      <Button size="small" onClick={() => { void startOauthStep(activeAccount.id, (job.step === 'login' ? 'login' : 'config')) }}>
                        {t('plugins.connector.retryQr')}
                      </Button>
                    )}
                  />
                )}

                {job?.state === 'completed' && (
                  <Alert
                    type="success"
                    showIcon
                    message={job.message || t('plugins.connector.authCompleted')}
                  />
                )}
              </div>
            )}
          </section>
        )}

        {/* VIEW 3: Dedicated Send Policy Editor */}
        {mode === 'policy' && activeAccount && (
          <section className="tt-connector-drawer-section">
            <h4>{activeAccount.name} · {t('plugins.connector.stepPolicy')}</h4>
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
          </section>
        )}
      </div>
    </Modal>
  )
}
