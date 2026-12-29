import './extras.css'

export {
  default as TownCodexModal,
  collectOwnedModelStats,
  computeCodexProgress,
  type CodexCategoryProgress,
  type CodexModelEntry,
  type CodexProgressSummary,
  type CodexThemeSetProgress,
  type OwnedModelStat,
  type TownCodexModalProps,
} from './TownCodexModal'

export {
  default as TownBlueprintPanel,
  approveTownBlueprint,
  rejectTownBlueprint,
  formatBlueprintCountdown,
  fromBackendBlueprint,
  normalizeTimestampMs,
  type BlueprintCountdown,
  type TownBlueprintBudget,
  type TownBlueprintOp,
  type TownBlueprintOpKind,
  type TownBlueprintPanelProps,
  type TownBlueprintProposal,
} from './TownBlueprintPanel'

export {
  POSTCARD_FOOTER_HEIGHT,
  POSTCARD_MAX_CITY_NAME_LENGTH,
  POSTCARD_MAX_STAGE_HEIGHT,
  POSTCARD_MIN_STAGE_HEIGHT,
  POSTCARD_TARGET_WIDTH,
  buildPostcardFilename,
  buildPostcardFooterLines,
  buildSanitizedPostcardMetadata,
  exportTownPostcard,
  renderTownPostcardCanvas,
  sanitizePostcardCityName,
  type ExportTownPostcardOptions,
  type ExportTownPostcardResult,
  type PostcardFooterLines,
  type RenderTownPostcardOptions,
  type RenderedTownPostcard,
  type SanitizedPostcardMetadata,
  type TownPostcardInput,
} from './postcard-export'

export {
  CODEX_THEME_SETS,
  TOWN_THEME_FILTERS,
  TOWN_THEME_FILTER_LIST,
  applyThemeFilterToScene,
  getTownThemeFilter,
  getTownThemeFilterVariant,
  isTownThemeFilterId,
  type CodexThemeSetDefinition,
  type ThreeSceneFilterTarget,
  type TownThemeFilterAtmosphere,
  type TownThemeFilterConfig,
  type TownThemeFilterFog,
  type TownThemeFilterId,
  type TownThemeFilterLighting,
  type TownThemeFilterVariant,
} from './theme-filters'

export { getExtrasCopy, useExtrasCopy, type TownExtrasCopy } from './extras-copy'
