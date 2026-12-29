import { useEffect, useMemo, useState } from 'react'
import type { AgentKind } from '../../agent-kind'
import { useI18n } from '../../i18n'
import {
  AgentLogo,
  CloseIcon,
  FlagIcon,
  FolderIcon,
  LinkIcon,
  OpenInIcon,
  SwarmIcon,
  TargetIcon,
  WarnIcon,
} from '../../icons'
import type { OverviewItem } from '../../session-overview'
import {
  parseBuildingBinding,
  type BuildingBindingTargetKind,
  type ReadonlyProjectSummary,
  type ReadonlySwarmSummary,
} from './api'
import { districtId, getDistrictBiome, parseDistrictId } from './chunk-streamer'
import { CHUNK_SIZE, type BuildingInstance, type CatalogItem, type TownState } from './types'

export const MAX_BUILDING_SESSIONS = 4

export function buildProjectRoute(projectId: string): string {
  return `#/projects/${encodeURIComponent(projectId)}`
}

export function buildSessionRoute(sessionName: string): string {
  return `#/inbox/${encodeURIComponent(sessionName)}`
}

export function buildSwarmRoute(swarmId: string): string {
  return `#/swarm/${encodeURIComponent(swarmId)}`
}

export function resolveSessionStatus(session: OverviewItem): 'running' | 'waiting' | 'idle' {
  if (session.running) return 'running'
  if (session.waiting) return 'waiting'
  return 'idle'
}

export function resolveAgentLogoKind(agent: OverviewItem['agent']): AgentKind | 'native' {
  if (!agent) return 'native'
  return agent
}

/**
 * Selects up to 4 concurrent active sessions to project onto a production building.
 * Strictly read-only: derives from host useSessionOverview() items without mutating host state.
 */
export function selectBuildingSessions(
  sessions: OverviewItem[],
  opts: { buildingProjectId?: string; districtProjectId?: string },
): OverviewItem[] {
  const active = sessions.filter((s) => !s.exited && (s.running || s.waiting || !s.dormant))
  const scopeProjectId = opts.buildingProjectId || opts.districtProjectId
  const scoped = scopeProjectId
    ? active.filter((s) => s.projectKey === scopeProjectId)
    : active

  const priority = (s: OverviewItem) => (s.running ? 2 : s.waiting ? 1 : 0)
  return [...scoped]
    .sort((a, b) => {
      const diff = priority(b) - priority(a)
      if (diff !== 0) return diff
      return (b.lastActivity || 0) - (a.lastActivity || 0)
    })
    .slice(0, MAX_BUILDING_SESSIONS)
}

export interface DistrictProjectionPlaqueProps {
  state: TownState
  focusCx: number
  focusCz: number
  projects: ReadonlyProjectSummary[]
  busy: boolean
  previewMode: boolean
  onBindDistrict: (distId: string, projectId: string | null) => Promise<void> | void
  onNavigate: (hash: string) => void
  onFlyToDistrict?: (cx: number, cz: number) => void
}

