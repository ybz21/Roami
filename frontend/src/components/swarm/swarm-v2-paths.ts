import type { SwarmV2Member, SwarmV2Summary } from './swarm-v2-api'

const SLUG_MAX_LENGTH = 32

/** Normalizes arbitrary text into an ASCII-only slug (matching backend ^[a-z0-9][a-z0-9-]{0,31}$). */
export function normalizeAsciiSlug(value: string): string {
  const collapsed = value
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  if (!collapsed) return ''
  return collapsed.slice(0, SLUG_MAX_LENGTH).replace(/-+$/g, '')
}

/**
 * Resolves the project-relative guide path for a Swarm member.
 * Uses `.roami/teams/<teamSlug>/roles/<memberSlug>/AGENTS.md` when `swarm.slug` is present,
 * and falls back to `agents/<legacyAsciiSlug>/AGENTS.md` for legacy instances without slugs.
 * Never embeds non-ASCII characters in the path.
 */
export function resolveMemberGuideRelPath(
  swarm: Pick<SwarmV2Summary, 'slug'> | null | undefined,
  member: Pick<SwarmV2Member, 'id' | 'name' | 'role' | 'slug'>,
): string {
  const teamSlug = normalizeAsciiSlug(swarm?.slug || '')
  const explicitMemberSlug = normalizeAsciiSlug(member.slug || '')
  const derivedMemberSlug =
    explicitMemberSlug
    || (member.role === 'main' ? 'main' : normalizeAsciiSlug(member.name))
    || normalizeAsciiSlug(member.id)
    || member.id

  if (teamSlug) {
    return `.roami/teams/${teamSlug}/roles/${derivedMemberSlug}/AGENTS.md`
  }
  return `agents/${derivedMemberSlug}/AGENTS.md`
}

/** Resolves the project-relative shared team memory file path when `swarm.slug` is present. */
export function resolveTeamMemoryRelPath(
  swarm: Pick<SwarmV2Summary, 'slug'> | null | undefined,
): string | null {
  const teamSlug = normalizeAsciiSlug(swarm?.slug || '')
  return teamSlug ? `.roami/teams/${teamSlug}/MEMORY.md` : null
}

export function joinProjectRelPath(projectDir: string, relPath: string): string {
  const base = projectDir.replace(/\/+$/, '')
  const rel = relPath.replace(/^\/+/, '')
  return base ? `${base}/${rel}` : rel
}
