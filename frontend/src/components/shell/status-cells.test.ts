import { describe, expect, it } from 'vitest'
import {
  estimateWidth, formatValue, humanBytes, pickCells, rawSeverity, trackSustain,
  type Cell, type CellSpec, type Severity,
} from './status-cells'

const spec = (over: Partial<CellSpec> & { id: string }): CellSpec => ({
  provider: 'roam.core', kind: 'system', label: '', align: 'left',
  priority: 50, tier: 3, render: 'text', ...over,
})

const cell = (over: Partial<Cell> & { id: string }): Cell => ({
  ...spec(over as Partial<CellSpec> & { id: string }),
  val: {}, severity: 'ok', width: 100, ...over,
})

describe('阈值判等级', () => {
  const thr = { warn: 80, danger: 92 }
  it('按档位升级', () => {
    expect(rawSeverity(50, thr)).toBe('ok')
    expect(rawSeverity(80, thr)).toBe('warn')
    expect(rawSeverity(95, thr)).toBe('danger')
  })
  it('没有阈值声明就永远是 ok —— 插件不能自己说自己是红的', () => {
    expect(rawSeverity(999, undefined)).toBe('ok')
  })
  it('取不到值不算越线', () => {
    expect(rawSeverity(undefined, thr)).toBe('ok')
    expect(rawSeverity(NaN, thr)).toBe('ok')
  })
  it('invert：值越小越糟（剩余空间那类）', () => {
    expect(rawSeverity(3, { warn: 10, danger: 2, invert: true })).toBe('warn')
    expect(rawSeverity(1, { warn: 10, danger: 2, invert: true })).toBe('danger')
    expect(rawSeverity(50, { warn: 10, danger: 2, invert: true })).toBe('ok')
  })
})

describe('CPU 那条 60s 滞后', () => {
  it('刚越线不上色 —— 每次编译都黄一下，两天后没人再看这条', () => {
    let s = trackSustain(undefined, 'warn', 0, 60)
    expect(s.shown).toBe('ok')
    s = trackSustain(s, 'warn', 30_000, 60)
    expect(s.shown).toBe('ok')
  })
  it('熬满 60s 才升级', () => {
    let s = trackSustain(undefined, 'warn', 0, 60)
    s = trackSustain(s, 'warn', 60_000, 60)
    expect(s.shown).toBe('warn')
  })
  it('中途掉回 ok 就重新计时，不许攒时长', () => {
    let s = trackSustain(undefined, 'warn', 0, 60)
    s = trackSustain(s, 'ok', 50_000, 60)
    expect(s.shown).toBe('ok')
    s = trackSustain(s, 'warn', 51_000, 60)
    s = trackSustain(s, 'warn', 100_000, 60) // 距新起点才 49s
    expect(s.shown).toBe('ok')
    s = trackSustain(s, 'warn', 111_000, 60)
    expect(s.shown).toBe('warn')
  })
  it('降级立刻生效 —— 已经不烧了就别再红着', () => {
    let s: ReturnType<typeof trackSustain> | undefined
    s = trackSustain(s, 'danger', 0, 0)
    expect(s.shown).toBe('danger')
    s = trackSustain(s, 'ok', 1, 60)
    expect(s.shown).toBe('ok')
  })
  it('sustainSec=0 时立刻升级（内存、磁盘本来就是慢变量）', () => {
    const s = trackSustain(undefined, 'danger', 0, 0)
    expect(s.shown).toBe('danger')
  })
})

describe('格式化', () => {
  it('按单位出文案', () => {
    expect(formatValue({ value: 34.2 }, 'percent')).toBe('34%')
    expect(formatValue({ value: 61.7 }, 'celsius')).toBe('62°C')
    expect(formatValue({ value: 2202009 }, 'bytesPerSec')).toBe('2.1M/s')
  })
  it('插件给了 text 就用它，不再格式化', () => {
    expect(formatValue({ value: 34, text: '12.1/32G' }, 'percent')).toBe('12.1/32G')
  })
  it('过期或没值都是 --，不是 0', () => {
    // 一个停在 34% 的假数字比空白危险得多 —— 它看起来像「一切正常」
    expect(formatValue({ value: 34, stale: true }, 'percent')).toBe('--')
    expect(formatValue({}, 'percent')).toBe('--')
  })
  it('humanBytes 进位', () => {
    expect(humanBytes(1024)).toBe('1K')
    expect(humanBytes(1536)).toBe('1.5K')
    expect(humanBytes(34359738368)).toBe('32G')
  })
})

