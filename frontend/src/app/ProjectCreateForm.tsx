import { Suspense, useMemo, useState } from 'react'
import { Button, Select, Spin, Tabs } from 'antd'
import { useI18n } from '../i18n'
import { ArrowRight, SwarmIcon, TargetIcon, TerminalIcon } from '../icons'
import { lazyRetry } from '../components/lazy-retry'
import { buildOkrOpeningPrompt, projectOkrBuildPath, projectPath } from '../components/projects/okr/okr-workspace'
import { TaskComposer } from '../components/sessions/TaskComposer'
import type { TaskKey } from '../components/sessions/task-key'
import { SWARM_PROFILE_CHANGED } from '../components/swarm/swarm-directory'
import SwarmLaunchpadForm from '../components/swarm/SwarmLaunchpadForm'

const NewSwarmV2Modal = lazyRetry(() => import('../components/swarm/NewSwarmV2Modal').then(m => ({ default: m.NewSwarmV2Modal })))

export type ProjectCreateTab = 'session' | 'team' | 'okr'

export type ProjectCreateOption = {
  key: string
  name: string
  dir: string
  git?: boolean
}

export default function ProjectCreateForm({
  projects,
  dir,
  onChangeDir,
  projectOkrIds,
  isMobile,
  openTerm,
  onRefreshDirectory,
  onNavigate,
  onClose,
}: {
  projects: ProjectCreateOption[]
  dir: string
  onChangeDir: (dir: string) => void
  projectOkrIds?: ReadonlySet<string>
  isMobile: boolean
  openTerm: (name: string, task?: TaskKey) => void
  onRefreshDirectory: () => void
  onNavigate: (route: string) => void
  onClose: () => void
}) {
  const { t } = useI18n()
  const [activeTab, setActiveTab] = useState<ProjectCreateTab>('session')
  const [visited, setVisited] = useState<ReadonlySet<ProjectCreateTab>>(() => new Set<ProjectCreateTab>(['session']))
  const [manualTeamOpen, setManualTeamOpen] = useState(false)

  const selectedProject = useMemo(
    () => projects.find(p => p.dir === dir),
    [projects, dir],
  )
  const hasOkr = Boolean(selectedProject && projectOkrIds?.has(selectedProject.key))

  const okrPresets = useMemo(() => [
    { label: t('okr.builder.preset.1'), goal: t('okr.builder.preset.1.goal') },
    { label: t('okr.builder.preset.2'), goal: t('okr.builder.preset.2.goal') },
    { label: t('okr.builder.preset.3'), goal: t('okr.builder.preset.3.goal') },
  ], [t])

  const selectTab = (key: string) => {
    const next = key as ProjectCreateTab
    setActiveTab(next)
    setVisited(cur => cur.has(next) ? cur : new Set([...cur, next]))
  }

  const notifySwarmChanged = () => {
    window.dispatchEvent(new Event(SWARM_PROFILE_CHANGED))
    onRefreshDirectory()
  }

  const tabItems = [
    {
      key: 'session',
      label: (
        <span className="tt-project-create-tab-label">
          <TerminalIcon size={14} />
          <span>{t('tree.menu.newSession')}</span>
        </span>
      ),
    },
    {
      key: 'team',
      label: (
        <span className="tt-project-create-tab-label">
          <SwarmIcon size={14} />
          <span>{t('tree.menu.newTeam')}</span>
        </span>
      ),
    },
    {
      key: 'okr',
      label: (
        <span className="tt-project-create-tab-label">
          <TargetIcon size={14} />
          <span>{t('okr.create')}</span>
        </span>
      ),
    },
  ]

  return (
    <div className="tt-project-create">
      <Tabs
        className="tt-project-create-tabs"
        activeKey={activeTab}
        onChange={selectTab}
        items={tabItems}
      />

      <label htmlFor="new-task-project" className="tt-project-task-label">{t('tree.projectField')}</label>
      <Select
        id="new-task-project"
        className="tt-project-task-select"
        value={dir}
        onChange={onChangeDir}
        classNames={isMobile ? { popup: { root: 'tt-project-task-options' } } : undefined}
        optionLabelProp="projectName"
        options={projects.map(p => ({
          value: p.dir,
          projectName: p.name,
          label: isMobile ? p.name : <span>{p.name} <span className="tt-project-task-path">{p.dir}</span></span>,
        }))}
      />

      <div hidden={activeTab !== 'session'}>
        <TaskComposer
          dir={dir}
          projectId={selectedProject?.key}
          isGit={selectedProject?.git !== false}
          openTerm={openTerm}
          onCreated={() => { onRefreshDirectory(); onClose() }}
          autoFocus={!isMobile}
        />
      </div>

      {visited.has('team') && (
        <div hidden={activeTab !== 'team'}>
          <SwarmLaunchpadForm
            embedded
            projectId={selectedProject?.key}
            projectName={selectedProject?.name}
            projectDir={dir}
            onManualCreate={() => setManualTeamOpen(true)}
            onStarted={swarmId => {
              notifySwarmChanged()
              onClose()
              onNavigate('swarm/' + encodeURIComponent(swarmId))
            }}
          />
        </div>
      )}

      {visited.has('okr') && (
        <div hidden={activeTab !== 'okr'}>
          {hasOkr && selectedProject ? (
            <div className="tt-project-create-existing">
              <p>{t('okr.alreadyConfigured')}</p>
              <Button
                type="primary"
                icon={<ArrowRight size={14} />}
                onClick={() => {
                  onClose()
                  onNavigate(projectPath(selectedProject.key, true))
                }}
              >
                {t('okr.open')}
              </Button>
            </div>
          ) : (
            <SwarmLaunchpadForm
              embedded
              projectId={selectedProject?.key}
              projectName={selectedProject?.name}
              projectDir={dir}
              goalPlaceholder={t('okr.builder.goalPlaceholder')}
              presets={okrPresets}
              mainMission={t('okr.builder.defaultMission')}
              buildPrompt={buildOkrOpeningPrompt}
              manualLabel={t('okr.edit')}
              onManualCreate={selectedProject ? () => {
                onClose()
                onNavigate(projectPath(selectedProject.key, true))
              } : undefined}
              onStarted={swarmId => {
                notifySwarmChanged()
                onClose()
                if (selectedProject) {
                  onNavigate(projectOkrBuildPath(selectedProject.key, swarmId))
                } else {
                  onNavigate('swarm/' + encodeURIComponent(swarmId))
                }
              }}
            />
          )}
        </div>
      )}

      {manualTeamOpen && (
        <Suspense fallback={<Spin />}>
          <NewSwarmV2Modal
            open={manualTeamOpen}
            initialDir={dir}
            projectId={selectedProject?.key}
            onClose={() => setManualTeamOpen(false)}
            onDone={swarmId => {
              setManualTeamOpen(false)
              notifySwarmChanged()
              onClose()
              if (swarmId) onNavigate('swarm/' + encodeURIComponent(swarmId))
            }}
          />
        </Suspense>
      )}
    </div>
  )
}
