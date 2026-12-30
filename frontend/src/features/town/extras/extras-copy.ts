import { useI18n } from '../../../i18n'
import type { TownThemeFilterId } from './theme-filters'

export interface TownExtrasCopy {
  codexHeading: string
  codexClose: string
  codexSummary: (collected: number, total: number, pct: number) => string
  codexTierSummary: (tier2: number, tier3: number) => string
  codexSetsHeading: string
  codexSetProgress: (collected: number, total: number) => string
  codexFilterUnlocked: string
  codexFilterLocked: (missing: number) => string
  codexFilterApply: string
  codexFilterActive: string
  codexScopeAll: string
  codexScopeCollected: string
  codexScopeUncollected: string
  codexCollectedBadge: (count: number) => string
  codexUncollectedBadge: string
  codexMaxTierBadge: (tier: number) => string
  codexCategoriesLabel: string
  codexNoMatches: string
  filterNames: Record<TownThemeFilterId, string>
  filterDescriptions: Record<TownThemeFilterId, string>
  setNames: Record<string, string>
  blueprintHeading: string
  blueprintClose: string
  blueprintNoItems: string
  blueprintCount: (count: number) => string
  blueprintBudgetLabel: string
  blueprintExpiresIn: (formatted: string) => string
  blueprintExpired: string
  blueprintVersionDrift: (baseVersion: number, currentVersion: number) => string
  blueprintOpsHeading: (count: number) => string
  blueprintPreview: string
  blueprintPreviewing: string
  blueprintApprove: string
  blueprintReject: string
  blueprintApproving: string
  blueprintRejecting: string
  blueprintInsufficientBalance: string
  blueprintConflictError: string
  blueprintLockedError: string
  blueprintActionFailed: string
  blueprintOpLabels: Record<string, string>
  postcardLivabilityLabel: string
  postcardDefaultCityName: string
}

const ZH_COPY: TownExtrasCopy = {
  codexHeading: '208 模型图鉴',
  codexClose: '关闭图鉴',
  codexSummary: (collected, total, pct) => `已收集 ${collected} / ${total}（${pct}%）`,
  codexTierSummary: (tier2, tier3) => `二阶 ${tier2} · 三阶 ${tier3}`,
  codexSetsHeading: '永久外观滤镜套装',
  codexSetProgress: (collected, total) => `${collected} / ${total}`,
  codexFilterUnlocked: '已解锁',
  codexFilterLocked: (missing) => `还差 ${missing} 款`,
  codexFilterApply: '启用滤镜',
  codexFilterActive: '当前生效',
  codexScopeAll: '全部',
  codexScopeCollected: '已收集',
  codexScopeUncollected: '未收集',
  codexCollectedBadge: (count) => `已收集 (${count})`,
  codexUncollectedBadge: '未收集',
  codexMaxTierBadge: (tier) => `T${tier}`,
  codexCategoriesLabel: '18 行业分类进度',
  codexNoMatches: '当前筛选下没有匹配的模型',
  filterNames: {
    clear: '晴空',
    autumn: '金秋日落',
    rainy: '细雨星夜',
  },
  filterDescriptions: {
    clear: '5800K 清透日光与湖面通透雾效',
    autumn: '3400K 暖橙斜阳与金秋余晖雾效',
    rainy: '7800K 雨夜微光、湿润水洼反射与星空',
  },
  setNames: {
    set_lakeside_clear: '云湖起步套装',
    set_golden_autumn: '生态人文套装',
    set_rainy_starlight: '滨水科创夜城套装',
  },
  blueprintHeading: 'Agent 蓝图提案',
  blueprintClose: '关闭蓝图面板',
  blueprintNoItems: '暂无待审批的 Agent 蓝图提案。',
  blueprintCount: (count) => `${count} 份待审`,
  blueprintBudgetLabel: '预计预算',
  blueprintExpiresIn: (formatted) => `剩余 ${formatted}`,
  blueprintExpired: '已过期',
  blueprintVersionDrift: (baseVersion, currentVersion) =>
    `基于 v${baseVersion} 生成（当前 v${currentVersion}），批准时将重校验`,
  blueprintOpsHeading: (count) => `操作明细（${count} 项）`,
  blueprintPreview: '预览高亮',
  blueprintPreviewing: '取消预览',
  blueprintApprove: '批准执行',
  blueprintReject: '拒绝提案',
  blueprintApproving: '审批中…',
  blueprintRejecting: '拒绝中…',
  blueprintInsufficientBalance: '当前余额不足，暂不可批准',
  blueprintConflictError: '蓝图已过期、余额不足或地块状态已变化，请刷新后重试。',
  blueprintLockedError: '蓝图触及已锁定建筑或权限不足，已被安全拦截。',
  blueprintActionFailed: '蓝图操作失败，请稍后重试。',
  blueprintOpLabels: {
    buy: '新建',
    move: '无损搬迁',
    stash: '暂存收纳箱',
    place_inventory: '收纳箱重摆',
    road: '道路铺设',
    upgrade: '建筑升阶',
    demolish: '拆除',
  },
  postcardLivabilityLabel: '宜居度',
  postcardDefaultCityName: 'Roami City',
}

