import { useCallback, useMemo } from 'react'
import { agentName } from '../../agent-kind'
import { usePageEffect } from '../../page-activity'
import { useAgentData } from '../agent/workspace/useAgentData'
import {
  configuredGatewayModels,
  directoryModelId,
  directoryModelTitle,
  isSelectableGatewayModel,
  prioritizeGatewayModels,
  type GatewayModelCatalog,
} from '../capabilities/gateway/gateway-model-catalog'
import {
  MODEL_CATALOG_CHANGED,
  modelProtocols,
  type ModelCatalog,
  type ModelDirectoryEntry,
} from '../capabilities/models/model-hub-api'
import { shortModelName } from './swarm-chat-model'
import { SWARM_V2_EXECUTORS, type SwarmV2Executor } from './swarm-v2-api'

export type SwarmV2ExecutorMeta = {
  id: SwarmV2Executor
  label: string
  short: string
  protocols: readonly string[]
}

const EXECUTOR_PROTOCOLS: Record<string, readonly string[]> = {
  claude: ['anthropic-messages'],
  codex: ['openai-responses'],
  mcode: ['anthropic-messages', 'openai-completions', 'openai-responses'],
  opencode: modelProtocols,
  pi: modelProtocols,
  antigravity: modelProtocols,
  native: modelProtocols,
}

export function executorFullLabel(kind: string): string {
  switch (kind) {
    case 'claude': return 'Claude Code'
    case 'codex': return 'Codex'
    case 'mcode': return 'MiniMax Code'
    case 'opencode': return 'OpenCode'
    case 'pi': return 'Pi'
    case 'antigravity': return 'Antigravity'
    case 'native': return 'Roami Native'
    default: return agentName(kind)
  }
}

export function executorShortLabel(kind: string): string {
  switch (kind) {
    case 'claude': return 'Claude'
    case 'codex': return 'Codex'
    case 'mcode': return 'MiniMax Code'
    case 'opencode': return 'OpenCode'
    case 'pi': return 'Pi'
    case 'antigravity': return 'Antigravity'
    case 'native': return 'Native'
    default: return agentName(kind)
  }
}

export function getSwarmV2Executors(): SwarmV2ExecutorMeta[] {
  return SWARM_V2_EXECUTORS.map(id => ({
    id,
    label: executorFullLabel(id),
    short: executorShortLabel(id),
    protocols: EXECUTOR_PROTOCOLS[id] || modelProtocols,
  }))
}

export function filterGatewayModelsForExecutor(
  models: ModelDirectoryEntry[],
  executor: SwarmV2Executor,
): ModelDirectoryEntry[] {
  const allowed = EXECUTOR_PROTOCOLS[executor] || modelProtocols
  return models.filter(entry => {
    if (!entry.protocol) return true
    return allowed.includes(entry.protocol)
  })
}

export function buildModelTitleLookup(
  catalog?: ModelCatalog | null,
  models: ModelDirectoryEntry[] = [],
): Map<string, string> {
  const map = new Map<string, string>()

  const register = (key: string | undefined, title: string) => {
    const cleanKey = key?.trim()
    const cleanTitle = title.trim()
    if (!cleanKey || !cleanTitle) return
    if (!map.has(cleanKey)) map.set(cleanKey, cleanTitle)
  }

  for (const entry of models) {
    const title = directoryModelTitle(entry) || entry.name || ''
    const display = shortModelName(title) || title
    if (!display) continue
    register(entry.id, display)
    register(entry.gatewayModelId, display)
    register(entry.gatewayAlias, display)
    register(entry.qualifiedModelId, display)
    register(directoryModelId(entry), display)
  }

  if (catalog) {
    for (const model of catalog.models || []) {
      const display = shortModelName(model.gatewayAlias || model.name) || model.name || ''
      if (!display) continue
      register(model.id, display)
      register(model.gatewayAlias, display)
      register(catalog.publishedModelIds?.[model.id], display)
      register(catalog.qualifiedModelIds?.[model.id], display)
      for (const alias of model.aliases || []) register(alias, display)
    }
    for (const [id, name] of Object.entries(catalog.publishedModelNames || {})) {
      if (name) register(id, shortModelName(name) || name)
    }
  }

  return map
}

