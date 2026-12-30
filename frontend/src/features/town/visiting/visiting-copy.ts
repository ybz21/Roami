import { useI18n } from '../../../i18n'
import type { CityDeltaOpKind, VisitingHostStatus, VisitingMode, VisitConnectionState, VisitReactKind } from './protocol'

export interface TownVisitingCopy {
  // Visiting settings
  settingsHeading: string
  settingsClose: string
  settingsLoading: string
  settingsSave: string
  settingsSaving: string
  settingsSaved: string
  settingsSaveFailed: string
  settingsLoadFailed: string
  settingsCancel: string
  settingsDisconnect: string
  settingsPrivacyNote: string
  modeSectionLabel: string
  modeLabels: Record<VisitingMode, string>
  modeDescs: Record<VisitingMode, string>
  hostStatusLabels: Record<VisitingHostStatus, string>
  onlineVisitors: (current: number, max: number) => string
  cityIdLabel: string
  cityNameLabel: string
  cityNameInputHint: string
  handleLabel: string
  handleInputHint: string
  relayUrlLabel: string
  relayUrlInputHint: string
  maxVisitorsLabel: string
  inviteCodeLabel: string
  inviteCodeInputHint: string
  generateInvite: string
  copyInvite: string
  copyVisitLink: string
  copied: string
  copyFailed: string

  // City Plaza
  plazaHeading: string
  plazaClose: string
  plazaRefresh: string
  plazaSearchHint: string
  plazaDirectHeading: string
  plazaDirectCityIdHint: string
  plazaDirectInviteHint: string
  plazaDirectEnter: string
  plazaListHeading: string
  plazaOnlineCount: (count: number) => string
  plazaLoading: string
  plazaLoadFailed: string
  plazaRetry: string
  plazaNoCities: string
  plazaNoMatch: string
  plazaVisitAction: string
  plazaLivability: (pct: number) => string
  plazaVisitorsBadge: (count: number, max?: number) => string
  plazaBuildingsBadge: (count: number) => string
  plazaDistrictsBadge: (count: number) => string

  // TownVisitView (Read-only 3D visiting)
  visitBack: string
  visitReadonlyBadge: string
  visitConnStates: Record<VisitConnectionState, string>
  visitReconnectingAttempt: (attempt: number) => string
  visitVisitorsCount: (count: number) => string
  visitMinimapToggle: string
  visitPostcardAction: string
  visitPostcardDone: string
  visitPostcardFailed: string
  visitReactLabels: Record<VisitReactKind, string>
  visitReactSent: (label: string) => string
  visitReactCooldown: string
  visitReactBurst: (label: string) => string
  visitDeltaOpSummary: (op: CityDeltaOpKind, name?: string) => string
  visitDeltaFlyTo: string
  visitInspectHeading: string
  visitInspectTier: (tier: number) => string
  visitInspectFootprint: (w: number, h: number) => string
  visitInspectReadonlyHint: string
  visitInspectClose: string
  visitConnectingTitle: string
  visitErrorInvite: string
  visitErrorOffline: string
  visitErrorFull: string
  visitErrorGeneric: string
  visitReconnectAction: string
  visitWebglError: string
  visitWebglLost: string
  visitDesktopOnlyTitle: string
  visitDesktopOnlyDesc: string
  visitLiveActivityHeading: string
}

