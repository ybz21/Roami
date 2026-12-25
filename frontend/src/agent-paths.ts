// 把文件路径交给 agent 的统一写法：@file[path=/tmp/xxx]
// 同时向后兼容历史消息里的旧写法 @/tmp/xxx。

const FILE_TAG_EXACT = /^@file\[path=([^\]]+)\]$/

/** 一批路径拼成可以直接塞进输入框/终端的一段文本（末尾带空格，接着打字不会粘住）。 */
export function atPaths(paths: string[]): string {
  const list = paths.map((p) => p.trim()).filter(Boolean)
  if (!list.length) return ''
  return list.map(atPath).join(' ') + ' '
}

/** 单个路径统一封装为 @file[path=...]；已封装的原样返回，旧的 @/x 归一为 @file[path=/x]。 */
export function atPath(p: string): string {
  const s = p.trim()
  if (!s) return ''
  if (FILE_TAG_EXACT.test(s)) return s
  const raw = s.startsWith('@') ? s.slice(1).trim() : s
  if (!raw) return ''
  return `@file[path=${raw}]`
}

/** 往已有文本后面接一段：原文非空时先补一个空格，别和上一个词粘成一坨。 */
export function appendPaths(prev: string, paths: string[]): string {
  const seg = atPaths(paths)
  if (!seg) return prev
  return (prev ? prev.replace(/\s*$/, ' ') : '') + seg
}

/** 一段文本切开之后的片段：普通文字，或一条被 @ 引用的路径。 */
export type AtSegment =
  | { kind: 'text'; text: string }
  | { kind: 'path'; path: string; structured?: boolean }

// 同时识别新版 @file[path=/...]（支持含空格路径）与历史旧版 @/path（空白分隔）。
const AT_PATH = /(^|\s)(?:@file\[path=(\/[^\]]+)\]|@(\/\S+))/g

/**
 * 把文本按「被 @ 引用的路径」切成片段，accept 决定哪些路径值得单独拎出来。
 */
export function splitAtPaths(text: string, accept: (path: string, structured: boolean) => boolean): AtSegment[] {
  if (!text) return []
  const out: AtSegment[] = []
  let last = 0
  const push = (s: string) => { if (s) out.push({ kind: 'text', text: s }) }
  AT_PATH.lastIndex = 0
  for (let m = AT_PATH.exec(text); m; m = AT_PATH.exec(text)) {
    const structured = m[2] !== undefined
    const path = (m[2] ?? m[3] ?? '').trim()
    if (!path || !accept(path, structured)) continue
    push(text.slice(last, m.index + m[1].length))
    out.push(structured ? { kind: 'path', path, structured: true } : { kind: 'path', path })
    last = m.index + m[0].length
  }
  push(text.slice(last))
  return out
}
