import { dailyHistory, sourceObservations, type Workspace } from './okr-workspace'

export type DashboardDataset = {
  id: string; name: string; unit: string; snapshotId: string; revision: number
  latest: { value: number | null; date: string | null; capturedAt: string | null }
  points: { date: string; value: number }[]
  source: { kind: string; identity: string; resource?: string }
  asOf: string | null; quality: 'observed' | 'unknown'; lastError: null
}

export function dashboardDatasets(workspace: Workspace, ids: string[]): Record<string, DashboardDataset> {
  return Object.fromEntries(ids.flatMap(id => {
    const metric = workspace.metrics.find(metric => metric.id === id)
    if (!metric) return []
    const observations = sourceObservations(workspace, metric)
    // Match OkrTrend: only facts inside the configured period, one point per day.
    const rows = dailyHistory(observations).filter(row => row.date >= workspace.startDate && row.date <= workspace.endDate)
    const latest = rows[0]?.latest
    return [[id, {
      id, name: metric.name, unit: metric.unit, snapshotId: String(workspace.revision), revision: workspace.revision,
      latest: { value: latest?.value ?? null, date: latest?.date ?? null, capturedAt: latest?.capturedAt ?? null },
      points: rows.reverse().map(row => ({ date: row.date, value: row.latest.value })),
      source: { kind: metric.source, identity: metric.sourceKey || (metric.source === 'manual' ? 'manual:' + metric.id : ''), ...(metric.repo ? { resource: metric.repo } : {}) },
      // Workspace has no persistent collection-failure state, so a real error cannot be projected yet.
      asOf: latest?.date ?? null, quality: latest ? 'observed' : 'unknown', lastError: null,
    } satisfies DashboardDataset]]
  }))
}
