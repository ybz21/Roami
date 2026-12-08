import { api } from '../../api'
import type { useI18n } from '../../i18n'
import { cronRoute, decodeRouteSegment } from '../../route-hash'

export { cronRoute }

export function cronView(path: string[], t: ReturnType<typeof useI18n>['t']) {
  const [mode, encodedName = ''] = path
  const name = decodeRouteSegment(encodedName)
  const title = mode === 'new' ? t('cron.addTitle') : mode === 'runs' ? t('cron.runsTitle', { name })
    : mode === 'edit' ? t('cron.editNamed', { name }) : undefined
  return { mode: title ? mode : undefined, name, title }
}

export type CronConfig = {
  name: string
  cron: string
  timezone: string
  action: 'agent' | 'exec'
  provider?: string
  prompt?: string
  workdir?: string
  interactive?: boolean
  command?: string
  notify?: boolean
  artifact?: string
}

export type CronJob = CronConfig & {
  enabled: boolean
  runs: number
  nextRun: number
  nextRunAt: string
  lastRun: number
}

export type CronStatus = {
  resident: boolean
  running: boolean
  heartbeatAt: number
  tickIntervalSec: number
  totalJobs: number
  enabledJobs: number
  nextJob: string
  nextRun: number
  nextRunAt: string
}

export type CronRun = {
  id: number
  at: number
  trigger: 'manual' | 'schedule'
  ok: boolean
  error?: string
  session?: string
  exit?: number
  output?: string
  doneAt: number
  tookSec: number
  artifact?: string
  artifactSize: number
}

type Preview = { next: string[]; nextRuns: number[] }

const jobPath = (name: string) => '/cron/jobs/' + encodeURIComponent(name)
export const cronJobRoute = (view: 'edit' | 'runs', name: string) => cronRoute + '/' + view + '/' + encodeURIComponent(name)
export const cronApi = {
  status: (signal?: AbortSignal): Promise<CronStatus> =>
    api('GET', '/cron/status', undefined, { signal }).then(result => result.data),
  list: (signal?: AbortSignal): Promise<CronJob[]> =>
    api('GET', '/cron/jobs', undefined, { signal }).then(result => result.data.jobs),
  save: (config: CronConfig, existing?: string): Promise<CronJob> =>
    api(existing ? 'PUT' : 'POST', existing ? jobPath(existing) : '/cron/jobs', config).then(result => result.data),
  toggle: (name: string, enabled: boolean): Promise<CronJob> =>
    api('POST', jobPath(name) + (enabled ? '/enable' : '/disable')).then(result => result.data),
  remove: (name: string) => api('DELETE', jobPath(name)),
  run: (name: string): Promise<CronRun> => api('POST', jobPath(name) + '/run').then(result => result.data),
  runs: (name: string, signal?: AbortSignal): Promise<CronRun[]> =>
    api('GET', jobPath(name) + '/runs?limit=50', undefined, { signal }).then(result => result.data.runs),
  preview: (cron: string, timezone: string, signal?: AbortSignal): Promise<Preview> =>
    api('POST', '/cron/preview', { cron, timezone, count: 3 }, { signal }).then(result => result.data),
}

export function formatCronTime(locale: string, unix: number, wallTime?: string, timezone?: string) {
  if (timezone) {
    try {
      return new Intl.DateTimeFormat(locale, {
        timeZone: timezone, timeZoneName: 'shortOffset', year: 'numeric', month: 'short',
        day: 'numeric', hour: 'numeric', minute: '2-digit',
      }).format(unix * 1000)
    } catch { /* Fall back to the host's wall time when its IANA database is newer. */ }
  }
  const date = wallTime ? Date.parse(wallTime.replace(' ', 'T') + 'Z') : unix * 1000
  return new Intl.DateTimeFormat(locale, {
    dateStyle: 'medium', timeStyle: 'short', timeZone: wallTime ? 'UTC' : undefined,
  }).format(date)
}

export function cronError(error: unknown, fallback = 'cron.requestFailed') {
  const status = (error as { status?: number } | undefined)?.status
  if (status === 409) return 'cron.nameTaken'
  if (status === 404) return 'cron.jobMissing'
  if (status === 400) return 'cron.invalidConfig'
  return fallback
}