describe('估宽', () => {
  it('中日韩字按两倍宽算', () => {
    const zh = estimateWidth(spec({ id: 'a', label: '内存' }), '12.1/32G')
    const en = estimateWidth(spec({ id: 'a', label: 'ab' }), '12.1/32G')
    expect(zh).toBeGreaterThan(en)
  })
  it('gauge 比 text 宽（多一条迷你条）', () => {
    expect(estimateWidth(spec({ id: 'a', render: 'gauge' }), '34%'))
      .toBeGreaterThan(estimateWidth(spec({ id: 'a', render: 'text' }), '34%'))
  })
})

describe('窄窗折叠', () => {
  const bar = (): Cell[] => [
    cell({ id: 'core/machine', tier: 1, priority: 100, width: 120 }),
    cell({ id: 'git/branch', tier: 3, priority: 80, width: 140 }),
    cell({ id: 'hm/cpu', tier: 2, priority: 60, width: 100 }),
    cell({ id: 'hm/disk', tier: 3, priority: 50, width: 80 }),
    cell({ id: 'hm/net', tier: 4, priority: 35, width: 120 }),
    cell({ id: 'core/version', tier: 4, priority: 10, align: 'right', width: 70 }),
    cell({ id: 'editor/lang', tier: 4, priority: 60, align: 'right', width: 90 }),
  ]
  const ids = (cs: Cell[]) => cs.map((c) => c.id)

  it('够宽时一格不丢', () => {
    expect(pickCells(bar(), 2000)).toHaveLength(7)
  })
  it('先丢档 4，且右半先于左半', () => {
    const kept = ids(pickCells(bar(), 620))
    expect(kept).not.toContain('editor/lang')
    expect(kept).not.toContain('core/version')
    expect(kept).toContain('hm/net') // 同为档 4，但它在左半，比右半晚丢
  })
  it('档 1 在任何宽度下都在', () => {
    expect(ids(pickCells(bar(), 10))).toContain('core/machine')
  })
  it('告警格跳过丢弃顺序，被钉住', () => {
    const cs = bar().map((c) => (c.id === 'hm/net' ? { ...c, severity: 'danger' as Severity } : c))
    const kept = ids(pickCells(cs, 300))
    // net 本来是最先丢的档 4，红了就留下
    expect(kept).toContain('hm/net')
    expect(kept).not.toContain('git/branch')
  })
  it('告警格就地上色，不挪位 —— 宽屏窄屏都在同一个位置', () => {
    const cs = bar().map((c) => (c.id === 'hm/disk' ? { ...c, severity: 'danger' as Severity } : c))
    const wide = ids(pickCells(cs, 2000))
    const tight = ids(pickCells(cs, 300))
    expect(wide[1]).toBe('git/branch')
    // 挤到只剩几格时它仍在原来的相对位置，不会瞬移到机器格右边：
    // 触发条件一旦挂在「这一帧有没有格被丢掉」上，读数一变就来回跳。
    expect(tight.indexOf('hm/disk')).toBe(tight.length - 1)
    expect(tight[0]).toBe('core/machine')
  })
  it('同 priority 按 id 字典序，装插件的顺序不影响排布', () => {
    const a = cell({ id: 'zzz/x', priority: 50, width: 50 })
    const b = cell({ id: 'aaa/x', priority: 50, width: 50 })
    expect(ids(pickCells([a, b], 2000))).toEqual(['aaa/x', 'zzz/x'])
    expect(ids(pickCells([b, a], 2000))).toEqual(['aaa/x', 'zzz/x'])
  })
  it('左半永远排在右半前面', () => {
    const kept = ids(pickCells(bar(), 2000))
    expect(kept.indexOf('core/version')).toBeGreaterThan(kept.indexOf('hm/net'))
  })
  it('宽度单调变化时不抖：只要更宽，留下的就是超集', () => {
    // 量→删→变宽→加回来会在临界宽度上抖成无限循环，所以估宽必须是纯函数
    let prev = new Set<string>()
    for (let w = 100; w <= 1000; w += 20) {
      const now = new Set(ids(pickCells(bar(), w)))
      for (const id of prev) expect(now.has(id)).toBe(true)
      prev = now
    }
  })
})

