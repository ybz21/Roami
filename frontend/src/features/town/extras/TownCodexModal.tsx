import { useEffect, useMemo, useState } from 'react'
import { useI18n } from '../../../i18n'
import {
  CheckIcon,
  CloseIcon,
  CloudIcon,
  CoinIcon,
  CpuIcon,
  LockIcon,
  ReadIcon,
  SearchIcon,
  SparkIcon,
  SunIcon,
  UnlockIcon,
} from '../../../icons'
import { CATEGORY_ORDER, FALLBACK_CATALOG, formatModelName, indexCatalog } from '../catalog'
import type { CatalogItem, TownState } from '../types'
import { useExtrasCopy } from './extras-copy'
import { CODEX_THEME_SETS, type TownThemeFilterId } from './theme-filters'

export interface OwnedModelStat {
  modelId: string
  count: number
  placedCount: number
  stashedCount: number
  maxTier: number
}

export interface CodexModelEntry {
  item: CatalogItem
  collected: boolean
  count: number
  placedCount: number
  stashedCount: number
  maxTier: number
}

export interface CodexCategoryProgress {
  category: string
  categoryZh: string
  collected: number
  total: number
  pct: number
  items: CodexModelEntry[]
}

export interface CodexThemeSetProgress {
  id: string
  filterId: TownThemeFilterId
  requiredModelIds: readonly string[]
  collectedModelIds: string[]
  missingModelIds: string[]
  collected: number
  total: number
  pct: number
  unlocked: boolean
}

export interface CodexProgressSummary {
  totalModels: number
  collectedModels: number
  completionPct: number
  tier2Models: number
  tier3Models: number
  categories: CodexCategoryProgress[]
  themeSets: CodexThemeSetProgress[]
  unlockedFilterIds: TownThemeFilterId[]
  ownedMap: Map<string, OwnedModelStat>
}

/**
 * Aggregates owned model counts and max achieved tier across both placed buildings
 * and stashed inventory items so stashing never loses codex collection progress.
 */
export function collectOwnedModelStats(
  state: Pick<TownState, 'placements' | 'inventory'>,
): Map<string, OwnedModelStat> {
  const map = new Map<string, OwnedModelStat>()

  for (const b of state.placements) {
    const existing = map.get(b.modelId)
    const tier = Math.max(1, b.tier || 1)
    if (existing) {
      existing.count += 1
      existing.placedCount += 1
      if (tier > existing.maxTier) existing.maxTier = tier
    } else {
      map.set(b.modelId, {
        modelId: b.modelId,
        count: 1,
        placedCount: 1,
        stashedCount: 0,
        maxTier: tier,
      })
    }
  }

  for (const s of state.inventory) {
    const existing = map.get(s.modelId)
    const tier = Math.max(1, s.tier || 1)
    if (existing) {
      existing.count += 1
      existing.stashedCount += 1
      if (tier > existing.maxTier) existing.maxTier = tier
    } else {
      map.set(s.modelId, {
        modelId: s.modelId,
        count: 1,
        placedCount: 0,
        stashedCount: 1,
        maxTier: tier,
      })
    }
  }

  return map
}

/**
 * Computes full 18-category / 209-model codex completion plus themed permanent filter unlocks.
 * Preserves hot-plugged catalog extension categories beyond CATEGORY_ORDER.
 */
