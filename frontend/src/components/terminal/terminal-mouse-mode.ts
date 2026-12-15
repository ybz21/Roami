const MOUSE_TRACKING_MODES = new Set(['1000', '1001', '1002', '1003'])

// Tracks the remote TUI's mouse reporting state so wheel events forward directly as SGR/X10
// wheel sequences while stripping mouse-capture enable flags so xterm keeps native drag-to-select.
export type MouseMode = { on: boolean; sgr: boolean }

function noteMouseParam(mode: MouseMode, num: string, enable: boolean) {
  if (MOUSE_TRACKING_MODES.has(num)) mode.on = enable
  else if (num === '1006') mode.sgr = enable
}

// Byte-level filter (never decodes UTF-8) supporting both single (?1000h) and compound
// (?1000;1002;1006h) DEC private mode sequences.
export function stripMouseEnableBytes(buf: Uint8Array, mode: MouseMode): Uint8Array {
  let hit = false
  for (let i = 0; i + 3 < buf.length; i++) {
    if (buf[i] === 0x1b && buf[i + 1] === 0x5b && buf[i + 2] === 0x3f) {
      hit = true
      break
    }
  }
  if (!hit) return buf

  const out: number[] = []
  for (let i = 0; i < buf.length; i++) {
    if (buf[i] === 0x1b && buf[i + 1] === 0x5b && buf[i + 2] === 0x3f) {
      let j = i + 3
      let params = ''
      while (j < buf.length && ((buf[j] >= 0x30 && buf[j] <= 0x39) || buf[j] === 0x3b)) {
        params += String.fromCharCode(buf[j])
        j++
      }
      if (params.length > 0 && j < buf.length && (buf[j] === 0x68 || buf[j] === 0x6c)) {
        const enable = buf[j] === 0x68
        const parts = params.split(';')
        let strippedAny = false
        const kept: string[] = []
        for (const part of parts) {
          noteMouseParam(mode, part, enable)
          if (enable && MOUSE_TRACKING_MODES.has(part)) {
            strippedAny = true
          } else {
            kept.push(part)
          }
        }
        if (strippedAny) {
          if (kept.length > 0) {
            const rebuilt = `\x1b[?${kept.join(';')}h`
            for (let k = 0; k < rebuilt.length; k++) out.push(rebuilt.charCodeAt(k))
          }
          i = j
          continue
        }
      }
    }
    out.push(buf[i])
  }
  return new Uint8Array(out)
}

export function stripMouseEnableStr(s: string, mode: MouseMode): string {
  if (!s.includes('\x1b[?')) return s
  return s.replace(/\x1b\[\?([0-9;]+)([hl])/g, (match, params: string, hl: string) => {
    const enable = hl === 'h'
    const parts = params.split(';')
    let strippedAny = false
    const kept: string[] = []
    for (const part of parts) {
      noteMouseParam(mode, part, enable)
      if (enable && MOUSE_TRACKING_MODES.has(part)) {
        strippedAny = true
      } else {
        kept.push(part)
      }
    }
    if (!strippedAny) return match
    return kept.length > 0 ? `\x1b[?${kept.join(';')}h` : ''
  })
}
