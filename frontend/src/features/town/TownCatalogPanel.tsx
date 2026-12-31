import { useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  BoxIcon,
  CityIcon,
  CoinIcon,
  RoadIcon,
  SearchIcon,
  TrashIcon,
} from '../../icons'
import { CATEGORY_ORDER, filterCatalogItems, formatModelName, isItemUnlocked, isPropModel } from './catalog'
import { getCachedModelThumbnail, subscribeModelThumbnail } from './model-thumbnails'
import type { CatalogItem, RoadKind, StashedBuilding, TownToolMode } from './types'

function TownModelThumb({ modelId }: { modelId: string }) {
  const hostRef = useRef<HTMLSpanElement | null>(null)
  const [src, setSrc] = useState<string | null>(() => getCachedModelThumbnail(modelId))

  useEffect(() => {
    const cached = getCachedModelThumbnail(modelId)
    if (cached) {
      setSrc(cached)
      return
    }
    setSrc(null)

    let unsub: (() => void) | null = null
    const start = () => {
      if (unsub) return
      unsub = subscribeModelThumbnail(modelId, (url) => {
        if (url) setSrc(url)
      })
    }

    const el = hostRef.current
    if (typeof IntersectionObserver === 'undefined' || !el) {
      start()
      return () => {
        unsub?.()
      }
    }

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          start()
          observer.disconnect()
        }
      },
      { rootMargin: '120px' },
    )
    observer.observe(el)
    return () => {
      observer.disconnect()
      unsub?.()
    }
  }, [modelId])

  return (
    <span ref={hostRef} className="town-item-thumb" aria-hidden="true">
      {src ? (
        <img src={src} alt="" className="town-item-thumb-img" />
      ) : (
        <CityIcon size={24} />
      )}
    </span>
  )
}

export type SidebarTab = 'catalog' | 'inventory' | 'roads'
export type CatalogScope = 'all' | 'unlocked' | 'prod'

export interface TownCatalogPanelProps {
  tab: SidebarTab
  onTabChange: (tab: SidebarTab) => void
  category?: string
  onCategoryChange?: (category: string) => void
  scope?: CatalogScope
  onScopeChange?: (scope: CatalogScope) => void
  query?: string
  onQueryChange?: (query: string) => void
  items: CatalogItem[]
  catalogMap: Map<string, CatalogItem>
  inventory: StashedBuilding[]
  cityLevel: number
  toolMode: TownToolMode
  previewMode: boolean
  onSelectCatalogItem: (item: CatalogItem) => void
  onSelectInventoryItem: (stash: StashedBuilding) => void
  onSelectRoadAction: (action: RoadKind | 'erase') => void
}

