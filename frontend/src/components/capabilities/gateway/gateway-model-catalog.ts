import { useMemo } from 'react'
import { usePageEffect } from '../../../page-activity'
import { useAgentData } from '../../agent/workspace/useAgentData'
import { loadAgentData } from '../../agent/workspace/agent-data-cache'
import { MODEL_CATALOG_CHANGED, gatewayRequestModelId, modelProtocols, type ModelCatalog, type ModelDirectoryEntry } from '../models/model-hub-api'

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

export const directoryModelId = (row: ModelDirectoryEntry) => gatewayRequestModelId(row, row.gatewayModelId)

export function directoryModelTitle(row: ModelDirectoryEntry): string {
  if (row.kind === 'aggregate') return row.name || directoryModelId(row)
  const [candidate] = row.candidates || []
  if (row.candidates?.length !== 1) return row.gatewayAlias || row.name || directoryModelId(row)
  if (row.qualifiedModelId) return row.qualifiedModelId
  if (row.sourceKey && candidate) return row.sourceKey + '/' + candidate.model
  return directoryModelId(row)
}

const publicationPath = (id?: string) => id?.match(/^roami\.gateway\/[^/]+\/[^/]+\/[^/]+\/(.+)$/)?.[1]
const publishedSourceKey = (id?: string) => publicationPath(id)?.match(/^source\/([^/]+)\//)?.[1]
const claudeGatewayPrefix = /^roami-claude\//

export function useGatewaySessionModelTitle(model: string | undefined, active: boolean): string | undefined {
  const unwrapped = model?.replace(claudeGatewayPrefix, '')
  const id = unwrapped?.replace(/\[1m\]$/i, '')
  const gatewayPath = publicationPath(id)
  const followsDefault = id === 'roami-default' || gatewayPath === 'default'
  const gateway = !!gatewayPath || followsDefault || unwrapped !== model
  const { value: catalog, refresh } = useAgentData<ModelCatalog>(gateway ? '/agent/model-gateway/catalog' : null, 30_000, 0, 'GET', active)
  usePageEffect(() => {
    if (!gateway || !active) return
    window.addEventListener(MODEL_CATALOG_CHANGED, refresh)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, refresh)
  }, [gateway, active, refresh])

  return useMemo(() => {
    if (!gateway || !id || !unwrapped) return model
    const route = followsDefault ? catalog?.defaultModel : catalog?.models?.find(row =>
      [row.id, row.gatewayAlias, catalog.publishedModelIds?.[row.id], catalog.qualifiedModelIds?.[row.id], ...(row.aliases || [])].includes(id),
    )?.id
    const row = route && configuredGatewayModels(catalog).find(entry => entry.id === route)
    const shortName = gatewayPath?.startsWith('source/') ? gatewayPath.slice('source/'.length) : gatewayPath?.split('/')[1]
    return (row ? directoryModelTitle(row) : shortName || (followsDefault ? 'roami-default' : id)) + unwrapped.slice(id.length)
  }, [catalog, followsDefault, gateway, gatewayPath, id, model, unwrapped])
}

export function configuredGatewayModels(catalog?: ModelCatalog | null, directory?: GatewayModelCatalog): ModelDirectoryEntry[] {
  const metadata = new Map((directory?.revision === catalog?.revision ? directory?.models || [] : [])
    .filter(row => row.configured).map(row => [row.id, row]))
  const sources = new Map(catalog?.sources?.map(source => [source.id, source]))
  return prioritizeGatewayModels((catalog?.models || []).filter(model => !model.gatewayHidden).map(model => {
    const detail = metadata.get(model.id)
    const candidates = model.candidates || []
    const source = !model.aggregate && candidates[0] ? sources.get(candidates[0].sourceId) : undefined
    const publishedID = detail?.gatewayModelId || catalog?.publishedModelIds?.[model.id]
    return {
      ...detail,
      id: model.id,
      name: model.name,
      gatewayModelId: publishedID,
      gatewayAlias: model.gatewayAlias,
      qualifiedModelId: catalog?.qualifiedModelIds?.[model.id],
      sourceKey: detail?.sourceKey || source?.sourceKey || publishedSourceKey(publishedID),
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
