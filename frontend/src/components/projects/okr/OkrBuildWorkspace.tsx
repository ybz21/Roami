import { lazy, Suspense, useCallback, useMemo, useState } from 'react'
import { Button, Spin, Tabs } from 'antd'
import { useI18n } from '../../../i18n'
import { useLayout } from '../../../layout'
import SwarmBuilderWorkspace, {
  type SwarmBuilderExtraStep,
  type SwarmBuilderExtraTab,
  type SwarmBuilderPromptContext,
} from '../../swarm/SwarmBuilderWorkspace'
import OkrMainChat from './OkrMainChat'
import OkrGoalMap from './OkrGoalMap'
import OkrDashboard from './OkrDashboard'
import type { Configuration, Workspace } from './okr-workspace'

const OkrProjectFiles = lazy(() => import('./OkrProjectFiles'))

export type OkrSwarmMode = 'v2' | 'legacy' | 'none' | 'probing'

type Props = {
  projectId: string
  projectName?: string
  projectDir?: string
  workspace: Workspace | null
  draft: Configuration
  activeSwarmMode?: OkrSwarmMode
  onSession: (id: string) => void
  onUpdated: () => void
  onClose: () => void
  onSwarmCreated?: (swarmId: string) => void
  onEnterTeam?: (swarmId: string) => void
  onManualCreate?: () => void
}

function buildOkrOpeningPrompt(ctx: SwarmBuilderPromptContext): string {
  const rhythmLine = ctx.rhythm === 'confirm'
    ? '构建节奏：请先给出一页简版蓝图（OKR 目标与指标草案、角色分工、执行器与模型建议、任务与定时）等我确认，确认后再执行 CLI 落地。'
    : '构建节奏：请按合理默认值直接执行 CLI 完成搭建，边落地边简要汇报进度，方便我边看右侧预览边微调。'
  const modeLine = `模式：OKR Swarm（projectId=${ctx.projectId || ''}，swarmId=${ctx.swarmId}）。请按 swarm 与 okr-dashboard skill 写入 .roami/okr/okr.json 并绑定 swarmId=${ctx.swarmId}，再同步配置指标看板、成员手册、任务与定时。`
  return [
    `目标：${ctx.goal.trim()}`,
    rhythmLine,
    modeLine,
  ].join('\n\n')
}