export function resolveFriendlyModelName(
  rawModel: string | undefined | null,
  lookup: Map<string, string>,
): string {
  if (!rawModel) return ''
  const trimmed = rawModel.trim()
  if (!trimmed) return ''
  const direct = lookup.get(trimmed)
  if (direct) return direct
  const unwrapped = trimmed.replace(/^roami-claude\//, '').replace(/\[1m\]$/i, '')
  const mapped = lookup.get(unwrapped)
  if (mapped) return mapped
  // shortModelName strips 36-char UUIDs & raw hex IDs so they never leak into UI.
  return shortModelName(unwrapped)
}

export function formatMemberRuntimeLabel(
  executor: string,
  rawModel: string | undefined | null,
  lookup: Map<string, string>,
): string {
  const exec = executorShortLabel(executor)
  const model = resolveFriendlyModelName(rawModel, lookup)
  return model ? `${exec} · ${model}` : exec
}

export function formatPendingSwitchTarget(
  pendingExecutor: string | undefined,
  pendingModel: string | undefined,
  fallbackExecutor: string,
  lookup: Map<string, string>,
): string {
  const execLabel = pendingExecutor ? executorFullLabel(pendingExecutor) : executorFullLabel(fallbackExecutor)
  const modelLabel = resolveFriendlyModelName(pendingModel, lookup)
  if (pendingExecutor && modelLabel) return `${execLabel} · ${modelLabel}`
  if (pendingExecutor) return execLabel
  if (modelLabel) return modelLabel
  return execLabel
}

export type SwarmV2GatewayCatalogState = {
  models: ModelDirectoryEntry[]
  loading: boolean
  failed: boolean
  titleLookup: Map<string, string>
  resolveModelName: (rawModel?: string | null) => string
  modelsForExecutor: (executor: SwarmV2Executor) => { value: string; label: string; entry: ModelDirectoryEntry }[]
}

export function useSwarmV2GatewayCatalog(active = true): SwarmV2GatewayCatalogState {
  const catalog = useAgentData<ModelCatalog>(active ? '/agent/model-gateway/catalog' : null, 30_000, 0, 'GET', active)
  const hasCatalog = Boolean(catalog.value && Array.isArray(catalog.value.sources))
  const revision = hasCatalog ? catalog.value!.revision : undefined
  const directoryPath = !active || (catalog.loading && !hasCatalog)
    ? null
    : revision
      ? '/agent/model-gateway/models?revision=' + encodeURIComponent(revision)
      : '/agent/model-gateway/models'
  const directory = useAgentData<GatewayModelCatalog>(directoryPath, 30_000, 0, 'GET', active)
  const refreshCatalog = catalog.refresh
  const refreshDirectory = directory.refresh

  usePageEffect(() => {
    if (!active) return
    const onChanged = () => {
      refreshCatalog()
      if (!revision) refreshDirectory()
    }
    window.addEventListener(MODEL_CATALOG_CHANGED, onChanged)
    return () => window.removeEventListener(MODEL_CATALOG_CHANGED, onChanged)
  }, [active, revision, refreshCatalog, refreshDirectory])

  const matchedDirectory = revision && directory.value?.revision === revision ? directory.value : undefined

  const models = useMemo(() => {
    if (hasCatalog) {
      return prioritizeGatewayModels(
        configuredGatewayModels(catalog.value, matchedDirectory).filter(isSelectableGatewayModel),
      )
    }
    return prioritizeGatewayModels(
      (directory.value?.models || []).filter(model =>
        model.configured
        && model.enabled
        && !model.gatewayHidden
        && (!model.protocol || modelProtocols.includes(model.protocol)),
      ),
    )
  }, [hasCatalog, catalog.value, matchedDirectory, directory.value])

  const titleLookup = useMemo(
    () => buildModelTitleLookup(catalog.value, models),
    [catalog.value, models],
  )

  const resolveModelName = useCallback(
    (rawModel?: string | null) => resolveFriendlyModelName(rawModel, titleLookup),
    [titleLookup],
  )

  const modelsForExecutor = useCallback(
    (executor: SwarmV2Executor) => {
      const filtered = filterGatewayModelsForExecutor(models, executor)
      const items: { value: string; label: string; entry: ModelDirectoryEntry }[] = []
      const seen = new Set<string>()
      for (const entry of filtered) {
        const value = directoryModelId(entry) || entry.id
        if (!value || seen.has(value)) continue
        seen.add(value)
        const title = directoryModelTitle(entry) || entry.name || value
        items.push({ value, label: shortModelName(title) || title, entry })
      }
      return items
    },
    [models],
  )

  return useMemo(() => ({
    models,
    loading: (catalog.loading || directory.loading) && !models.length,
    failed: (catalog.failed || directory.failed) && !models.length,
    titleLookup,
    resolveModelName,
    modelsForExecutor,
  }), [models, catalog.loading, directory.loading, catalog.failed, directory.failed, titleLookup, resolveModelName, modelsForExecutor])
}
