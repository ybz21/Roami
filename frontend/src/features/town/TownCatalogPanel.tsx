import { useEffect, useMemo, useRef, useState } from 'react'
import { useI18n } from '../../i18n'
import {
  BoxIcon,
  CityIcon,
  CoinIcon,
  CpuIcon,
  RoadIcon,
  SearchIcon,
  TrashIcon,
} from '../../icons'
import { CATEGORY_ORDER, filterCatalogItems, formatModelName, isItemUnlocked } from './catalog'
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
        <CityIcon size={18} />
      )}
    </span>
  )
}

export type SidebarTab = 'catalog' | 'inventory' | 'roads'

export interface TownCatalogPanelProps {
  tab: SidebarTab
  onTabChange: (tab: SidebarTab) => void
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
  const [query, setQuery] = useState('')
  const [category, setCategory] = useState<string>('all')
  const [scope, setScope] = useState<'all' | 'unlocked' | 'prod'>('all')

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
              filtered.map((item) => {
                const unlocked = isItemUnlocked(item, cityLevel)
                const selected = toolMode.kind === 'place' && toolMode.modelId === item.modelId
                return (
                  <button
                    key={item.modelId}
                    type="button"
                    className={`town-item-card${selected ? ' selected' : ''}${!unlocked ? ' locked' : ''}`}
                    disabled={!unlocked}
                    onClick={() => onSelectCatalogItem(item)}
                  >
                    <TownModelThumb modelId={item.modelId} />
                    <div className="town-item-body">
                      <div className="town-item-head">
                        <span className="town-item-name">{formatModelName(item, locale)}</span>
                        <span className="town-item-badges">
                          {item.prod && <span className="town-tag prod">{t('town.prodTag')}</span>}
                          {!unlocked && (
                            <span className="town-tag locked">{t('town.unlockAt', { level: item.unlockLv })}</span>
                          )}
                        </span>
                      </div>
                      <div className="town-item-meta">
                        <span>{t('town.footprint', { w: item.w, h: item.h })}</span>
                        <span className="town-item-cost">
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
                    </div>
                  </button>
                )
              })
            )}
          </div>
        </>
      )}

      {tab === 'inventory' && (
        <div className="town-scroll-list">
          {inventory.length === 0 ? (
            <div className="town-empty-note">{t('town.inventoryEmpty')}</div>
          ) : (
            inventory.map((stash) => {
              const item = catalogMap.get(stash.modelId)
              const selected = toolMode.kind === 'placeInventory' && toolMode.stashId === stash.id
              return (
                <button
                  key={stash.id}
                  type="button"
                  className={`town-item-card${selected ? ' selected' : ''}`}
                  disabled={previewMode}
                  onClick={() => onSelectInventoryItem(stash)}
                >
                  <TownModelThumb modelId={stash.modelId} />
                  <div className="town-item-body">
                    <div className="town-item-head">
                      <span className="town-item-name">
                        {stash.label || (item ? formatModelName(item, locale) : stash.modelId)}
                      </span>
                      <span className="town-tag">{t('town.inventoryTier', { tier: stash.tier })}</span>
                    </div>
                    <div className="town-item-meta">
                      <span>{t('town.inspectorInvested', { credits: stash.investedCredits })}</span>
                      <span className="town-tag prod">{t('town.inventoryPlace')}</span>
                    </div>
                  </div>
                </button>
              )
            })
          )}
        </div>
      )}

      {tab === 'roads' && (
        <div>
          <div className="town-road-grid">
            <button
              type="button"
              className={`town-btn${toolMode.kind === 'road' && toolMode.roadAction === 'asphalt' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('asphalt')}
            >
              <RoadIcon size={14} />
              <span>{t('town.roadPaint')}</span>
            </button>
            <button
              type="button"
              className={`town-btn${toolMode.kind === 'road' && toolMode.roadAction === 'dirt' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('dirt')}
            >
              <RoadIcon size={14} />
              <span>{t('town.roadDirt')}</span>
            </button>
            <button
              type="button"
              className={`town-btn${toolMode.kind === 'road' && toolMode.roadAction === 'bridge' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('bridge')}
            >
              <RoadIcon size={14} />
              <span>{t('town.roadBridge')}</span>
            </button>
            <button
              type="button"
              className={`town-btn danger${toolMode.kind === 'road' && toolMode.roadAction === 'erase' ? ' active' : ''}`}
              disabled={previewMode}
              onClick={() => onSelectRoadAction('erase')}
            >
              <TrashIcon size={14} />
              <span>{t('town.roadErase')}</span>
            </button>
          </div>
          <p className="town-road-hint">{t('town.roadHint')}</p>
        </div>
      )}
    </aside>
  )
}