export function computeCodexProgress(
  items: CatalogItem[],
  state: Pick<TownState, 'placements' | 'inventory'>,
): CodexProgressSummary {
  const ownedMap = collectOwnedModelStats(state)
  const byCategory = new Map<string, { categoryZh: string; items: CodexModelEntry[] }>()

  for (const cat of CATEGORY_ORDER) {
    byCategory.set(cat, { categoryZh: cat, items: [] })
  }

  let collectedModels = 0
  let tier2Models = 0
  let tier3Models = 0

  for (const item of items) {
    const stat = ownedMap.get(item.modelId)
    const collected = Boolean(stat && stat.count > 0)
    const maxTier = stat?.maxTier ?? 0
    if (collected) {
      collectedModels += 1
      if (maxTier >= 2) tier2Models += 1
      if (maxTier >= 3) tier3Models += 1
    }

    let bucket = byCategory.get(item.category)
    if (!bucket) {
      bucket = { categoryZh: item.categoryZh || item.category, items: [] }
      byCategory.set(item.category, bucket)
    } else if (item.categoryZh) {
      bucket.categoryZh = item.categoryZh
    }

    bucket.items.push({
      item,
      collected,
      count: stat?.count ?? 0,
      placedCount: stat?.placedCount ?? 0,
      stashedCount: stat?.stashedCount ?? 0,
      maxTier,
    })
  }

  const orderedCategoryKeys: string[] = [
    ...CATEGORY_ORDER,
    ...Array.from(byCategory.keys()).filter(
      (key) => !(CATEGORY_ORDER as readonly string[]).includes(key),
    ),
  ]

  const categories: CodexCategoryProgress[] = []
  for (const category of orderedCategoryKeys) {
    const bucket = byCategory.get(category)
    if (!bucket || bucket.items.length === 0) continue
    const catCollected = bucket.items.reduce((acc, entry) => acc + (entry.collected ? 1 : 0), 0)
    const total = bucket.items.length
    categories.push({
      category,
      categoryZh: bucket.categoryZh,
      collected: catCollected,
      total,
      pct: total > 0 ? Math.round((catCollected / total) * 100) : 0,
      items: bucket.items,
    })
  }

  const themeSets: CodexThemeSetProgress[] = CODEX_THEME_SETS.map((setDef) => {
    const collectedModelIds: string[] = []
    const missingModelIds: string[] = []
    for (const modelId of setDef.requiredModelIds) {
      if (ownedMap.has(modelId)) collectedModelIds.push(modelId)
      else missingModelIds.push(modelId)
    }
    const total = setDef.requiredModelIds.length
    const collected = collectedModelIds.length
    return {
      id: setDef.id,
      filterId: setDef.filterId,
      requiredModelIds: setDef.requiredModelIds,
      collectedModelIds,
      missingModelIds,
      collected,
      total,
      pct: total > 0 ? Math.round((collected / total) * 100) : 100,
      unlocked: total > 0 && missingModelIds.length === 0,
    }
  })

  const totalModels = items.length
  const completionPct = totalModels > 0 ? Math.round((collectedModels / totalModels) * 100) : 0
  const unlockedFilterIds = themeSets.filter((s) => s.unlocked).map((s) => s.filterId)

  return {
    totalModels,
    collectedModels,
    completionPct,
    tier2Models,
    tier3Models,
    categories,
    themeSets,
    unlockedFilterIds,
    ownedMap,
  }
}

export interface TownCodexModalProps {
  open: boolean
  items?: CatalogItem[]
  state: Pick<TownState, 'placements' | 'inventory' | 'cityLevel'>
  activeFilter?: TownThemeFilterId
  onSelectFilter?: (filterId: TownThemeFilterId) => void
  onSelectModel?: (item: CatalogItem) => void
  onClose: () => void
}

function FilterGlyph({ filterId }: { filterId: TownThemeFilterId }) {
  if (filterId === 'autumn') return <SparkIcon size={15} />
  if (filterId === 'rainy') return <CloudIcon size={15} />
  return <SunIcon size={15} />
}

