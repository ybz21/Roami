import { usePageEffect } from '../../page-activity'
import { Suspense, useEffect, useState, type ReactNode } from 'react'
import { Button, Select, Spin } from 'antd'
import { loadSwarmDirectory, standaloneSwarms } from './swarm-directory'
import { useI18n } from '../../i18n'
import { useLayout } from '../../layout'
import { PlusIcon } from '../../icons'
import { pollWhileVisible } from '../../visible-poll'
import { nodeApi } from '../cluster/node-url'
import { lazyRetry } from '../lazy-retry'
import ManagedSwarm from './ManagedSwarm'
import type { SwarmRoleBinding } from './swarm-members'
import { NewSwarmV2Modal } from './NewSwarmV2Modal'
import { swarmStateToken, type SwarmSnapshot } from './swarm-protocol'
import { listSwarmsV2, probeSwarmV2, type SwarmV2Summary } from './swarm-v2-api'
import './swarm.css'
export { NewSwarmModal } from './NewSwarmModal'
export { NewSwarmV2Modal } from './NewSwarmV2Modal'

const SwarmV2Workspace = lazyRetry(() => import('./SwarmV2Workspace'))
const SwarmBuilderWorkspace = lazyRetry(() => import('./SwarmBuilderWorkspace'))

function v2StatusColor(item: SwarmV2Summary): string {
  if (item.archived) return 'var(--text-muted)'
  if (item.paused) return 'var(--warn)'
  return 'var(--ok)'
}

