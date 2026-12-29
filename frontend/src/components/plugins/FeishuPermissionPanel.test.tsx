// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest'
import ConnectorConfigDrawer from './ConnectorConfigDrawer'
import { FEISHU_DEFAULT_GROUPS, FEISHU_DEFAULT_SCOPES } from './FeishuPermissionPanel'
import { api } from '../../api'

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../i18n', () => ({
  useI18n: () => ({
    t: (key: string, vars?: Record<string, string | number>) =>
      vars ? `${key}:${JSON.stringify(vars)}` : key,
    locale: 'zh-CN',
  }),
}))

beforeAll(() => {
  const style = window.getComputedStyle
  window.getComputedStyle = element => style(element)
  window.matchMedia = vi.fn().mockImplementation(() => ({
    matches: false,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
})

beforeEach(() => {
  window.localStorage.clear()
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  vi.mocked(api).mockReset()
})

it('shows basic and expandable advanced Feishu permissions on Step 1 QR screen', async () => {
  vi.mocked(api).mockImplementation(async (_method, _path, body: any) => {
    if (body?.command === 'im-bridge.detect-local') return { feishu_cli_ready: true }
    if (body?.command === 'im-bridge.accounts-save') {
      return { id: 'acc_feishu_1', platform: 'feishu', name: 'Work Feishu', connected: false }
    }
    if (body?.command === 'im-bridge.oauth-start') {
      return {
        step: 'config',
        state: 'waiting',
        authorization_url: 'https://open.feishu.cn/app/setup?code=123',
        message: 'Scan QR 1/2',
      }
    }
    return {}
  })

  render(
    <ConnectorConfigDrawer
      open
      pluginId="roam.im-bridge"
      connectorId="feishu"
      title="飞书 (Feishu)"
      accounts={[]}
      onClose={vi.fn()}
      onChanged={vi.fn()}
      onOpenWorkspace={vi.fn()}
    />,
  )

  const dialog = await screen.findByRole('dialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'plugins.connector.nextConfigApp' }))

  // Step 1 QR pane AND permission list appear together
  await waitFor(() => expect(within(dialog).getByText('Scan QR 1/2')).toBeTruthy())
  expect(within(dialog).getByText('plugins.connector.permBasicHeading')).toBeTruthy()
  expect(within(dialog).getByText('plugins.connector.permReadTitle')).toBeTruthy()
  expect(within(dialog).getByText('plugins.connector.permSendTitle')).toBeTruthy()

  // Request button is disabled while Step 1 is pending, with hint shown
  const requestBtn = within(dialog).getByRole('button', { name: 'plugins.connector.requestPermissions' }) as HTMLButtonElement
  expect(requestBtn.disabled).toBe(true)
  expect(within(dialog).getByText('plugins.connector.permLockedHint')).toBeTruthy()

  // Advanced / extended permissions expand to show connection, contacts, documents, tasks
  const advToggle = within(dialog).getByRole('button', { name: /plugins\.connector\.permAdvancedHeading/ })
  expect(advToggle.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(advToggle)
  expect(advToggle.getAttribute('aria-expanded')).toBe('true')
  expect(within(dialog).getByText('plugins.connector.permGroupConnection')).toBeTruthy()
  expect(within(dialog).getByText('plugins.connector.permGroupContacts')).toBeTruthy()
  expect(within(dialog).getByText('plugins.connector.permGroupDocuments')).toBeTruthy()
  expect(within(dialog).getByText('plugins.connector.permGroupTasks')).toBeTruthy()
})

it('submits selected basic + advanced scopes and renders waiting_app scope-apply link', async () => {
  const oauthStartCalls: Array<Record<string, string>> = []
  vi.mocked(api).mockImplementation(async (_method, _path, body: any) => {
    if (body?.command === 'im-bridge.detect-local') return { feishu_cli_ready: true }
    if (body?.command === 'im-bridge.oauth-permissions') {
      return {
        account_id: 'acc_feishu_1',
        app_configured: true,
        user_available: false,
        default_scopes: FEISHU_DEFAULT_SCOPES,
        groups: FEISHU_DEFAULT_GROUPS.map(g => ({
          ...g,
          scopes: g.scopes.map(s => ({
            ...s,
            app_enabled: s.scope !== 'docx:document:readonly',
          })),
        })),
      }
    }
    if (body?.command === 'im-bridge.oauth-start') {
      oauthStartCalls.push(body.args)
      return {
        step: 'login',
        state: 'waiting_app',
        application_url: 'https://open.feishu.cn/page/scope-apply?clientID=cli_demo&scopes=docx%3Adocument%3Areadonly',
        app_missing_scopes: ['docx:document:readonly'],
        requested_scopes: String(body.args.scopes || '').split(' '),
        message: 'Waiting for app scope approval',
      }
    }
    return {}
  })

  render(
    <ConnectorConfigDrawer
      open
      pluginId="roam.im-bridge"
      connectorId="feishu"
      title="飞书 (Feishu)"
      accounts={[{ id: 'acc_feishu_1', platform: 'feishu', name: 'Work Feishu', connected: true }]}
      onClose={vi.fn()}
      onChanged={vi.fn()}
      onOpenWorkspace={vi.fn()}
    />,
  )

  const dialog = await screen.findByRole('dialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'plugins.connector.managePermissions' }))

  await waitFor(() => expect(within(dialog).getByText('plugins.connector.permBasicHeading')).toBeTruthy())

  // Expand advanced permissions and select Documents group
  fireEvent.click(within(dialog).getByRole('button', { name: /plugins\.connector\.permAdvancedHeading/ }))
  const docsCheckbox = within(dialog).getByRole('checkbox', { name: 'plugins.connector.permGroupDocuments' })
  fireEvent.click(docsCheckbox)

  // Request selected permissions
  fireEvent.click(within(dialog).getByRole('button', { name: 'plugins.connector.requestPermissions' }))

  await waitFor(() => expect(within(dialog).getByText('plugins.connector.waitingAppTitle')).toBeTruthy())
  const scopeLink = within(dialog).getByRole('link', { name: 'plugins.connector.openAppScopePage' }) as HTMLAnchorElement
  expect(scopeLink.href).toContain('open.feishu.cn/page/scope-apply')
  expect(oauthStartCalls.length).toBe(1)
  expect(oauthStartCalls[0].scopes).toContain('docx:document:readonly')
  expect(oauthStartCalls[0].scopes).toContain('im:message:readonly')

  // Reset defaults updates selection and enables re-request button
  fireEvent.click(within(dialog).getByRole('button', { name: 'plugins.connector.permResetDefault' }))
  expect(within(dialog).getByRole('button', { name: 'plugins.connector.reRequestPermissions' })).toBeTruthy()
})