describe('估宽宁可估大', () => {
  // 估小了那一格会被 overflow:hidden 裁掉半个字；估大只是早丢一格。
  // 这几组是 1440 桌面上真机量出来的实测宽度（见 PR 里的验收记录）。
  const measured: [Partial<CellSpec>, string, number][] = [
    [{ render: 'dot', label: '当前设备' }, '在线', 109],
    [{ render: 'gauge', label: 'CPU' }, '16%', 109],
    [{ render: 'gauge', label: '内存' }, '42%', 108],
    [{ render: 'text', label: '磁盘' }, '69%', 72],
    [{ render: 'text', label: '温度' }, '59°C', 75],
    [{ render: 'gauge', label: 'GPU' }, '0%', 103],
    [{ render: 'text', label: '网络' }, '38.5K/s', 89],
  ]
  it.each(measured)('%o %s 的估值不小于实测 %ipx', (over, text, real) => {
    expect(estimateWidth(spec({ id: 'x', ...over }), text)).toBeGreaterThanOrEqual(real)
  })
})

describe('版本号只留标签那一截', () => {
  it('剥掉 git describe 的提交计数与哈希', async () => {
    const { shortVersion } = await import('./status-system')
    // 完整串 189px，比机器格还宽，而那截哈希在状态条上一眼读不出意思
    expect(shortVersion('0.1.0-rc.2-291-gb6624ee-dirty')).toBe('v0.1.0-rc.2')
    expect(shortVersion('v1.2.3-4-gabc1234')).toBe('v1.2.3')
    expect(shortVersion('1.2.3-dirty')).toBe('v1.2.3')
  })
  it('干净的版本号原样留着', () => {
    return import('./status-system').then(({ shortVersion }) => {
      expect(shortVersion('0.4.1-go')).toBe('v0.4.1-go')
      expect(shortVersion('v2.0.0')).toBe('v2.0.0')
    })
  })
  it('每日预发布显示完整日期标签', async () => {
    const { shortVersion } = await import('./status-system')
    expect(shortVersion('dev-20261210')).toBe('dev-20261210')
    expect(shortVersion('dev-20261210-2-gabc1234')).toBe('dev-20261210')
  })
})

// 长分支名不该把右边的版本挤掉：条是一行，装不下就按档位丢格，而右半先于左半被丢。
describe('状态条：分支名截断', () => {
  const input = (branch: string) => ({
    t: (k: string) => k,
    git: { branch, ahead: 0, behind: 0, files: 0, state: '', conflicts: 0 },
  })

  it('短分支原样出', async () => {
    const { systemCells } = await import('./status-system')
    const git = systemCells(input('main') as any).find((c) => c.spec.id === 'roam.git/branch')
    expect(git?.val.text).toBe('main')
    expect(git?.val.detail).toBeUndefined()
  })

  it('长分支截断，完整名字留在 detail（title/aria 还读得到）', async () => {
    const { systemCells } = await import('./status-system')
    const long = 'fix/tabstrip-tree-and-mirror-frame'
    const git = systemCells(input(long) as any).find((c) => c.spec.id === 'roam.git/branch')
    expect(git?.val.text?.length).toBeLessThanOrEqual(24)
    expect(git?.val.text?.endsWith('…')).toBe(true)
    expect(git?.val.detail).toContain(long)
  })
})

