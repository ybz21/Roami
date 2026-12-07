import { useCallback, useRef, useState, type ReactNode } from 'react'
import { Alert, Button, Empty, Modal, Skeleton, message } from 'antd'
import { useI18n } from '../../i18n'
import { ClockIcon, PlusIcon } from '../../icons'
import { useLayout } from '../../layout'
import { usePageEffect } from '../../page-activity'
import { pollWhileVisible } from '../../visible-poll'
import { useViewScope } from '../../view-state'
import BackButton from '../BackButton'
import MobileSubPage from '../MobileSubPage'
import CronEditor from './CronEditor'
import { cronApi, cronError, cronJobRoute, cronRoute, formatCronTime, type CronJob, type CronRun } from './cron-api'
import './cron.css'

type Load<T> = (signal: AbortSignal) => Promise<T>
function useCronData<T>(load: Load<T>, shouldPoll?: (value: T) => boolean, enabled = true) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState(false)
  const [revision, invalidate] = useState(0)
  const keepPolling = useRef(true)
  usePageEffect(() => enabled ? pollWhileVisible(async signal => {
    try {
      const next = await load(signal)
      if (signal.aborted) return
      setData(next)
      setError(false)
      keepPolling.current = shouldPoll?.(next) ?? true
    } catch (err) {
      if (!signal.aborted) setError(true)
      throw err
    }
  }, 15_000, () => keepPolling.current).stop : undefined, [load, revision, shouldPoll, enabled])
  return { data, error, refresh: () => invalidate(value => value + 1) }
}

const hasUnconfirmedRun = (run: CronRun) => !run.ok && !run.doneAt && Date.now() - run.at * 1000 > 11 * 60_000
const isPendingRun = (runs: CronRun[]) => runs.some(run => !run.doneAt && !hasUnconfirmedRun(run))
const loadOnce = () => false

export default function CronPage({ path, onNav, onOpenSession }: {
  path: string[]
  onNav: (route: string) => void
  onOpenSession?: (name: string) => void
}) {
  const { t, locale } = useI18n()
  const { phone } = useLayout()
  const scope = useViewScope()
  const [mode, encoded = ''] = path
  let name = ''
  try { name = decodeURIComponent(encoded) } catch { /* Render the missing task state. */ }
  const jobs = useCronData(cronApi.list, mode === 'edit' ? loadOnce : undefined, !mode || mode === 'edit')
  const status = useCronData(cronApi.status, undefined, !mode)
  const [busy, setBusy] = useState<Set<string>>(() => new Set())
  const [deleteJob, setDeleteJob] = useState<CronJob>()
  const current = jobs.data?.find(job => job.name === name)
  const back = () => onNav(cronRoute)
  const change = async (job: CronJob, action: () => Promise<void>) => {
    if (busy.has(job.name)) return
    setBusy(previous => new Set(previous).add(job.name))
    try {
      await action()
      jobs.refresh()
      status.refresh()
    } catch (error) {
      message.error(t(cronError(error)))
    } finally {
      setBusy(previous => { const next = new Set(previous); next.delete(job.name); return next })
    }
  }
  const saved = () => { jobs.refresh(); status.refresh(); back() }

  if (mode === 'new' || mode === 'edit' || mode === 'runs') {
    const title = mode === 'new' ? t('cron.addTitle') : mode === 'runs'
      ? t('cron.runsTitle', { name }) : t('cron.editNamed', { name })
    return <CronDetail title={title} onBack={back} phone={phone}>
      {mode === 'runs' ? <History key={name} name={name} onOpenSession={onOpenSession} />
        : mode === 'edit' && !current
          ? jobs.error ? <Retry onClick={jobs.refresh} /> : jobs.data ? <Empty description={t('cron.jobMissing')} /> : <Skeleton active />
          : <CronEditor key={JSON.stringify([mode, name])} job={current} onCancel={back} onSaved={saved}
              onRemove={current && (() => setDeleteJob(current))} />}
      <Modal open={!!deleteJob} title={t('cron.removeConfirm', { name: deleteJob?.name ?? '' })}
        okText={t('cron.remove')} okButtonProps={{ danger: true }} cancelText={t('cron.cancel')}
        onCancel={() => setDeleteJob(undefined)} confirmLoading={!!deleteJob && busy.has(deleteJob.name)}
        onOk={() => deleteJob && change(deleteJob, async () => {
          await cronApi.remove(deleteJob.name)
          scope.child('cron-editor', 'job', deleteJob.name).delete('config')
          setDeleteJob(undefined)
          back()
        })}>
        {t('cron.removeHistory')}
      </Modal>
    </CronDetail>
  }

  return <section className="tt-cron-page">
    <div className="tt-cron-toolbar">
      <div className="tt-cron-scheduler">
        <div className="tt-cron-scheduler-label">
          <ClockIcon size={18} />
          <span>{t(status.data?.running ? 'cron.schedulerRunning' : status.data ? 'cron.schedulerStopped' : 'cron.schedulerUnknown')}</span>
        </div>
        {status.data?.nextJob && status.data.nextRun > 0 && <span className="tt-cron-meta">
          {t('cron.schedulerNext', { name: status.data.nextJob, time: formatCronTime(locale, status.data.nextRun, status.data.nextRunAt) })}
        </span>}
      </div>
      <Button type="primary" icon={<PlusIcon size={16} />} onClick={() => onNav(cronRoute + '/new')}>{t('cron.add')}</Button>
    </div>
    <div className="tt-cron-scroll">
      {(jobs.error || status.error) && <Retry onClick={() => { jobs.refresh(); status.refresh() }} />}
      {!jobs.data ? !jobs.error && <Skeleton active /> : jobs.data.length === 0
        ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('cron.empty')} />
        : <ul className="tt-cron-jobs">
            {jobs.data.map(job => <li key={job.name} className="tt-cron-job">
              <div className="tt-cron-identity">
                <button type="button" className="tt-cron-name" onClick={() => onNav(cronJobRoute('edit', job.name))}>{job.name}</button>
                <span className="tt-cron-meta">{t(`cron.action.${job.action}`)}</span>
              </div>
              <div className="tt-cron-schedule">
                <code>{job.cron}</code>
                <span className="tt-cron-meta">{job.timezone || t('cron.hostTimezone')}</span>
              </div>
              <div className="tt-cron-next">
                <span className="tt-cron-meta">{t('cron.colNext')}</span>
                {job.enabled && job.nextRun > 0
                  ? <time dateTime={new Date(job.nextRun * 1000).toISOString()}>
                    {formatCronTime(locale, job.nextRun, job.nextRunAt, job.timezone)}
                  </time>
                  : <span>{t(job.enabled ? 'cron.noNextRun' : 'cron.paused')}</span>}
              </div>
              <div className="tt-cron-row-actions">
                <button type="button" className="tt-act" disabled={busy.has(job.name)} onClick={() => change(job, async () => {
                  const run = await cronApi.run(job.name)
                  if (run.doneAt && !run.ok) message.warning(t('cron.runFailedSeeHistory'))
                  else message.success(t('cron.firedOnce', { name: job.name }))
                })}>{t('cron.runNow')}</button>
                <button type="button" className="tt-act" onClick={() => onNav(cronJobRoute('runs', job.name))}>{t('cron.runs')}</button>
                <button type="button" className="tt-act" disabled={busy.has(job.name)} onClick={() => change(job, async () => {
                  await cronApi.toggle(job.name, !job.enabled)
                })}>{t(job.enabled ? 'cron.disable' : 'cron.enable')}</button>
              </div>
            </li>)}
          </ul>}
    </div>
  </section>
}

