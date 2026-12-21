import { describe, expect, it } from 'vitest'
import {
  joinProjectRelPath,
  normalizeAsciiSlug,
  resolveMemberGuideRelPath,
  resolveTeamMemoryRelPath,
} from './swarm-v2-paths'

describe('swarm-v2-paths', () => {
  it('normalizes ASCII slugs and strips non-ASCII characters', () => {
    expect(normalizeAsciiSlug('Data Analyst')).toBe('data-analyst')
    expect(normalizeAsciiSlug('  X_Ops / 2026  ')).toBe('x-ops-2026')
    expect(normalizeAsciiSlug('数据分析')).toBe('')
    expect(normalizeAsciiSlug('a'.repeat(40))).toHaveLength(32)
  })

  it('resolves .roami/teams/<team>/roles/<role>/AGENTS.md when swarm.slug is present', () => {
    expect(
      resolveMemberGuideRelPath(
        { slug: 'promo' },
        { id: 'mem-1', name: '数据分析', role: 'member', slug: 'data' },
      ),
    ).toBe('.roami/teams/promo/roles/data/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        { slug: 'promo' },
        { id: 'mem-main', name: '主控', role: 'main' },
      ),
    ).toBe('.roami/teams/promo/roles/main/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        { slug: 'promo' },
        { id: 'mem-x', name: 'X Ops', role: 'member' },
      ),
    ).toBe('.roami/teams/promo/roles/x-ops/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        { slug: 'promo' },
        { id: 'mem-abc', name: '数据分析', role: 'member' },
      ),
    ).toBe('.roami/teams/promo/roles/mem-abc/AGENTS.md')
  })

  it('falls back to agents/<asciiSlug>/AGENTS.md without Chinese characters for legacy swarms', () => {
    expect(
      resolveMemberGuideRelPath(
        { slug: undefined },
        { id: 'mem-1', name: 'Data Analyst', role: 'member' },
      ),
    ).toBe('agents/data-analyst/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        null,
        { id: 'mem-zh', name: '数据分析', role: 'member' },
      ),
    ).toBe('agents/mem-zh/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        {},
        { id: 'mem-ops', name: '运营', role: 'member', slug: 'ops' },
      ),
    ).toBe('agents/ops/AGENTS.md')

    expect(
      resolveMemberGuideRelPath(
        { slug: 'promo' },
        { id: '../中文', name: '运营', role: 'member' },
      ),
    ).toBe('.roami/teams/promo/roles/member/AGENTS.md')
  })

  it('resolves team memory path and joins project paths cleanly', () => {
    expect(resolveTeamMemoryRelPath({ slug: 'promo' })).toBe('.roami/teams/promo/MEMORY.md')
    expect(resolveTeamMemoryRelPath({})).toBeNull()
    expect(joinProjectRelPath('/repo/proj/', '.roami/teams/promo/MEMORY.md'))
      .toBe('/repo/proj/.roami/teams/promo/MEMORY.md')
  })
})