// 直连那一格：只有真直连才上色，中转/连接中一律变暗，关了整格不出现。
// 这三条是它存在的全部意义——一个常驻黄格子会把整条状态条的可信度花掉。
describe('状态条：机器格（直连并进来之后）', () => {
  const machine = async (input: Record<string, unknown>) => {
    const { systemCells } = await import('./status-system')
    return systemCells({ t: (k: string) => k, online: true, ...input } as any).find((c) => c.spec.id === 'roam.core/machine')
  }

  it('偏好关着：还是原来那句「在线」，不提直连这回事', async () => {
    const c = await machine({ link: { state: 'disabled' } })
    expect(c?.spec.label).toBe('nav.thisDevice')
    expect(c?.val.text).toBe('workspace.online')
    expect(c?.spec.unit).toBe('ms')
  })

  it('直连：机器名和路径都进 label，延迟进 value', async () => {
    const c = await machine({ link: { state: 'connected', path: 'lan', rttMs: 12 } })
    expect(c?.spec.label).toBe('nav.thisDevice p2p.link.direct')
    expect(c?.val.text).toBe('p2p.link.rtt')
    expect(c?.spec.unit).toBe('latencyRate') // 延迟+速率那 13ch 预留，免得读数一变就推右边的格
  })

  it('有真流量才带速率；心跳那点量不写', async () => {
    const idle = await machine({ link: { state: 'connected', path: 'lan', rttMs: 1, downBps: 400 } })
    expect(idle?.val.text).toBe('p2p.link.rtt')
    const busy = await machine({ link: { state: 'connected', path: 'lan', rttMs: 1, downBps: 3 * 1024 * 1024 } })
    expect(busy?.val.text).toBe('p2p.link.rtt p2p.link.rate')
  })

  it('中转/连接中：label 说明走的是哪条路，value 还是机器那句', async () => {
    const relay = await machine({ link: { state: 'relay' } })
    expect(relay?.spec.label).toBe('nav.thisDevice p2p.link.relay')
    expect(relay?.val.text).toBe('workspace.online')
    const conn = await machine({ link: { state: 'connecting' } })
    expect(conn?.spec.label).toBe('nav.thisDevice p2p.link.connecting')
  })

  it('机器离线是红点 —— 直连没成立不算故障，机器没了才算', async () => {
    const off = await machine({ online: false, link: { state: 'relay' } })
    expect(off?.val.severity).toBe('danger')
    const direct = await machine({ link: { state: 'connected', path: 'lan' } })
    expect(direct?.val.severity).toBe('ok')
    // 直连没成立时整格不变暗：这一格首先是「机器在不在」，那件事一直成立
    expect((await machine({ link: { state: 'relay' } }))?.val.stale).toBeUndefined()
  })

  it('镜像/文件各自的路子进悬停，空闲的那条不提', async () => {
    const c = await machine({ link: { state: 'connected', path: 'lan', media: 'relay', file: 'disabled' } })
    expect(c?.val.detail).toContain('p2p.link.media')
    expect(c?.val.detail).not.toContain('p2p.link.file')
  })

  it('局域网往返不到 1ms 时直说「不到 1ms」', async () => {
    const c = await machine({ link: { state: 'connected', path: 'lan', rttMs: 0 } })
    expect(c?.val.text).toBe('p2p.link.rttSub1')
  })

  it('多机时点它去中心页；单机而直连在跑时点去设置', async () => {
    const hub = await machine({ clustered: true, node: { name: 'dev', online: true, latencyMs: 6 }, link: { state: 'connected', path: 'lan' } })
    expect(hub?.spec.onClick).toEqual({ kind: 'route', id: '#/hub' })
    const solo = await machine({ link: { state: 'connected', path: 'lan' } })
    expect(solo?.spec.onClick).toEqual({ kind: 'route', id: '#/settings/node/p2p' })
    const plain = await machine({ link: null })
    expect(plain?.spec.onClick).toBeUndefined()
  })
})