const ZH_COPY: TownVisitingCopy = {
  settingsHeading: '开放观光设置',
  settingsClose: '关闭开放观光设置',
  settingsLoading: '正在读取观光配置…',
  settingsSave: '保存设置',
  settingsSaving: '保存中…',
  settingsSaved: '观光设置已更新',
  settingsSaveFailed: '保存观光设置失败，请稍后重试',
  settingsLoadFailed: '无法读取本机观光配置',
  settingsCancel: '取消',
  settingsDisconnect: '立即下线',
  settingsPrivacyNote: '仅通过出站隧道广播脱敏几何结构，绝不暴露项目名、会话 ID、Commit 或账本。',
  modeSectionLabel: '访问权限（三档开关）',
  modeLabels: {
    off: '关闭（默认）',
    invite: '仅凭邀请码',
    public: '公开城市广场',
  },
  modeDescs: {
    off: '不建立出站隧道，完全离线私有',
    invite: '不在广场展示，仅持有邀请码可只读漫游',
    public: '展示于在线城市广场，允许访客实时围观',
  },
  hostStatusLabels: {
    offline: '离线',
    connecting: '连接中',
    online: '在线开放中',
    error: '连接异常',
  },
  onlineVisitors: (current, max) => `在线访客 ${current} / ${max}`,
  cityIdLabel: '城市 ID',
  cityNameLabel: '公开城市名',
  cityNameInputHint: '输入公开展示的城市名称',
  handleLabel: '公开昵称',
  handleInputHint: '输入不含敏感信息的昵称',
  relayUrlLabel: '中继网关地址',
  relayUrlInputHint: '留空使用当前网关，或填写 wss://relay.example.com',
  maxVisitorsLabel: '最大同时访客数',
  inviteCodeLabel: '观光邀请码',
  inviteCodeInputHint: '输入或一键生成邀请码',
  generateInvite: '随机生成',
  copyInvite: '复制邀请码',
  copyVisitLink: '复制观光链接',
  copied: '已复制',
  copyFailed: '复制失败',

  plazaHeading: '在线城市广场',
  plazaClose: '关闭城市广场',
  plazaRefresh: '刷新列表',
  plazaSearchHint: '按城市名、昵称或 ID 筛选',
  plazaDirectHeading: '直连观光',
  plazaDirectCityIdHint: '输入城市 ID',
  plazaDirectInviteHint: '邀请码（可选）',
  plazaDirectEnter: '进入观光',
  plazaListHeading: '公开在线城市',
  plazaOnlineCount: (count) => `${count} 座在线`,
  plazaLoading: '正在加载在线城市…',
  plazaLoadFailed: '无法连接城市广场名录',
  plazaRetry: '重试',
  plazaNoCities: '当前没有公开在线的城市，可直接输入城市 ID 观光。',
  plazaNoMatch: '没有符合筛选条件的在线城市。',
  plazaVisitAction: '观光',
  plazaLivability: (pct) => `宜居 ${pct}%`,
  plazaVisitorsBadge: (count, max) => (max ? `${count}/${max} 访客` : `${count} 访客`),
  plazaBuildingsBadge: (count) => `${count} 栋建筑`,
  plazaDistrictsBadge: (count) => `${count} 片区`,

  visitBack: '返回我的城市',
  visitReadonlyBadge: '只读观光',
  visitConnStates: {
    idle: '未连接',
    connecting: '连接中',
    connected: '实时同步中',
    reconnecting: '断线重连中',
    closed: '已断开',
    error: '连接中断',
  },
  visitReconnectingAttempt: (attempt) => `正在重连（第 ${attempt} 次）…`,
  visitVisitorsCount: (count) => `${count} 人正在观光`,
  visitMinimapToggle: '战略大地图',
  visitPostcardAction: '拍明信片',
  visitPostcardDone: '已保存脱敏明信片 PNG',
  visitPostcardFailed: '明信片导出失败',
  visitReactLabels: {
    applause: '赞叹',
    sparkle: '惊艳',
    heart: '喜欢',
    firework: '礼花',
  },
  visitReactSent: (label) => `已向城主发送「${label}」`,
  visitReactCooldown: '表态冷却中，请稍候',
  visitReactBurst: (label) => `访客送出「${label}」`,
  visitDeltaOpSummary: (op, name) => {
    switch (op) {
      case 'place':
        return name ? `城主新建了 ${name}` : '城主落子了一栋新建筑'
      case 'move':
        return name ? `城主调整了 ${name} 的位置` : '城主搬迁了一栋建筑'
      case 'upgrade':
        return name ? `城主升级了 ${name}` : '城主升阶了一栋建筑'
      case 'remove':
        return '城主收纳或移除了建筑'
      case 'road':
        return '城主更新了道路网络'
      case 'unlock_district':
        return name ? `城主开拓了新片区 ${name}` : '城主开拓了一块新片区'
      default:
        return '城市状态已实时更新'
    }
  },
  visitDeltaFlyTo: '飞往查看',
  visitInspectHeading: '建筑概览（只读）',
  visitInspectTier: (tier) => `T${tier} 阶`,
  visitInspectFootprint: (w, h) => `${w}x${h} 格`,
  visitInspectReadonlyHint: '观光模式仅展示公开几何信息',
  visitInspectClose: '关闭建筑概览',
  visitConnectingTitle: '正在接入城市只读隧道…',
  visitErrorInvite: '邀请码无效或已变更，无法进入该城市。',
  visitErrorOffline: '城主已关闭观光开关或节点离线。',
  visitErrorFull: '该城市当前访客已满，请稍后再试。',
  visitErrorGeneric: '无法连接到目标城市观光通道。',
  visitReconnectAction: '重新连接',
  visitWebglError: '当前浏览器无法初始化 3D WebGL 视图。',
  visitWebglLost: 'WebGL 上下文已丢失，正在尝试恢复…',
  visitDesktopOnlyTitle: '请在桌面端体验 Roami World 观光',
  visitDesktopOnlyDesc: '3D 实时只读漫游需要桌面浏览器 WebGL 视口。',
  visitLiveActivityHeading: '实时动态',
}