export function DistrictProjectionPlaque({
  state,
  focusCx,
  focusCz,
  projects,
  busy,
  previewMode,
  onBindDistrict,
  onNavigate,
  onFlyToDistrict,
}: DistrictProjectionPlaqueProps) {
  const { t } = useI18n()
  const [panelOpen, setPanelOpen] = useState(false)
  const focusDistrictId = districtId(focusCx, focusCz)
  const unlockedSet = useMemo(() => new Set(state.unlockedDistricts), [state.unlockedDistricts])
  const isFocusUnlocked = unlockedSet.has(focusDistrictId)

  const projectsByKey = useMemo(() => {
    const map = new Map<string, ReadonlyProjectSummary>()
    for (const p of projects) map.set(p.key, p)
    return map
  }, [projects])

  const activeProjects = useMemo(
    () => projects.filter((p) => !p.archived),
    [projects],
  )

  const boundProjectId = state.districtBindings?.[focusDistrictId] || ''
  const boundProject = boundProjectId ? projectsByKey.get(boundProjectId) : undefined
  const isBoundArchived = Boolean(boundProjectId && (!boundProject || boundProject.archived))

  const [selectedProjectId, setSelectedProjectId] = useState<string>(boundProjectId)
  useEffect(() => {
    setSelectedProjectId(boundProjectId || activeProjects[0]?.key || '')
  }, [boundProjectId, activeProjects, focusDistrictId])

  const focusBiome = t(`town.biome.${getDistrictBiome(focusCx, focusCz)}`)
  const boundDisplayName = boundProject?.name || boundProjectId

  return (
    <div className="town-entity-plaque-wrap">
      <div className="town-entity-plaque" role="region" aria-label={t('town.entity.districtPlaque')}>
        {boundProjectId ? (
          <button
            type="button"
            className={`town-entity-plaque-link${isBoundArchived ? ' archived' : ''}`}
            aria-label={t('town.entity.openProject', { name: boundDisplayName })}
            onClick={() => onNavigate(buildProjectRoute(boundProjectId))}
          >
            {isBoundArchived ? <WarnIcon size={13} /> : <FolderIcon size={13} />}
            <span className="town-entity-plaque-name">{boundDisplayName}</span>
            <OpenInIcon size={12} />
          </button>
        ) : (
          <span className="town-entity-plaque-empty">
            <LinkIcon size={12} />
            <span>{t('town.entity.projectUnbound')}</span>
          </span>
        )}

        <button
          type="button"
          className={`town-btn town-btn-compact${panelOpen ? ' active' : ''}`}
          aria-expanded={panelOpen}
          aria-label={t('town.entity.manageDistricts')}
          onClick={() => setPanelOpen((v) => !v)}
        >
          <LinkIcon size={12} />
          <span>{boundProjectId ? t('town.entity.changeProject') : t('town.entity.bindProject')}</span>
        </button>
      </div>

      {panelOpen && (
        <div className="town-entity-popover" role="dialog" aria-label={t('town.entity.manageDistricts')}>
          <div className="town-entity-popover-head">
            <div className="town-entity-popover-title">
              <FolderIcon size={13} />
              <strong>{focusBiome}</strong>
              <span className="town-entity-muted">({focusCx}, {focusCz})</span>
            </div>
            <button
              type="button"
              className="town-btn town-btn-compact"
              aria-label={t('common.close')}
              onClick={() => setPanelOpen(false)}
            >
              <CloseIcon size={12} />
            </button>
          </div>

          {isBoundArchived && (
            <div className="town-entity-note warn">
              <WarnIcon size={12} />
              <span>{t('town.entity.projectArchived')}</span>
            </div>
          )}

          {!isFocusUnlocked ? (
            <p className="town-entity-note">{t('town.entity.districtLockedHint')}</p>
          ) : (
            <div className="town-entity-form-row">
              <select
                className="town-select"
                aria-label={t('town.entity.selectProject')}
                value={selectedProjectId}
                disabled={busy || previewMode || activeProjects.length === 0}
                onChange={(e) => setSelectedProjectId(e.target.value)}
              >
                {activeProjects.length === 0 ? (
                  <option value="">{t('town.entity.noProjects')}</option>
                ) : (
                  activeProjects.map((proj) => (
                    <option key={proj.key} value={proj.key}>
                      {proj.name}
                    </option>
                  ))
                )}
              </select>

              <button
                type="button"
                className="town-btn town-btn-compact active"
                disabled={busy || previewMode || !selectedProjectId || selectedProjectId === boundProjectId}
                onClick={() => void onBindDistrict(focusDistrictId, selectedProjectId)}
              >
                <span>{t('town.entity.bindProject')}</span>
              </button>

              {boundProjectId && (
                <button
                  type="button"
                  className="town-btn town-btn-compact danger"
                  disabled={busy || previewMode}
                  onClick={() => void onBindDistrict(focusDistrictId, null)}
                >
                  <span>{t('town.entity.unbindProject')}</span>
                </button>
              )}
            </div>
          )}

          {state.unlockedDistricts.length > 0 && (
            <div className="town-entity-district-list">
              <div className="town-entity-section-label">
                {t('town.entity.allUnlockedDistricts', { count: state.unlockedDistricts.length })}
              </div>
              {state.unlockedDistricts.map((dId) => {
                const coord = parseDistrictId(dId)
                const biomeLabel = coord ? t(`town.biome.${getDistrictBiome(coord.cx, coord.cz)}`) : dId
                const pId = state.districtBindings?.[dId] || ''
                const pInfo = pId ? projectsByKey.get(pId) : undefined
                const pName = pInfo?.name || pId
                const isCurrent = dId === focusDistrictId
                return (
                  <div key={dId} className={`town-entity-district-row${isCurrent ? ' active' : ''}`}>
                    <button
                      type="button"
                      className="town-entity-district-focus"
                      onClick={() => {
                        if (coord && onFlyToDistrict) onFlyToDistrict(coord.cx, coord.cz)
                      }}
                    >
                      <TargetIcon size={12} />
                      <span>{biomeLabel}</span>
                      {coord && <span className="town-entity-muted">{coord.cx},{coord.cz}</span>}
                    </button>
                    {pId ? (
                      <button
                        type="button"
                        className="town-entity-inline-link"
                        aria-label={t('town.entity.openProject', { name: pName })}
                        onClick={() => onNavigate(buildProjectRoute(pId))}
                      >
                        <FolderIcon size={12} />
                        <span>{pName}</span>
                        <OpenInIcon size={11} />
                      </button>
                    ) : (
                      <span className="town-entity-muted">{t('town.entity.projectUnbound')}</span>
                    )}
                  </div>
                )
              })}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

export interface BuildingEntityProjectionProps {
  building: BuildingInstance
  item: CatalogItem | undefined
  state: TownState
  projects: ReadonlyProjectSummary[]
  swarms: ReadonlySwarmSummary[]
  sessions: OverviewItem[]
  busy: boolean
  previewMode: boolean
  onBindBuilding: (
    buildingId: string,
    targetKind: BuildingBindingTargetKind,
    targetId: string,
  ) => Promise<void> | void
  onNavigate: (hash: string) => void
}

export function BuildingEntityProjection({
  building,
  item,
  state,
  projects,
  swarms,
  sessions,
  busy,
  previewMode,
  onBindBuilding,
  onNavigate,
}: BuildingEntityProjectionProps) {
  const { t } = useI18n()

  const parsedBinding = useMemo(
    () => parseBuildingBinding(state.buildingBindings?.[building.id]),
    [building.id, state.buildingBindings],
  )

  const buildingDistrictId = districtId(
    Math.floor(building.x / CHUNK_SIZE),
    Math.floor(building.z / CHUNK_SIZE),
  )
  const districtProjectId = state.districtBindings?.[buildingDistrictId] || undefined
  const buildingProjectId = parsedBinding?.targetKind === 'project' ? parsedBinding.targetId : undefined

  const buildingSessions = useMemo(
    () => (item?.prod ? selectBuildingSessions(sessions, { buildingProjectId, districtProjectId }) : []),
    [buildingProjectId, districtProjectId, item?.prod, sessions],
  )

  const activeProjects = useMemo(() => projects.filter((p) => !p.archived), [projects])
  const activeSwarms = useMemo(() => swarms.filter((s) => !s.archived), [swarms])

  const boundSwarm = parsedBinding?.targetKind === 'swarm'
    ? swarms.find((s) => s.id === parsedBinding.targetId)
    : undefined
  const isSwarmMonument = parsedBinding?.targetKind === 'swarm' && (!boundSwarm || Boolean(boundSwarm.archived))

  const boundProject = parsedBinding?.targetKind === 'project'
    ? projects.find((p) => p.key === parsedBinding.targetId)
    : undefined
  const isProjectArchived = parsedBinding?.targetKind === 'project' && (!boundProject || Boolean(boundProject.archived))

  const [bindKind, setBindKind] = useState<'swarm' | 'project'>(parsedBinding?.targetKind || 'swarm')
  const [selectedTargetId, setSelectedTargetId] = useState<string>('')

  useEffect(() => {
    const nextKind = parsedBinding?.targetKind || 'swarm'
    setBindKind(nextKind)
    if (nextKind === 'swarm') {
      setSelectedTargetId(parsedBinding?.targetId || activeSwarms[0]?.id || '')
    } else {
      setSelectedTargetId(parsedBinding?.targetId || activeProjects[0]?.key || '')
    }
  }, [building.id, parsedBinding?.targetId, parsedBinding?.targetKind, activeProjects, activeSwarms])

  const handleKindChange = (nextKind: 'swarm' | 'project') => {
    setBindKind(nextKind)
    if (nextKind === 'swarm') {
      setSelectedTargetId(activeSwarms[0]?.id || '')
    } else {
      setSelectedTargetId(activeProjects[0]?.key || '')
    }
  }

  return (
    <div className="town-inspector-projection">
      {item?.prod && (
        <div className="town-projection-block" aria-label={t('town.entity.sessionsTitle', { count: buildingSessions.length })}>
          <div className="town-projection-head">
            <span className="town-entity-section-label">
              {t('town.entity.sessionsTitle', { count: buildingSessions.length })}
            </span>
          </div>
          {buildingSessions.length === 0 ? (
            <span className="town-entity-muted">{t('town.entity.sessionsEmpty')}</span>
          ) : (
            <div className="town-session-list">
              {buildingSessions.map((session) => {
                const status = resolveSessionStatus(session)
                const label = session.label || session.name
                const statusKey = status === 'running'
                  ? 'town.entity.sessionRunning'
                  : status === 'waiting'
                    ? 'town.entity.sessionWaiting'
                    : 'town.entity.sessionIdle'
                return (
                  <button
                    key={session.name}
                    type="button"
                    className="town-session-pill"
                    aria-label={t('town.entity.openSession', { name: label })}
                    onClick={() => onNavigate(buildSessionRoute(session.name))}
                  >
                    <span className={`town-session-dot ${status}`} aria-hidden="true" />
                    <span className="tt-agentmark">
                      <AgentLogo kind={resolveAgentLogoKind(session.agent)} size={13} />
                    </span>
                    <span className="town-session-name">{label}</span>
                    <span className="town-session-state">{t(statusKey)}</span>
                    <OpenInIcon size={11} />
                  </button>
                )
              })}
            </div>
          )}
        </div>
      )}

      <div className="town-projection-block" aria-label={t('town.entity.buildingBindingTitle')}>
        <div className="town-projection-head">
          <span className="town-entity-section-label">{t('town.entity.buildingBindingTitle')}</span>
          {parsedBinding?.targetKind === 'swarm' && (
            <span className={`town-tag ${isSwarmMonument ? 'monument' : 'swarm'}`}>
              {isSwarmMonument ? <FlagIcon size={11} /> : <SwarmIcon size={11} />}
              <span>{isSwarmMonument ? t('town.entity.swarmMonument') : t('town.entity.bindingKindSwarm')}</span>
            </span>
          )}
          {parsedBinding?.targetKind === 'project' && (
            <span className="town-tag">
              <FolderIcon size={11} />
              <span>{t('town.entity.bindingKindProject')}</span>
            </span>
          )}
        </div>

        {parsedBinding?.targetKind === 'swarm' ? (
          <div className="town-bound-summary">
            <div className="town-bound-info">
              <strong>{boundSwarm?.name || parsedBinding.targetId}</strong>
              {!isSwarmMonument && typeof boundSwarm?.memberCount === 'number' && (
                <span className="town-entity-muted">
                  {t('town.entity.swarmMembers', { count: boundSwarm.memberCount })}
                  {typeof boundSwarm.workingCount === 'number' && boundSwarm.workingCount > 0
                    ? ` · ${t('town.entity.swarmWorking', { count: boundSwarm.workingCount })}`
                    : ''}
                </span>
              )}
              {isSwarmMonument && (
                <span className="town-entity-note">{t('town.entity.swarmMonumentDesc')}</span>
              )}
            </div>
            <div className="town-bound-actions">
              <button
                type="button"
                className="town-btn town-btn-compact swarm"
                onClick={() => onNavigate(buildSwarmRoute(parsedBinding.targetId))}
              >
                <SwarmIcon size={12} />
                <span>{t('town.entity.openSwarm')}</span>
                <OpenInIcon size={11} />
              </button>
              <button
                type="button"
                className="town-btn town-btn-compact danger"
                disabled={busy || previewMode}
                onClick={() => void onBindBuilding(building.id, '', '')}
              >
                <span>{t('town.entity.unbindBuilding')}</span>
              </button>
            </div>
          </div>
        ) : parsedBinding?.targetKind === 'project' ? (
          <div className="town-bound-summary">
            <div className="town-bound-info">
              <strong>{boundProject?.name || parsedBinding.targetId}</strong>
              {isProjectArchived && (
                <span className="town-entity-note warn">{t('town.entity.projectArchived')}</span>
              )}
            </div>
            <div className="town-bound-actions">
              <button
                type="button"
                className="town-btn town-btn-compact active"
                onClick={() => onNavigate(buildProjectRoute(parsedBinding.targetId))}
              >
                <FolderIcon size={12} />
                <span>{t('town.entity.openProject', { name: boundProject?.name || parsedBinding.targetId })}</span>
                <OpenInIcon size={11} />
              </button>
              <button
                type="button"
                className="town-btn town-btn-compact danger"
                disabled={busy || previewMode}
                onClick={() => void onBindBuilding(building.id, '', '')}
              >
                <span>{t('town.entity.unbindBuilding')}</span>
              </button>
            </div>
          </div>
        ) : (
          <div className="town-entity-form-row">
            <div className="town-segmented" role="group" aria-label={t('town.entity.buildingBindingTitle')}>
              <button
                type="button"
                className={`town-seg-btn${bindKind === 'swarm' ? ' active' : ''}`}
                aria-pressed={bindKind === 'swarm'}
                onClick={() => handleKindChange('swarm')}
              >
                <SwarmIcon size={12} />
                <span>{t('town.entity.bindingKindSwarm')}</span>
              </button>
              <button
                type="button"
                className={`town-seg-btn${bindKind === 'project' ? ' active' : ''}`}
                aria-pressed={bindKind === 'project'}
                onClick={() => handleKindChange('project')}
              >
                <FolderIcon size={12} />
                <span>{t('town.entity.bindingKindProject')}</span>
              </button>
            </div>

            {bindKind === 'swarm' ? (
              <select
                className="town-select"
                aria-label={t('town.entity.selectSwarm')}
                value={selectedTargetId}
                disabled={busy || previewMode || activeSwarms.length === 0}
                onChange={(e) => setSelectedTargetId(e.target.value)}
              >
                {activeSwarms.length === 0 ? (
                  <option value="">{t('town.entity.noSwarms')}</option>
                ) : (
                  activeSwarms.map((sw) => (
                    <option key={sw.id} value={sw.id}>
                      {sw.name}
                    </option>
                  ))
                )}
              </select>
            ) : (
              <select
                className="town-select"
                aria-label={t('town.entity.selectProject')}
                value={selectedTargetId}
                disabled={busy || previewMode || activeProjects.length === 0}
                onChange={(e) => setSelectedTargetId(e.target.value)}
              >
                {activeProjects.length === 0 ? (
                  <option value="">{t('town.entity.noProjects')}</option>
                ) : (
                  activeProjects.map((proj) => (
                    <option key={proj.key} value={proj.key}>
                      {proj.name}
                    </option>
                  ))
                )}
              </select>
            )}

            <button
              type="button"
              className="town-btn town-btn-compact active"
              disabled={busy || previewMode || !selectedTargetId}
              onClick={() => void onBindBuilding(building.id, bindKind, selectedTargetId)}
            >
              <LinkIcon size={12} />
              <span>{t('town.entity.bindBuilding')}</span>
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
