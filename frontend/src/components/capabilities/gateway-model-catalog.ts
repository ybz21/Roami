import { usePageEffect } from '../../page-activity'
import { useAgentData } from '../agent/useAgentData'
import { loadAgentData } from '../agent/agent-data-cache'
import { MODEL_CATALOG_CHANGED, modelProtocols, type CatalogModel, type ModelCatalog, type ModelDirectoryEntry } from './model-hub-api'

export type GatewayModel = ModelDirectoryEntry
export type GatewayModelCatalog = { revision?: string; models: GatewayModel[]; refreshFailures?: string[] }

export const gatewayDirectoryPath = (revision?: string) => '/agent/model-gateway/models?all=true&refresh=true' + (revision ? '&revision=' + encodeURIComponent(revision) : '')
export const loadGatewayModels = (revision?: string) => loadAgentData<GatewayModelCatalog>(gatewayDirectoryPath(revision), 30_000)

export function useGatewayModelCatalog(revision: string | undefined, active: boolean, includeUpstream = true) {
  const path = includeUpstream ? gatewayDirectoryPath(revision) : revision ? '/agent/model-gateway/models?revision=' + encodeURIComponent(revision) : null
  const result = useAgentData<GatewayModelCatalog>(revision ? path : null, 30_000, 0, 'GET', active)
  const refresh = result.refresh
  usePageEffect(() => {
    window.addEventListener(MODEL_CATALOG_CHANGED, refresh)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, refresh)
  }, [refresh])
  return { ...result, value: result.value?.revision === revision ? result.value : undefined }
}

export const prioritizeGatewayModels = <T extends { kind?: string }>(rows: T[]) => [...rows].sort((a, b) => Number(b.kind === 'aggregate') - Number(a.kind === 'aggregate'))
export const freeGatewayModel = (row: ModelDirectoryEntry) => row.freeOnly || row.pricing === 'confirmed-free'
export const isSelectableGatewayModel = (row: ModelDirectoryEntry) =>
  row.configured && row.enabled && !row.gatewayHidden && modelProtocols.includes(row.protocol)

export const localGatewayModelId = (model: Pick<CatalogModel, 'id' | 'gatewayAlias'>, catalog?: ModelCatalog | null) =>
  catalog?.qualifiedModelIds?.[model.id] || model.gatewayAlias || catalog?.publishedModelIds?.[model.id] || model.id

export const directoryModelId = (row: ModelDirectoryEntry) => row.localModelId || row.gatewayAlias || row.gatewayModelId || row.id

export function directoryModelTitle(row: ModelDirectoryEntry): string {
  if (row.kind === 'aggregate') return row.gatewayAlias || row.name || row.id
  const candidate = row.candidates?.[0]
  const source = row.sourceKey?.trim() || row.sourceName?.trim() || candidate?.sourceId
  return row.qualifiedModelId || (source && candidate ? source + '/' + candidate.model : row.name || row.id)
}

export function configuredGatewayModels(catalog?: ModelCatalog | null, directory?: GatewayModelCatalog): ModelDirectoryEntry[] {
  const metadata = new Map((directory?.revision === catalog?.revision ? directory?.models || [] : [])
    .filter(row => row.configured).map(row => [row.id, row]))
  const sources = new Map(catalog?.sources?.map(source => [source.id, source]))
  return prioritizeGatewayModels((catalog?.models || []).filter(model => !model.gatewayHidden).map(model => {
    const detail = metadata.get(model.id)
    const candidates = model.candidates || []
    const source = !model.aggregate && candidates[0] ? sources.get(candidates[0].sourceId) : undefined
    return {
      ...detail,
      id: model.id,
      name: model.name,
      localModelId: localGatewayModelId(model, catalog),
      gatewayModelId: detail?.gatewayModelId || catalog?.publishedModelIds?.[model.id],
      gatewayAlias: model.gatewayAlias,
      qualifiedModelId: catalog?.qualifiedModelIds?.[model.id],
      sourceKey: source?.sourceKey || (source?.name ? undefined : detail?.sourceKey),
      sourceName: source?.name,
      kind: model.aggregate ? 'aggregate' : 'single',
      protocol: model.protocol,
      configured: true,
      enabled: model.enabled !== false,
      freeOnly: model.freeOnly === true,
      pricing: model.freeOnly ? 'free-only' : detail?.pricing || 'unknown',
      capabilities: detail?.capabilities || {},
      candidates,
    }
  }))
}