function CronDetail({ title, phone, onBack, children }: { title: string; phone: boolean; onBack: () => void; children: ReactNode }) {
  const body = <div className="tt-cron-scroll">{children}</div>
  if (phone) return <MobileSubPage title={title} onBack={onBack} manageHistory={false} keepBottomNav>{body}</MobileSubPage>
  return <section className="tt-cron-page">
    <div className="tt-pagehead tt-cron-detail-title">
      <BackButton onClick={onBack} />
      <div className="ttl"><h2>{title}</h2></div>
    </div>
    {body}
  </section>
}

function History({ name, onOpenSession }: { name: string; onOpenSession?: (name: string) => void }) {
  const { t, locale } = useI18n()
  const load = useCallback((signal: AbortSignal) => cronApi.runs(name, signal), [name])
  const history = useCronData(load, isPendingRun)
  if (history.error && !history.data) return <Retry onClick={history.refresh} />
  if (!history.data) return <Skeleton active />
  if (history.data.length === 0) return <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('cron.runsEmpty')} />
  return <>
    {history.error && <Retry onClick={history.refresh} />}
    <ol className="tt-cron-history">
      {history.data.map(run => <li key={run.id} className="tt-cron-history-row">
        <div className="tt-cron-run-header">
          <strong className={run.doneAt && !run.ok ? 'is-error' : undefined}>
            {t(hasUnconfirmedRun(run) ? 'cron.runUnconfirmed' : !run.doneAt ? 'cron.runPending' : run.ok ? 'cron.runOk' : 'cron.runFail')}
          </strong>
          <time dateTime={new Date(run.at * 1000).toISOString()}>{formatCronTime(locale, run.at)}</time>
          <span className="tt-cron-meta">{t(`cron.trigger.${run.trigger}`)}</span>
          {!!run.doneAt && <span className="tt-cron-meta">{t('cron.durSec', { n: new Intl.NumberFormat(locale).format(run.tookSec) })}</span>}
        </div>
        {run.artifact && !!run.doneAt && <div className="tt-cron-artifact">
          <code>{run.artifact}</code>
          <span className="tt-cron-meta">{run.artifactSize < 0 ? t('cron.artifactMissing')
            : new Intl.NumberFormat(locale, { style: 'unit', unit: 'byte' }).format(run.artifactSize)}</span>
        </div>}
        {run.session && (run.ok || run.doneAt > 0) && onOpenSession && <button type="button" className="tt-act" onClick={() => onOpenSession(run.session!)}>{t('cron.openSession')}</button>}
        {(run.output || run.error || run.exit != null) && <details className="tt-cron-run-details">
          <summary>{t('cron.runDetails')}</summary>
          {run.exit != null && <span className="tt-cron-meta">{t('cron.exitCode', { code: run.exit })}</span>}
          {run.error && <pre>{run.error}</pre>}
          {run.output && <pre>{run.output}</pre>}
        </details>}
      </li>)}
    </ol>
  </>
}

function Retry({ onClick }: { onClick: () => void }) {
  const { t } = useI18n()
  return <Alert type="error" message={t('cron.loadFailed')} action={<Button onClick={onClick}>{t('agent.retry')}</Button>} />
}
