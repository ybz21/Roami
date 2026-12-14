// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { SdkSettings } from './sdk-settings'

const mocks = vi.hoisted(() => ({ api: vi.fn(), success: vi.fn(), error: vi.fn() }))

vi.mock('../../api', () => ({ api: mocks.api }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (k: string, vars?: Record<string, string>) => (vars ? `${k}:${JSON.stringify(vars)}` : k) }) }))
vi.mock('../cluster/node-url', () => ({ nodeApi: (path: string) => path }))
vi.mock('antd', () => ({
  App: { useApp: () => ({ message: { success: mocks.success, error: mocks.error } }) },
  Alert: ({ message, description }: any) => <div role="status">{message}{description}</div>,
  Button: ({ children, onClick, disabled }: any) => <button type="button" disabled={disabled} onClick={onClick}>{children}</button>,
  Input: Object.assign(
    ({ value, onChange, ...rest }: any) => <input value={value} onChange={onChange} {...rest} />,
    {
      Password: ({ value, onChange, ...rest }: any) => <input type="password" value={value} onChange={onChange} {...rest} />,
      TextArea: ({ value, onChange, ...rest }: any) => <textarea value={value} onChange={onChange} {...rest} />,
    },
  ),
  Space: ({ children }: any) => <div>{children}</div>,
  Spin: () => <span>loading</span>,
  Switch: ({ checked, onChange, ...rest }: any) => (
    <input type="checkbox" checked={checked} onChange={(e) => onChange?.(e.target.checked)} {...rest} />
  ),
  Tag: ({ children }: any) => <span>{children}</span>,
}))

afterEach(cleanup)
beforeEach(() => vi.clearAllMocks())

describe('SdkSettings', () => {
  it('loads current SDK config and generates a hot-reloaded API key', async () => {
    mocks.api.mockImplementation(async (method: string, path: string, body?: Record<string, unknown>) => {
      if (method === 'GET' && path === '/sdk/config') {
        return {
          data: {
            enabled: false,
            hasApiKey: false,
            allowedOrigins: ['https://chem.example.com'],
            frameAncestors: [],
            allowedRoots: ['/srv/workspaces'],
            allowedMcpHosts: [],
            maxUploadBytes: 104857600,
            envOverrides: {},
          },
        }
      }
      if (method === 'PUT' && path === '/sdk/config') {
        return {
          data: {
            saved: true,
            hotReloaded: true,
            generatedApiKey: body?.generateApiKey ? ['rsk', 'demo', 'key', '1234'].join('_') : undefined,
            config: {
              enabled: true,
              hasApiKey: true,
              apiKeyHint: 'rsk_de…1234',
              allowedOrigins: body?.allowedOrigins || [],
              frameAncestors: body?.frameAncestors || [],
              allowedRoots: body?.allowedRoots || [],
              allowedMcpHosts: body?.allowedMcpHosts || [],
              maxUploadBytes: 104857600,
              envOverrides: {},
            },
          },
        }
      }
      return { data: {} }
    })

    render(<SdkSettings />)

    const origins = (await screen.findByLabelText('sdk.allowedOriginsLabel')) as HTMLTextAreaElement
    expect(origins.value).toBe('https://chem.example.com')
    const customKey = screen.getByLabelText('sdk.customKeyLabel') as HTMLInputElement
    expect(customKey.getAttribute('autocomplete')).toBe('new-password')
    expect(customKey.closest('form')).not.toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'sdk.generateKey' }))

    await waitFor(() => {
      expect(screen.getByText('rsk_demo_key_1234')).toBeTruthy()
    })
    expect(mocks.api).toHaveBeenCalledWith('PUT', '/sdk/config', expect.objectContaining({
      enabled: true,
      generateApiKey: true,
      allowedOrigins: ['https://chem.example.com'],
      allowedRoots: ['/srv/workspaces'],
    }))
  })
})
