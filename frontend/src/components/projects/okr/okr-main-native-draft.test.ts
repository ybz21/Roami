// @vitest-environment jsdom
import { beforeEach, expect, it } from 'vitest'
import { nativeMainRequest } from './okr-main-native-draft'

const savedKey = 'roami.okr.main.draft:test'
const frozen = { version: 1 as const, revision: 8, draft: { objective: 'Frozen draft' } }
const fresh = { version: 1 as const, revision: 9, draft: { objective: 'Fresh draft' } }
beforeEach(() => localStorage.clear())

it('reuses the frozen context from the new fields slot with the original request key', () => {
  localStorage.setItem(savedKey + ':native-pending', JSON.stringify({ cid: 'main', text: 'Continue', key: 'stable-key', fields: { okrContext: frozen } }))
  expect(nativeMainRequest(savedKey, 'main', 'Continue', fresh)).toEqual({ cid: 'main', text: 'Continue', key: 'stable-key', okrContext: frozen })
})

it('reuses a legacy top-level context when the pending record predates the fields slot', () => {
  localStorage.setItem(savedKey + ':pending', JSON.stringify({ cid: 'main', text: 'Continue', key: 'legacy-key', okrContext: frozen }))
  expect(nativeMainRequest(savedKey, 'main', 'Continue', fresh)).toEqual({ cid: 'main', text: 'Continue', key: 'legacy-key', okrContext: frozen })
})

it('uses the fresh context when a reused key has no saved context', () => {
  localStorage.setItem(savedKey + ':native-pending', JSON.stringify({ cid: 'main', text: 'Continue', key: 'bare-key' }))
  expect(nativeMainRequest(savedKey, 'main', 'Continue', fresh)).toEqual({ cid: 'main', text: 'Continue', key: 'bare-key', okrContext: fresh })
})