export default function TownCatalogPanel({
  tab,
  onTabChange,
  category: controlledCategory,
  onCategoryChange,
  scope: controlledScope,
  onScopeChange,
  query: controlledQuery,
  onQueryChange,
  items,
  catalogMap,
  inventory,
  cityLevel,
  toolMode,
  previewMode,
  onSelectCatalogItem,
  onSelectInventoryItem,
  onSelectRoadAction,
}: TownCatalogPanelProps) {
  const { t, locale } = useI18n()
  const [internalQuery, setInternalQuery] = useState('')
  const [internalCategory, setInternalCategory] = useState<string>('all')
  const [internalScope, setInternalScope] = useState<CatalogScope>('all')

  const query = controlledQuery ?? internalQuery
  const setQuery = onQueryChange ?? setInternalQuery
  const category = controlledCategory ?? internalCategory
  const setCategory = onCategoryChange ?? setInternalCategory
  const scope = controlledScope ?? internalScope
  const setScope = onScopeChange ?? setInternalScope

  const filtered = useMemo(
    () => filterCatalogItems(items, { category, query, scope, cityLevel }),
    [items, category, query, scope, cityLevel],
  )

  return (
    <aside className="town-sidebar" aria-label={t('town.title')}>
      <div className="town-sidebar-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'catalog'}
          className={`town-sidebar-tab${tab === 'catalog' ? ' active' : ''}`}
          onClick={() => onTabChange('catalog')}
        >
          <CityIcon size={14} />
          <span>{t('town.tabCatalog', { count: items.length })}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'inventory'}
          className={`town-sidebar-tab${tab === 'inventory' ? ' active' : ''}`}
          onClick={() => onTabChange('inventory')}
        >
          <BoxIcon size={14} />
          <span>{t('town.tabInventory', { count: inventory.length })}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === 'roads'}
          className={`town-sidebar-tab${tab === 'roads' ? ' active' : ''}`}
          onClick={() => onTabChange('roads')}
        >
          <RoadIcon size={14} />
          <span>{t('town.tabRoads')}</span>
        </button>
      </div>

      {tab === 'catalog' && (
        <>
          <div className="town-catalog-controls">
            <label className="town-search-box">
              <SearchIcon size={14} />
              <input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={t('town.searchPlaceholder')}
                aria-label={t('town.searchPlaceholder')}
              />
            </label>

            <div className="town-scope-row">
              <div className="town-scope-pills">
                {(['all', 'unlocked', 'prod'] as const).map((next) => (
                  <button
                    key={next}
                    type="button"
                    className={`town-chip-btn${scope === next ? ' active' : ''}`}
                    onClick={() => setScope(next)}
                  >
                    {next === 'all'
                      ? t('town.filterAll')
                      : next === 'unlocked'
                        ? t('town.filterUnlocked')
                        : t('town.filterProd')}
                  </button>
                ))}
              </div>
              <select
                className="town-cat-select"
                value={category}
                aria-label={t('town.catAll')}
                onChange={(e) => setCategory(e.target.value)}
              >
                <option value="all">{t('town.catAll')}</option>
                {CATEGORY_ORDER.map((cat) => (
                  <option key={cat} value={cat}>
                    {t(`town.cat.${cat}`)}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="town-scroll-list">
            {filtered.length === 0 ? (
              <div className="town-empty-note">{t('town.noMatches')}</div>
            ) : (
              <div className="town-catalog-grid">
                {filtered.map((item) => {
                  const unlocked = isItemUnlocked(item, cityLevel)
                  const selected = toolMode.kind === 'place' && toolMode.modelId === item.modelId
                  const displayName = formatModelName(item, locale)
                  const footprintLabel = item.footprint || `${item.w}x${item.h}`
                  return (
                    <button
                      key={item.modelId}
                      type="button"
                      className={`town-item-card${selected ? ' selected' : ''}${!unlocked ? ' locked' : ''}`}
                      disabled={!unlocked}
                      title={unlocked ? displayName : `${displayName} · ${t('town.unlockAt', { level: item.unlockLv })}`}
                      onClick={() => onSelectCatalogItem(item)}
                    >
                      <div className="town-item-stage">
                        {item.prod && (
                          <span className="town-card-corner town-card-corner-tl town-tag prod">
                            {t('town.prodTag')}
                          </span>
                        )}
                        {!item.prod && isPropModel(item.modelId) && (
                          <span className="town-card-corner town-card-corner-tl town-tag prop">
                            {t('town.propTag')}
                          </span>
                        )}
                        {!unlocked ? (
                          <span
                            className="town-card-corner town-card-corner-tr town-tag locked"
                            title={t('town.unlockAt', { level: item.unlockLv })}
                          >
                            {t('town.levelBadge', { level: item.unlockLv })}
                          </span>
                        ) : (
                          <span
                            className="town-card-corner town-card-corner-tr town-tag footprint"
                            title={t('town.footprint', { w: item.w, h: item.h })}
                          >
                            {footprintLabel}
                          </span>
                        )}
                        <TownModelThumb modelId={item.modelId} />
                      </div>

                      <div className="town-item-info">
                        <span className="town-item-name">{displayName}</span>
                        <span className="town-item-cost-pill">
                          <span className="town-item-cost-credits">
                            <CoinIcon size={12} />
                            <span>{item.credits}</span>
                          </span>
                        </span>
                      </div>
                    </button>
                  )
                })}
              </div>
            )}
          </div>
        </>
      )}

      {tab === 'inventory' && (
        <div className="town-scroll-list">
          {inventory.length === 0 ? (
            <div className="town-empty-note">{t('town.inventoryEmpty')}</div>
          ) : (
            <div className="town-catalog-grid">
              {inventory.map((stash) => {
                const item = catalogMap.get(stash.modelId)
                const selected = toolMode.kind === 'placeInventory' && toolMode.stashId === stash.id
                const displayName = stash.label || (item ? formatModelName(item, locale) : stash.modelId)
                return (
                  <button
                    key={stash.id}
                    type="button"
                    className={`town-item-card${selected ? ' selected' : ''}`}
                    disabled={previewMode}
                    title={displayName}
                    onClick={() => onSelectInventoryItem(stash)}
                  >
                    <div className="town-item-stage">
                      <span className="town-card-corner town-card-corner-tl town-tag">
                        {t('town.inventoryTier', { tier: stash.tier })}
                      </span>
                      {item && (
                        <span
                          className="town-card-corner town-card-corner-tr town-tag footprint"
                          title={t('town.footprint', { w: item.w, h: item.h })}
                        >
                          {item.footprint || `${item.w}x${item.h}`}
                        </span>
                      )}
                      <TownModelThumb modelId={stash.modelId} />
                    </div>

                    <div className="town-item-info">
                      <span className="town-item-name">{displayName}</span>
                      <span className="town-item-cost-pill inventory">
                        <span className="town-tag prod">{t('town.inventoryPlace')}</span>
                      </span>
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </div>
      )}

      {tab === 'roads' && (
        <div className="town-roads-panel">
          <div className="town-road-grid">
            <button
              type="button"
              className={`town-road-card${toolMode.kind === 'road' && toolMode.roadAction === 'asphalt' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('asphalt')}
            >
              <span className="town-road-card-icon" aria-hidden="true">
                <RoadIcon size={20} />
              </span>
              <span>{t('town.roadPaint')}</span>
            </button>
            <button
              type="button"
              className={`town-road-card${toolMode.kind === 'road' && toolMode.roadAction === 'dirt' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('dirt')}
            >
              <span className="town-road-card-icon" aria-hidden="true">
                <RoadIcon size={20} />
              </span>
              <span>{t('town.roadDirt')}</span>
            </button>
            <button
              type="button"
              className={`town-road-card${toolMode.kind === 'road' && toolMode.roadAction === 'bridge' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('bridge')}
            >
              <span className="town-road-card-icon" aria-hidden="true">
                <RoadIcon size={20} />
              </span>
              <span>{t('town.roadBridge')}</span>
            </button>
            <button
              type="button"
              className={`town-road-card danger${toolMode.kind === 'road' && toolMode.roadAction === 'erase' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('erase')}
            >
              <span className="town-road-card-icon" aria-hidden="true">
                <TrashIcon size={20} />
              </span>
              <span>{t('town.roadErase')}</span>
            </button>
          </div>
          <p className="town-road-hint">{t('town.roadHint')}</p>
        </div>
      )}
    </aside>
  )
}