const EN_COPY: TownExtrasCopy = {
  codexHeading: '208 Model Codex',
  codexClose: 'Close Codex',
  codexSummary: (collected, total, pct) => `${collected} / ${total} collected (${pct}%)`,
  codexTierSummary: (tier2, tier3) => `Tier 2: ${tier2} · Tier 3: ${tier3}`,
  codexSetsHeading: 'Permanent Appearance Filter Sets',
  codexSetProgress: (collected, total) => `${collected} / ${total}`,
  codexFilterUnlocked: 'Unlocked',
  codexFilterLocked: (missing) => `${missing} more needed`,
  codexFilterApply: 'Apply Filter',
  codexFilterActive: 'Active',
  codexScopeAll: 'All',
  codexScopeCollected: 'Collected',
  codexScopeUncollected: 'Missing',
  codexCollectedBadge: (count) => `Owned x${count}`,
  codexUncollectedBadge: 'Uncollected',
  codexMaxTierBadge: (tier) => `T${tier}`,
  codexCategoriesLabel: '18 Category Progress',
  codexNoMatches: 'No models match this filter',
  filterNames: {
    clear: 'Clear Sky',
    autumn: 'Golden Autumn',
    rainy: 'Rainy Starlight',
  },
  filterDescriptions: {
    clear: '5800K crisp daylight with lakeside atmospheric depth',
    autumn: '3400K warm sunset angle with amber horizon haze',
    rainy: '7800K starry drizzle with wet-surface reflections',
  },
  setNames: {
    set_lakeside_clear: 'Lakeside Starter Set',
    set_golden_autumn: 'Eco Heritage Set',
    set_rainy_starlight: 'Waterfront Skyline Set',
  },
  blueprintHeading: 'Agent Blueprint Proposals',
  blueprintClose: 'Close Blueprint Panel',
  blueprintNoItems: 'No pending Agent blueprint proposals.',
  blueprintCount: (count) => `${count} pending`,
  blueprintBudgetLabel: 'Estimated Budget',
  blueprintExpiresIn: (formatted) => `${formatted} left`,
  blueprintExpired: 'Expired',
  blueprintVersionDrift: (baseVersion, currentVersion) =>
    `Built on v${baseVersion} (now v${currentVersion}); re-validated on approve`,
  blueprintOpsHeading: (count) => `Operations (${count})`,
  blueprintPreview: 'Preview',
  blueprintPreviewing: 'Hide Preview',
  blueprintApprove: 'Approve',
  blueprintReject: 'Reject',
  blueprintApproving: 'Approving...',
  blueprintRejecting: 'Rejecting...',
  blueprintInsufficientBalance: 'Insufficient credits or compute to approve',
  blueprintConflictError: 'Blueprint expired, balance changed, or tiles are occupied. Refresh and retry.',
  blueprintLockedError: 'Blocked: blueprint touches a locked building or lacks permission.',
  blueprintActionFailed: 'Blueprint action failed. Try again.',
  blueprintOpLabels: {
    buy: 'Build',
    move: 'Move',
    stash: 'Stash',
    place_inventory: 'Place Stash',
    road: 'Road',
    upgrade: 'Upgrade',
    demolish: 'Demolish',
  },
  postcardLivabilityLabel: 'Livability',
  postcardDefaultCityName: 'Roami City',
}

export function getExtrasCopy(locale: string): TownExtrasCopy {
  return locale.toLowerCase().startsWith('zh') ? ZH_COPY : EN_COPY
}

export function useExtrasCopy(): TownExtrasCopy {
  const { locale } = useI18n()
  return getExtrasCopy(locale)
}
