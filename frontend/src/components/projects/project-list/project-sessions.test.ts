import { expect, it } from 'vitest'
import { independentProjectSessions } from './project-sessions'
import type { Proj } from './project-model'
import type { OverviewItem } from '../../../session-overview'

it('recovers independent project sessions below the truncated preview using exact session identities', () => {
  const project = {
    key: 'promo', sessions: 4, running: 1, waiting: 1,
    needs: [{ name: 'worker-a' }],
    top: ['main', 'worker-a', 'worker-b'].map((name, index) => ({
      name, attached: false, lastActivity: 10 - index, running: index === 0, waiting: index === 1,
    })),
  } as Proj
  const overview = [
    ...project.top!.map(session => ({ ...session, projectKey: 'promo' })),
    { name: 'different-session', label: 'main', projectKey: 'promo', lastActivity: 2, dormant: true },
    { name: 'other-project', projectKey: 'other', lastActivity: 3 },
  ] as OverviewItem[]
  const view = independentProjectSessions(project, new Set(['main', 'worker-a', 'worker-b', 'deleted-session']), overview)
  expect(view).toMatchObject({ sessions: 1, running: 0, waiting: 0, needs: [] })
  expect(view.top).toMatchObject([{ name: 'different-session', label: 'main', state: 'dormant' }])
  expect(independentProjectSessions(project, new Set(), overview)).toBe(project)
})