const EN_COPY: TownVisitingCopy = {
  settingsHeading: 'City Visiting Settings',
  settingsClose: 'Close visiting settings',
  settingsLoading: 'Loading visiting settings...',
  settingsSave: 'Save Settings',
  settingsSaving: 'Saving...',
  settingsSaved: 'Visiting settings updated',
  settingsSaveFailed: 'Failed to save visiting settings',
  settingsLoadFailed: 'Unable to load visiting settings',
  settingsCancel: 'Cancel',
  settingsDisconnect: 'Go Offline',
  settingsPrivacyNote: 'Only redacted 3D geometry is streamed over an outbound tunnel. Projects, sessions, commits, and ledgers are never exported.',
  modeSectionLabel: 'Access Mode',
  modeLabels: {
    off: 'Off (Default)',
    invite: 'Invite Only',
    public: 'Public Plaza',
  },
  modeDescs: {
    off: 'No outbound tunnel; strictly local and private',
    invite: 'Unlisted; visitors need the invite code to roam read-only',
    public: 'Listed in the online City Plaza for live read-only visits',
  },
  hostStatusLabels: {
    offline: 'Offline',
    connecting: 'Connecting',
    online: 'Online',
    error: 'Error',
  },
  onlineVisitors: (current, max) => `Visitors ${current} / ${max}`,
  cityIdLabel: 'City ID',
  cityNameLabel: 'Public City Name',
  cityNameInputHint: 'Enter a public city name',
  handleLabel: 'Public Handle',
  handleInputHint: 'Enter a public handle',
  relayUrlLabel: 'Relay Gateway URL',
  relayUrlInputHint: 'Leave blank for default relay, or enter wss://relay.example.com',
  maxVisitorsLabel: 'Max Concurrent Visitors',
  inviteCodeLabel: 'Invite Code',
  inviteCodeInputHint: 'Enter or generate an invite code',
  generateInvite: 'Generate',
  copyInvite: 'Copy Code',
  copyVisitLink: 'Copy Visit Link',
  copied: 'Copied',
  copyFailed: 'Copy failed',

  plazaHeading: 'Online City Plaza',
  plazaClose: 'Close City Plaza',
  plazaRefresh: 'Refresh',
  plazaSearchHint: 'Filter by city name, handle, or ID',
  plazaDirectHeading: 'Direct Visit',
  plazaDirectCityIdHint: 'City ID',
  plazaDirectInviteHint: 'Invite code (optional)',
  plazaDirectEnter: 'Visit City',
  plazaListHeading: 'Public Online Cities',
  plazaOnlineCount: (count) => `${count} online`,
  plazaLoading: 'Loading online cities...',
  plazaLoadFailed: 'Unable to load the City Plaza directory',
  plazaRetry: 'Retry',
  plazaNoCities: 'No public cities are online right now. Enter a City ID above to visit directly.',
  plazaNoMatch: 'No online cities match your search.',
  plazaVisitAction: 'Visit',
  plazaLivability: (pct) => `Livability ${pct}%`,
  plazaVisitorsBadge: (count, max) => (max ? `${count}/${max} visitors` : `${count} visitors`),
  plazaBuildingsBadge: (count) => `${count} buildings`,
  plazaDistrictsBadge: (count) => `${count} districts`,

  visitBack: 'Back to My City',
  visitReadonlyBadge: 'Read-Only Visit',
  visitConnStates: {
    idle: 'Idle',
    connecting: 'Connecting',
    connected: 'Live Sync',
    reconnecting: 'Reconnecting',
    closed: 'Disconnected',
    error: 'Connection Lost',
  },
  visitReconnectingAttempt: (attempt) => `Reconnecting (attempt ${attempt})...`,
  visitVisitorsCount: (count) => `${count} visiting`,
  visitMinimapToggle: 'Strategic Map',
  visitPostcardAction: 'Postcard',
  visitPostcardDone: 'Saved redacted postcard PNG',
  visitPostcardFailed: 'Failed to export postcard',
  visitReactLabels: {
    applause: 'Bravo',
    sparkle: 'Sparkle',
    heart: 'Love',
    firework: 'Fireworks',
  },
  visitReactSent: (label) => `Sent "${label}" to host`,
  visitReactCooldown: 'Reaction cooling down',
  visitReactBurst: (label) => `Visitor sent "${label}"`,
  visitDeltaOpSummary: (op, name) => {
    switch (op) {
      case 'place':
        return name ? `Host built ${name}` : 'Host placed a new building'
      case 'move':
        return name ? `Host relocated ${name}` : 'Host moved a building'
      case 'upgrade':
        return name ? `Host upgraded ${name}` : 'Host upgraded a building'
      case 'remove':
        return 'Host stashed or removed a building'
      case 'road':
        return 'Host updated the road network'
      case 'unlock_district':
        return name ? `Host unlocked district ${name}` : 'Host unlocked a new district'
      default:
        return 'City updated in real time'
    }
  },
  visitDeltaFlyTo: 'Fly to',
  visitInspectHeading: 'Building Info (Read-Only)',
  visitInspectTier: (tier) => `Tier ${tier}`,
  visitInspectFootprint: (w, h) => `${w}x${h} tiles`,
  visitInspectReadonlyHint: 'Read-only visit shows public geometry only',
  visitInspectClose: 'Close building info',
  visitConnectingTitle: 'Connecting to city read-only stream...',
  visitErrorInvite: 'Invalid or expired invite code for this city.',
  visitErrorOffline: 'The host turned off visiting or went offline.',
  visitErrorFull: 'This city has reached its visitor limit.',
  visitErrorGeneric: 'Unable to connect to the target city.',
  visitReconnectAction: 'Reconnect',
  visitWebglError: 'Unable to initialize 3D WebGL view in this browser.',
  visitWebglLost: 'WebGL context lost; attempting recovery...',
  visitDesktopOnlyTitle: 'Open on Desktop for Roami World Visiting',
  visitDesktopOnlyDesc: 'Real-time 3D read-only roaming requires a desktop WebGL viewport.',
  visitLiveActivityHeading: 'Live Updates',
}

export function getVisitingCopy(locale: string): TownVisitingCopy {
  return locale.toLowerCase().startsWith('zh') ? ZH_COPY : EN_COPY
}

export function useVisitingCopy(): TownVisitingCopy {
  const { locale } = useI18n()
  return getVisitingCopy(locale)
}