export default function OkrBuildWorkspace({
  projectId,
  projectName,
  projectDir,
  workspace,
  draft,
  activeSwarmMode = 'none',
  onSession,
  onUpdated,
  onClose,
  onSwarmCreated,
  onEnterTeam,
  onManualCreate,
}: Props) {
  const { t } = useI18n()
  const { phone } = useLayout()
  const [preview, setPreview] = useState(true)
  const [mobilePreview, setMobilePreview] = useState(false)
  const [tab, setTab] = useState('goal')

  const extraSteps = useMemo<SwarmBuilderExtraStep[]>(() => [
    {
      id: 'okr',
      label: t('okr.builder.step.okr'),
      done: Boolean(workspace?.objective),
      targetTab: 'okr',
    },
    {
      id: 'dashboard',
      label: t('okr.builder.step.dashboard'),
      done: (workspace?.metrics?.length || 0) > 0,
      targetTab: 'dashboard',
    },
  ], [workspace?.objective, workspace?.metrics?.length, t])

  const extraTabs = useMemo<SwarmBuilderExtraTab[]>(() => [
    {
      id: 'okr',
      label: t('okr.tab.okr'),
      ready: Boolean(workspace?.objective),
      content: workspace?.objective
        ? <OkrGoalMap workspace={workspace} />
        : <p className="swarm-builder-empty-hint">{t('okr.builder.emptyOkr')}</p>,
    },
    {
      id: 'dashboard',
      label: t('okr.tab.dashboard'),
      ready: (workspace?.metrics?.length || 0) > 0,
      content: workspace && ((workspace.metrics?.length || 0) > 0 || Boolean(workspace.dashboard?.html))
        ? <OkrDashboard workspace={workspace} active onRefresh={onUpdated} />
        : <p className="swarm-builder-empty-hint">{t('okr.builder.emptyDashboard')}</p>,
    },
  ], [workspace, onUpdated, t])

  const presets = useMemo(() => [
    { label: t('okr.builder.preset.1'), goal: t('okr.builder.preset.1.goal') },
    { label: t('okr.builder.preset.2'), goal: t('okr.builder.preset.2.goal') },
    { label: t('okr.builder.preset.3'), goal: t('okr.builder.preset.3.goal') },
  ], [t])

  const renderFiles = useCallback(
    ({ dir, active, openRequest }: { dir: string; active: boolean; openRequest?: { path: string; nonce: number } }) => (
      <Suspense fallback={<div className="swarm-builder-center"><Spin /></div>}>
        <OkrProjectFiles dir={dir} active={active} openRequest={openRequest} />
      </Suspense>
    ),
    [],
  )

  if (activeSwarmMode === 'probing') {
    return (
      <section className="okr-builder" aria-label={t('okr.builder.title')}>
        <div className="swarm-builder-center">
          <Spin />
        </div>
      </section>
    )
  }

  if (activeSwarmMode === 'v2' || activeSwarmMode === 'none') {
    return (
      <section className="okr-builder" aria-label={t('okr.builder.title')}>
        <SwarmBuilderWorkspace
          swarmId={activeSwarmMode === 'v2' ? (workspace?.swarm || '') : ''}
          projectId={projectId}
          projectName={projectName}
          projectDir={projectDir}
          title={t('okr.builder.titleNew')}
          badge={t('okr.builder.badge')}
          badgeAccent
          launchHeading={t('okr.builder.launchHeading')}
          launchSub={t('okr.builder.launchSub')}
          goalPlaceholder={t('okr.builder.goalPlaceholder')}
          presets={presets}
          mainMission={t('okr.builder.defaultMission')}
          buildPrompt={buildOkrOpeningPrompt}
          extraSteps={extraSteps}
          extraTabs={extraTabs}
          defaultTab="okr"
          revisionTag={workspace ? `r${workspace.revision}` : undefined}
          onActivity={onUpdated}
          renderFiles={renderFiles}
          onCreated={onSwarmCreated}
          onEnterTeam={onEnterTeam}
          onManualCreate={activeSwarmMode === 'none' ? onManualCreate : undefined}
          manualLabel={t('okr.edit')}
        />
      </section>
    )
  }

  // Legacy v1 Swarm fallback: preserve original OkrMainChat builder experience.
  const previewVisible = phone ? mobilePreview : preview
  return (
    <section className="okr-builder" aria-label={t('okr.builder.title')}>
      <header className="okr-builder-head">
        <span>{t('okr.builder.main')}</span>
        <Button onClick={() => phone ? setMobilePreview(value => !value) : setPreview(value => !value)}>
          {t(phone ? mobilePreview ? 'okr.builder.chat' : 'okr.builder.preview' : preview ? 'okr.builder.hidePreview' : 'okr.builder.showPreview')}
        </Button>
      </header>
      <div className="okr-builder-body" data-preview={previewVisible} data-phone={phone}>
        <div className="okr-builder-chat" hidden={phone && mobilePreview}>
          <OkrMainChat embedded projectId={projectId} projectDir={projectDir} workspace={workspace} draft={draft} onSession={onSession} onUpdated={onUpdated} onClose={onClose} />
        </div>
        {previewVisible && (
          <aside className="okr-builder-preview" aria-label={t('okr.builder.preview')}>
            <Tabs activeKey={tab} onChange={setTab} items={[
              { key: 'goal', label: t('okr.tab.okr'), children: workspace ? <OkrGoalMap workspace={workspace} /> : <p className="okr-muted">{t('okr.builder.noPreview')}</p> },
              { key: 'dashboard', label: t('okr.tab.dashboard'), children: workspace ? <OkrDashboard workspace={workspace} active={tab === 'dashboard'} onRefresh={onUpdated} /> : <p className="okr-muted">{t('okr.builder.noPreview')}</p> },
              { key: 'team', label: t('okr.builder.team'), children: <div><div className="okr-builder-role"><strong>{t('swarm.conversation.main')}</strong><span>Roami</span></div>{workspace?.team?.roles?.length ? workspace.team.roles.map(role => <div className="okr-builder-role" key={role.id}><div><strong>{role.name}</strong><p>{role.duty}</p></div><span>{role.executor}</span></div>) : <p className="okr-muted">{t('okr.builder.noTeam')}</p>}</div> },
              { key: 'files', label: t('okr.tab.files'), children: <Suspense fallback={<Spin />}><OkrProjectFiles dir={projectDir} active={tab === 'files'} /></Suspense> },
            ]} />
            {workspace && <small className="okr-builder-version">{t('okr.builder.saved', { revision: workspace.revision })}</small>}
          </aside>
        )}
      </div>
      <p className="okr-builder-scope">{t('okr.builder.scope')}</p>
    </section>
  )
}
