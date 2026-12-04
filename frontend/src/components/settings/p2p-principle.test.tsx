// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { P2PPrinciple } from './p2p-principle'

vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
afterEach(cleanup)

it('renders the native three-step hole-punching explainer', () => {
  render(<P2PPrinciple />)
  expect(screen.getByText('settings.p2pPrinciple')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleStep1')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleStep2')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleStep3')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleDirect')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleRelay')).toBeTruthy()
  expect(screen.getByText('settings.p2pPrincipleNotFaster')).toBeTruthy()
})