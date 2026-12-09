import test from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  BEGIN_MARKER,
  END_MARKER,
  collectDesignEntries,
  extractTopicMetadata,
  parseExistingRows,
  runSync,
} from '../design-index.mjs'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..')

function makeFixture(t) {
  const dir = mkdtempSync(path.join(tmpdir(), 'roami-design-index-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const write = (rel, content) => {
    const full = path.join(dir, rel)
    mkdirSync(path.dirname(full), { recursive: true })
    writeFileSync(full, content, 'utf8')
  }
  return { dir, write }
}

test('discovers new dated topic directories and extracts title plus explicit or paragraph summary', t => {
  const f = makeFixture(t)
  f.write(
    'docs/design/README.md',
    `# 设计归档\n\n## 按日期归档\n\n${BEGIN_MARKER}\n| 主题 | 设计入口 | 内容 |\n| --- | --- | --- |\n| 历史主题 | [20261101-legacy](20261101-legacy/README.md) | 手工精炼摘要 |\n${END_MARKER}\n`,
  )
  f.write('docs/design/20261101-legacy/README.md', '# 旧标题\n\n这里是一段很长的正文，不应覆盖既有手工摘要。\n')
  f.write(
    'docs/design/20261210-alpha/README.md',
    '# Alpha 治理\n\n<!-- design-summary: 显式声明的摘要 | 支持转义竖线 -->\n\n普通段落。\n',
  )
  f.write(
    'docs/design/20261210-beta/README.md',
    '# Beta 方案\n\n> 引用提示行应跳过\n\n第一段作为自动回退摘要。\n\n第二段不进入摘要。\n',
  )

  const checkBefore = runSync({ rootDir: f.dir, mode: 'check' })
  assert.equal(checkBefore.ok, false)

  const written = runSync({ rootDir: f.dir, mode: 'write' })
  assert.equal(written.changed, true)
  assert.equal(written.count, 3)

  const updated = readFileSync(path.join(f.dir, 'docs/design/README.md'), 'utf8')
  assert.match(updated, /\| Alpha 治理 \| \[20261210-alpha\]\(20261210-alpha\/README\.md\) \| 显式声明的摘要 \\\| 支持转义竖线 \|/)
  assert.match(updated, /\| Beta 方案 \| \[20261210-beta\]\(20261210-beta\/README\.md\) \| 第一段作为自动回退摘要。 \|/)
  // Existing curated row retains its custom title and summary.
  assert.match(updated, /\| 历史主题 \| \[20261101-legacy\]\(20261101-legacy\/README\.md\) \| 手工精炼摘要 \|/)

  const checkAfter = runSync({ rootDir: f.dir, mode: 'check' })
  assert.equal(checkAfter.ok, true)
})

test('deduplicates and restores deterministic order after merge=union row combinations', t => {
  const f = makeFixture(t)
  f.write(
    'docs/design/README.md',
    `# 设计归档\n\n## 按日期归档\n\n${BEGIN_MARKER}\n| 主题 | 设计入口 | 内容 |\n| --- | --- | --- |\n| B 特性 | [20261211-zeta](20261211-zeta/README.md) | Z 摘要 |\n| A 特性 | [20261211-alpha](20261211-alpha/README.md) | A 摘要 |\n| B 特性 | [20261211-zeta](20261211-zeta/README.md) | Z 摘要 |\n${END_MARKER}\n`,
  )
  f.write('docs/design/20261211-alpha/README.md', '# A 特性\n\nA 摘要\n')
  f.write('docs/design/20261211-zeta/README.md', '# B 特性\n\nZ 摘要\n')

  runSync({ rootDir: f.dir, mode: 'write' })
  const entries = collectDesignEntries(f.dir)
  assert.deepEqual(
    entries.map(e => e.dir),
    ['20261211-zeta', '20261211-alpha'],
  )
  const content = readFileSync(path.join(f.dir, 'docs/design/README.md'), 'utf8')
  assert.equal(content.match(/20261211-zeta\/README\.md/g)?.length, 1)
})

test('extractTopicMetadata falls back to directory slug when no H1 heading exists', () => {
  const meta = extractTopicMetadata('20261212-no-heading', '纯正文摘要。')
  assert.equal(meta.title, 'no-heading')
  assert.equal(meta.fallbackSummary, '纯正文摘要。')
})

test('repository docs/design/README.md has valid index markers and no broken entry links', () => {
  const readmePath = path.join(repoRoot, 'docs', 'design', 'README.md')
  const text = readFileSync(readmePath, 'utf8')
  assert.ok(text.includes(BEGIN_MARKER), 'missing BEGIN_MARKER in docs/design/README.md')
  assert.ok(text.includes(END_MARKER), 'missing END_MARKER in docs/design/README.md')
  const rows = parseExistingRows(text)
  assert.ok(rows.size >= 100, `expected >=100 indexed design entries, got ${rows.size}`)
  for (const dirName of rows.keys()) {
    const target = path.join(repoRoot, 'docs', 'design', dirName, 'README.md')
    assert.equal(existsSync(target), true, `broken design index entry: ${dirName}/README.md`)
  }
})
