import { describe, expect, it } from 'vitest'
import {
  formatSwarmMarkdownForDisplay,
  normalizeSwarmMessageBody,
  parseSwarmV2Reply,
  stripInlineMarkdown,
} from './swarm-v2-message-format'

describe('swarm-v2-message-format newline normalization & markdown display', () => {
  it('restores literal \\n and \\r\\n escapes in plain text while unifying real CRLF', () => {
    expect(normalizeSwarmMessageBody('结论如下：\\n\\n1. xxx\\n2. yyy')).toBe(
      '结论如下：\n\n1. xxx\n2. yyy',
    )
    expect(normalizeSwarmMessageBody('Line 1\\r\\nLine 2\r\nLine 3')).toBe(
      'Line 1\nLine 2\nLine 3',
    )
  })

  it('preserves literal \\n inside fenced code blocks and inline backticks', () => {
    const fenced = '说明：\\n```js\nconst s = "a\\nb"\n```\\n结束'
    expect(normalizeSwarmMessageBody(fenced)).toBe(
      '说明：\n```js\nconst s = "a\\nb"\n```\n结束',
    )

    const inline = '使用 `printf "hi\\n"` 来输出\\n下一行'
    expect(normalizeSwarmMessageBody(inline)).toBe(
      '使用 `printf "hi\\n"` 来输出\n下一行',
    )
  })

  it('does not corrupt Windows drive paths or escaped \\\\n sequences', () => {
    expect(normalizeSwarmMessageBody('文件在 C:\\new\\notes.txt 中\\n请查看')).toBe(
      '文件在 C:\\new\\notes.txt 中\n请查看',
    )
    expect(normalizeSwarmMessageBody('路径 D:\\next\\report.md')).toBe(
      '路径 D:\\next\\report.md',
    )
    expect(normalizeSwarmMessageBody('字面量写法是 \\\\n 而不是换行\\n第二行')).toBe(
      '字面量写法是 \\\\n 而不是换行\n第二行',
    )
  })

  it('converts single newlines in prose to GFM hard breaks without touching lists, headings, tables, or fences', () => {
    const prose = '第一行\\n第二行\\n\\n第二段第一行\\n第二段第二行'
    expect(formatSwarmMarkdownForDisplay(prose)).toBe(
      '第一行  \n第二行\n\n第二段第一行  \n第二段第二行',
    )

    const structured = [
      '# 标题',
      '首行说明',
      '次行说明',
      '',
      '- 条目一',
      '- 条目二',
      '',
      '| A | B |',
      '|---|---|',
      '| 1 | 2 |',
      '',
      '```ts',
      'const a = 1',
      'const b = 2',
      '```',
    ].join('\n')

    expect(formatSwarmMarkdownForDisplay(structured)).toBe(
      [
        '# 标题',
        '首行说明  ',
        '次行说明',
        '',
        '- 条目一',
        '- 条目二',
        '',
        '| A | B |',
        '|---|---|',
        '| 1 | 2 |',
        '',
        '```ts',
        'const a = 1',
        'const b = 2',
        '```',
      ].join('\n'),
    )
  })

  it('cleans literal \\n in stripInlineMarkdown so previews never show raw \\n', () => {
    expect(stripInlineMarkdown('**总结**：\\n1. 完成调研\\n2. 已入库')).toBe(
      '总结： 1. 完成调研 2. 已入库',
    )
  })

  it('parses reply quotes even when separated by literal \\n\\n', () => {
    const parsed = parseSwarmV2Reply('> @Main (#12): 请确认状态\\n\\n第一行\\n第二行')
    expect(parsed.quote).toEqual({
      messageId: 12,
      authorName: 'Main',
      excerpt: '请确认状态',
    })
    expect(parsed.content).toBe('第一行\n第二行')
  })

  it('does not treat same-line closed triple backticks as an unclosed fenced code block', () => {
    const input = '```foo\\nbar```\\n下一行\\n再下一行'
    expect(normalizeSwarmMessageBody(input)).toBe('```foo\\nbar```\n下一行\n再下一行')
    expect(formatSwarmMarkdownForDisplay(input)).toBe('```foo\\nbar```  \n下一行  \n再下一行')
  })

  it('terminates unclosed inline backtick matching at paragraph breaks (\\n\\n) and preserves escaped \\\\r\\\\n', () => {
    const input = '未闭合 `反引号\n\n第二段第一行\\n第二段第二行\n`后续`'
    expect(normalizeSwarmMessageBody(input)).toBe('未闭合 `反引号\n\n第二段第一行\n第二段第二行\n`后续`')

    expect(normalizeSwarmMessageBody('保留 \\\\r\\\\n 与 \\\\n\\n真正换行')).toBe(
      '保留 \\\\r\\\\n 与 \\\\n\n真正换行',
    )
  })
})