export default function Swarm({
  openTerm,
  initialSwarm,
  onNav,
  onOpenFile,
  embedded = false,
  projectId,
  identityKind,
  onManage,
  renderMain,
  mainRequest,
  onRecipientChange,
  roles,
}: {
  openTerm: (id: string) => void
  initialSwarm?: string
  onNav?: (id: string | null) => void
  onOpenFile?: (path: string, projectDir: string) => void
  embedded?: boolean
  projectId?: string
  legacyPath?: string
  identityKind?: string
  onManage?: () => void
  renderMain?: (
    id: string,
    actions?: HTMLElement | null,
    workPaused?: boolean,
    recovery?: { swarmId: string; onRecovered: () => Promise<void> },
  ) => ReactNode
  mainRequest?: string
  onRecipientChange?: (recipient: string) => void
  roles?: SwarmRoleBinding[]
}) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const scope = nodeApi('/agent/swarms')
  const [directory, setDirectory] = useState<{
    scope: string
    legacy: SwarmSnapshot[] | null
    v2: SwarmV2Summary[] | null
  }>(() => ({ scope, legacy: null, v2: null }))
  const [error, setError] = useState(false)
  const [building, setBuilding] = useState(false)
  const [creating, setCreating] = useState(false)
  const [archived, setArchived] = useState(false)
  const [probed, setProbed] = useState<{ key: string; mode: 'v2' | 'legacy' } | null>(null)

  useEffect(() => {
    setDirectory(prior => (prior.scope === scope ? prior : { scope, legacy: null, v2: null }))
  }, [scope])

  const knownV2 = Boolean(
    initialSwarm && directory.scope === scope && directory.v2?.some(item => item.id === initialSwarm),
  )
  const probeKey = initialSwarm ? `${scope}:${initialSwarm}` : ''

  useEffect(() => {
    if (!initialSwarm || knownV2) return
    const controller = new AbortController()
    void probeSwarmV2(initialSwarm, controller.signal).then(isV2 => {
      if (!controller.signal.aborted) {
        setProbed({ key: probeKey, mode: isV2 ? 'v2' : 'legacy' })
      }
    })
    return () => controller.abort()
  }, [initialSwarm, knownV2, probeKey])

  usePageEffect(() => {
    if (initialSwarm) return
    return pollWhileVisible(async signal => {
      const [legacyRes, v2Res] = await Promise.allSettled([
        loadSwarmDirectory(),
        listSwarmsV2({ includeArchived: archived }, signal),
      ])
      if (signal.aborted) return
      if (legacyRes.status === 'rejected' && v2Res.status === 'rejected') {
        setError(true)
        throw legacyRes.reason
      }
      setDirectory(prior => {
        const nextLegacy = legacyRes.status === 'fulfilled'
          ? legacyRes.value
          : prior.scope === scope
            ? prior.legacy
            : []
        const nextV2 = v2Res.status === 'fulfilled'
          ? v2Res.value
          : prior.scope === scope
            ? prior.v2
            : []
        if (
          prior.scope === scope &&
          JSON.stringify(prior.legacy) === JSON.stringify(nextLegacy) &&
          JSON.stringify(prior.v2) === JSON.stringify(nextV2)
        ) {
          return prior
        }
        return { scope, legacy: nextLegacy, v2: nextV2 }
      })
      setError(false)
    }, 10000).stop
  }, [initialSwarm, scope, archived])

  if (initialSwarm) {
    const mode = knownV2 ? 'v2' : probed?.key === probeKey ? probed.mode : 'probing'
    if (mode === 'probing') {
      return (
        <div className="swarm-directory">
          <Spin />
        </div>
      )
    }
    if (mode === 'v2') {
      return (
        <Suspense fallback={<Spin />}>
          <SwarmV2Workspace
            key={scope + initialSwarm}
            swarmId={initialSwarm}
            embedded={embedded}
            openTerm={openTerm}
            onOpenFile={onOpenFile}
            onBack={!embedded && onNav ? () => onNav(null) : undefined}
          />
        </Suspense>
      )
    }
    return (
      <ManagedSwarm
        key={scope + initialSwarm}
        id={initialSwarm}
        onBack={() => onNav?.(null)}
        openTerm={openTerm}
        embedded={embedded}
        projectId={projectId}
        identityKind={identityKind}
        onManage={onManage}
        renderMain={renderMain}
        mainRequest={mainRequest}
        onRecipientChange={onRecipientChange}
        roles={roles}
      />
    )
  }

  if (building) {
    return (
      <Suspense fallback={<div className="swarm-directory"><Spin /></div>}>
        <SwarmBuilderWorkspace
          projectId={projectId}
          onBack={() => setBuilding(false)}
          onManualCreate={() => {
            setBuilding(false)
            setCreating(true)
          }}
          onEnterTeam={id => {
            setBuilding(false)
            onNav?.(id)
          }}
        />
      </Suspense>
    )
  }

  const ready = directory.scope === scope && (directory.legacy !== null || directory.v2 !== null)
  const v2Shown = (directory.scope === scope && directory.v2 ? directory.v2 : []).filter(item =>
    archived ? item.archived : !item.archived,
  )
  const v2Ids = new Set(v2Shown.map(item => item.id))
  const legacyShown = directory.scope === scope && directory.legacy
    ? standaloneSwarms(directory.legacy, archived).filter(item => !v2Ids.has(item.id))
    : []
  const isEmpty = ready && v2Shown.length === 0 && legacyShown.length === 0

  return (
    <div className="swarm-directory">
      <header className="tt-pagehead">
        {!phone && <h2>{t('nav.swarm')}</h2>}
        <div className="acts">
          <Select
            aria-label={t('swarm.managed.filter')}
            value={archived ? 'archived' : 'active'}
            onChange={value => setArchived(value === 'archived')}
            options={[
              { value: 'active', label: t('swarm.active') },
              { value: 'archived', label: t('swarm.status.archived') },
            ]}
          />
          <Button type="primary" icon={<PlusIcon />} onClick={() => setBuilding(true)}>
            {t('swarm.new')}
          </Button>
        </div>
      </header>
      {error && (
        <p role="alert" className="swarm-stream-error">
          {t('swarm.managed.reconnecting')}
        </p>
      )}
      {!ready ? (
        <Spin />
      ) : isEmpty ? (
        <p className="swarm-note">{t('swarm.empty')}</p>
      ) : (
        <div className="swarm-directory-list">
          {v2Shown.map(item => (
            <button
              type="button"
              className="swarm-directory-card"
              key={item.id}
              onClick={() => onNav?.(item.id)}
            >
              <strong>{item.name}</strong>
              <span style={{ color: v2StatusColor(item) }}>
                {item.archived
                  ? t('swarm.status.archived')
                  : item.paused
                    ? t('swarm.v2.pausedBadge')
                    : t('swarm.active')}
              </span>
              <p>{item.projectDir}</p>
              {typeof item.memberCount === 'number' && (
                <small>
                  {t('swarm.v2.groupChatSubtitle', {
                    count: item.memberCount,
                    online: item.onlineCount ?? 0,
                  })}
                </small>
              )}
            </button>
          ))}
          {legacyShown.map(item => (
            <button
              type="button"
              className="swarm-directory-card"
              key={item.id}
              onClick={() => onNav?.(item.id)}
            >
              <strong>{item.name}</strong>
              <span style={{ color: `var(${swarmStateToken(item.state)})` }}>
                {t(`swarm.managed.state.${item.state}`)}
              </span>
              <p>{item.goal}</p>
              {item.work.length > 0 && (
                <small>
                  {t('swarm.memberSummary', {
                    total: item.work.length,
                    alive: item.work.filter(work => ['running', 'preparing'].includes(work.state)).length,
                  })}
                </small>
              )}
            </button>
          ))}
        </div>
      )}
      {creating && (
        <NewSwarmV2Modal
          open={creating}
          projectId={projectId}
          onClose={() => setCreating(false)}
          onDone={id => {
            if (id) onNav?.(id)
          }}
        />
      )}
    </div>
  )
}
