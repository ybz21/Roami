import { describe, expect, it } from 'vitest'
import { isHomePath, localPathFromRef, normalizePath } from './file-format'

describe('file-format tilde path handling', () => {
  it('recognizes home-relative tilde paths only for ~ and ~/', () => {
    expect(isHomePath('~')).toBe(true)
    expect(isHomePath('~/')).toBe(true)
    expect(isHomePath('~/.gemini/antigravity-cli/brain/46337256-3ea0-4b9d-8bb5-9c2262e32212/scratch/plans-shots/plans-dark.png')).toBe(true)
    expect(isHomePath('~other/file')).toBe(false)
    expect(isHomePath('/home/ai')).toBe(false)
    expect(isHomePath('./~')).toBe(false)
  })

  it('normalizes tilde paths without losing the home prefix or parent traversal', () => {
    expect(normalizePath('~')).toBe('~')
    expect(normalizePath('~/')).toBe('~')
    expect(normalizePath('~/.gemini/antigravity-cli/scratch/./plans-shots/plans-dark.png')).toBe(
      '~/.gemini/antigravity-cli/scratch/plans-shots/plans-dark.png',
    )
    expect(normalizePath('~/a/b/../c')).toBe('~/a/c')
    expect(normalizePath('~/..')).toBe('~/..')
    expect(normalizePath('~/a/../../other')).toBe('~/../other')
  })

  it('resolves tilde references in markdown links without prepending the base file directory', () => {
    expect(localPathFromRef('/workspace/docs/readme.md', '~/.gemini/plans-dark.png')).toBe('~/.gemini/plans-dark.png')
    expect(localPathFromRef('/workspace/docs/readme.md', './img/a.png')).toBe('/workspace/docs/img/a.png')
  })
})
