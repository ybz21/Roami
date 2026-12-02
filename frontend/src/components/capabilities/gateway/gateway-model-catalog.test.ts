import { expect, it } from 'vitest'
import { configuredGatewayModels, directoryModelId, directoryModelTitle } from './gateway-model-catalog'
import type { CatalogModel, ModelCatalog } from '../models/model-hub-api'

const direct: CatalogModel = {
  id: 'internal-route', name: 'Saved model', protocol: 'openai-completions', strategy: 'fixed',
  candidates: [{ sourceId: 'a', model: 'vendor/model' }],
}
const catalog: ModelCatalog = {
  revision: 'r1', baseUrl: '', uses: {}, drafts: [], models: [direct],
  sources: [{ id: 'a', name: 'Source with spaces', baseUrl: 'https://upstream.example', protocol: direct.protocol, authMode: 'bearer' }],
  publishedModelIds: { [direct.id]: 'roami.gateway/local/test/gateway/source/legacy.a1/vendor/model' },
}

it('uses the published source key for a legacy source and copies the published ID', () => {
  const [row] = configuredGatewayModels(catalog)
  expect(directoryModelTitle(row)).toBe('legacy.a1/vendor/model')
  expect(directoryModelId(row)).toBe(catalog.publishedModelIds?.[direct.id])
})

it('does not name a failover route after its first upstream', () => {
  const failover: CatalogModel = {
    ...direct, strategy: 'failover',
    candidates: [...direct.candidates, { sourceId: 'b', model: 'vendor/backup' }],
  }
  const publishedId = 'roami.gateway/local/test/gateway/route/internal-route'
  const [row] = configuredGatewayModels({
    ...catalog, models: [failover], publishedModelIds: { [direct.id]: publishedId },
    sources: [{ ...catalog.sources[0], sourceKey: 'primary' }],
  })
  expect(directoryModelTitle(row)).toBe('Saved model')
  expect(directoryModelId(row)).toBe(publishedId)
  expect(directoryModelTitle({ ...row, gatewayAlias: 'team-fallback' })).toBe('team-fallback')
})