export default function TownCodexModal({
  open,
  items = FALLBACK_CATALOG.items,
  state,
  activeFilter = 'clear',
  onSelectFilter,
  onSelectModel,
  onClose,
}: TownCodexModalProps) {
  const { t, locale } = useI18n()
  const copy = useExtrasCopy()
  const [selectedCategory, setSelectedCategory] = useState<string>('all')
  const [scope, setScope] = useState<'all' | 'collected' | 'uncollected'>('all')
  const [query, setQuery] = useState('')

  const catalogMap = useMemo(() => indexCatalog(items), [items])
  const progress = useMemo(() => computeCodexProgress(items, state), [items, state])

  useEffect(() => {
    if (!open) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [open, onClose])

  const visibleEntries = useMemo(() => {
    const q = query.trim().toLowerCase()
    const source =
      selectedCategory === 'all'
        ? progress.categories.flatMap((cat) => cat.items)
        : progress.categories.find((cat) => cat.category === selectedCategory)?.items ?? []

    return source.filter((entry) => {
      if (scope === 'collected' && !entry.collected) return false
      if (scope === 'uncollected' && entry.collected) return false
      if (!q) return true
      return (
        entry.item.nameZh.toLowerCase().includes(q)
        || entry.item.modelId.toLowerCase().includes(q)
        || entry.item.category.toLowerCase().includes(q)
        || entry.item.categoryZh.toLowerCase().includes(q)
      )
    })
  }, [progress.categories, query, scope, selectedCategory])

  if (!open) return null

  const categoryLabel = (cat: CodexCategoryProgress) => {
    const key = `town.cat.${cat.category}`
    const translated = t(key)
    return translated === key ? cat.categoryZh : translated
  }

  return (
    <div
      className="town-extras-overlay"
      role="dialog"
      aria-modal="true"
      aria-label={copy.codexHeading}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div className="town-extras-codex-modal">
        <header className="town-extras-modal-header">
          <div className="town-extras-modal-title-row">
            <ReadIcon size={16} />
            <h2>{copy.codexHeading}</h2>
            <span className="town-extras-pill accent">
              {copy.codexSummary(progress.collectedModels, progress.totalModels, progress.completionPct)}
            </span>
            {(progress.tier2Models > 0 || progress.tier3Models > 0) && (
              <span className="town-extras-meta">
                {copy.codexTierSummary(progress.tier2Models, progress.tier3Models)}
              </span>
            )}
          </div>
          <button
            type="button"
            className="town-extras-btn"
            aria-label={copy.codexClose}
            onClick={onClose}
          >
            <CloseIcon size={14} />
          </button>
        </header>

        <div className="town-extras-progress-track" aria-hidden="true">
          <div
            className="town-extras-progress-fill"
            style={{ width: `${progress.completionPct}%` }}
          />
        </div>

        <section className="town-extras-sets-section" aria-label={copy.codexSetsHeading}>
          <div className="town-extras-section-label">{copy.codexSetsHeading}</div>
          <div className="town-extras-sets-grid">
            {progress.themeSets.map((set) => {
              const isActive = activeFilter === set.filterId
              return (
                <article
                  key={set.id}
                  className={`town-extras-set-card${set.unlocked ? ' unlocked' : ''}${isActive ? ' active' : ''}`}
                  data-filter-id={set.filterId}
                >
                  <div className="town-extras-set-head">
                    <div className="town-extras-set-title">
                      <FilterGlyph filterId={set.filterId} />
                      <strong>{copy.filterNames[set.filterId]}</strong>
                      <span className="town-extras-meta">{copy.setNames[set.id] ?? set.id}</span>
                    </div>
                    <span className={`town-extras-pill${set.unlocked ? ' ok' : ''}`}>
                      {set.unlocked ? <UnlockIcon size={11} /> : <LockIcon size={11} />}
                      <span>{copy.codexSetProgress(set.collected, set.total)}</span>
                    </span>
                  </div>

                  <p className="town-extras-set-desc">{copy.filterDescriptions[set.filterId]}</p>

                  <div className="town-extras-set-models">
                    {set.requiredModelIds.map((modelId) => {
                      const item = catalogMap.get(modelId)
                      const owned = set.collectedModelIds.includes(modelId)
                      return (
                        <span
                          key={modelId}
                          className={`town-extras-model-chip${owned ? ' owned' : ''}`}
                        >
                          {owned && <CheckIcon size={11} />}
                          <span>{item ? formatModelName(item, locale) : modelId}</span>
                        </span>
                      )
                    })}
                  </div>

                  <div className="town-extras-set-foot">
                    <span className="town-extras-meta">
                      {set.unlocked
                        ? copy.codexFilterUnlocked
                        : copy.codexFilterLocked(set.missingModelIds.length)}
                    </span>
                    {onSelectFilter && (
                      <button
                        type="button"
                        className={`town-extras-btn${isActive ? ' active' : set.unlocked ? ' ok' : ''}`}
                        disabled={!set.unlocked}
                        aria-pressed={isActive}
                        onClick={() => onSelectFilter(set.filterId)}
                      >
                        <span>{isActive ? copy.codexFilterActive : copy.codexFilterApply}</span>
                      </button>
                    )}
                  </div>
                </article>
              )
            })}
          </div>
        </section>

        <div className="town-extras-codex-toolbar">
          <label className="town-extras-search-box">
            <SearchIcon size={14} />
            <input
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t('town.searchPlaceholder')}
              aria-label={t('town.searchPlaceholder')}
            />
          </label>

          <div className="town-extras-scope-group">
            {(['all', 'collected', 'uncollected'] as const).map((next) => (
              <button
                key={next}
                type="button"
                className={`town-extras-chip${scope === next ? ' active' : ''}`}
                aria-pressed={scope === next}
                onClick={() => setScope(next)}
              >
                {next === 'all'
                  ? copy.codexScopeAll
                  : next === 'collected'
                    ? copy.codexScopeCollected
                    : copy.codexScopeUncollected}
              </button>
            ))}
          </div>
        </div>

        <div className="town-extras-cat-strip" aria-label={copy.codexCategoriesLabel}>
          <button
            type="button"
            className={`town-extras-cat-pill${selectedCategory === 'all' ? ' active' : ''}`}
            onClick={() => setSelectedCategory('all')}
          >
            <span>{t('town.catAll')}</span>
            <span className="town-extras-cat-count">
              {progress.collectedModels}/{progress.totalModels}
            </span>
          </button>
          {progress.categories.map((cat) => (
            <button
              key={cat.category}
              type="button"
              className={`town-extras-cat-pill${selectedCategory === cat.category ? ' active' : ''}${cat.collected === cat.total ? ' complete' : ''}`}
              onClick={() => setSelectedCategory(cat.category)}
            >
              <span>{categoryLabel(cat)}</span>
              <span className="town-extras-cat-count">
                {cat.collected}/{cat.total}
              </span>
            </button>
          ))}
        </div>

        <div className="town-extras-codex-grid">
          {visibleEntries.length === 0 ? (
            <div className="town-extras-empty">{copy.codexNoMatches}</div>
          ) : (
            visibleEntries.map((entry) => {
              const { item, collected, count, maxTier } = entry
              const interactive = Boolean(onSelectModel)
              return (
                <button
                  key={item.modelId}
                  type="button"
                  className={`town-extras-codex-card${collected ? ' collected' : ' missing'}`}
                  disabled={!interactive}
                  onClick={() => onSelectModel?.(item)}
                >
                  <div className="town-extras-codex-card-head">
                    <span className="town-extras-codex-name">{formatModelName(item, locale)}</span>
                    <span className="town-extras-codex-badges">
                      {item.prod && <span className="town-extras-badge ok">{t('town.prodTag')}</span>}
                      {collected ? (
                        <span className="town-extras-badge accent">
                          <CheckIcon size={11} />
                          <span>{copy.codexCollectedBadge(count)}</span>
                        </span>
                      ) : (
                        <span className="town-extras-badge">
                          {t('town.unlockAt', { level: item.unlockLv })}
                        </span>
                      )}
                      {maxTier >= 2 && (
                        <span className="town-extras-badge warn">{copy.codexMaxTierBadge(maxTier)}</span>
                      )}
                    </span>
                  </div>
                  <div className="town-extras-codex-card-meta">
                    <span>{t('town.footprint', { w: item.w, h: item.h })}</span>
                    <span className="town-extras-cost-pair">
                      <span>
                        <CoinIcon size={12} />
                        {item.credits}
                      </span>
                      {item.compute > 0 && (
                        <span>
                          <CpuIcon size={12} />
                          {item.compute}
                        </span>
                      )}
                    </span>
                  </div>
                </button>
              )
            })
          )}
        </div>
      </div>
    </div>
  )
}
