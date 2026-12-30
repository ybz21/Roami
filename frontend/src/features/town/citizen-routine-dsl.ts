import { WORLD_SIZE, type BuildingInstance } from './types'
import {
  evaluateCitizenUtility,
  type CitizenThoughtKey,
  type CitizenUtilityDecision,
  type CitizenUtilityIntent,
  type CitySignals,
  type LocalizedThought,
  type NearbyAvailability,
} from './sim/citizen-utility-ai'

export type CalendarDayKind = 'weekday' | 'weekend' | 'holiday'

export type CitizenRole =
  | 'engineer'
  | 'doctor'
  | 'researcher'
  | 'shopkeeper'
  | 'harbor_worker'
  | 'transit_dispatcher'
  | 'freelancer'

export type CitizenAction =
  | 'sleep'
  | 'commute_work'
  | 'coffee_errand'
  | 'work'
  | 'dine'
  | 'shop'
  | 'waterfront'
  | 'leisure'
  | 'plaza'
  | 'stroll'
  | 'night_stroll'
  | 'commute_home'

export type DestSpec =
  | { type: 'home' }
  | { type: 'work' }
  | { type: 'category'; match: string; radius: number }
  | { type: 'point'; x: number; z: number }

export interface RoutineChoice {
  weight: number
  action: CitizenAction
  dest: DestSpec
}

export interface RoutineSlot {
  /** Inclusive start hour in [0, 24). When from > to, the slot wraps across midnight. */
  from: number
  /** Exclusive end hour in (0, 24]. */
  to: number
  choices: RoutineChoice[]
}

export interface CitizenAnchor {
  buildingId: string | null
  modelId: string | null
  x: number
  z: number
}

export interface CitizenLocalizedName {
  zh: string
  en: string
}

export interface CitizenProfileJSON {
  schemaVersion: 1
  id: string
  name: CitizenLocalizedName
  role: CitizenRole
  home: CitizenAnchor
  work: CitizenAnchor | null
  /** Independent schedule offset in minutes (-25..+25) so citizens do not depart in lockstep. */
  jitterMinutes: number
  schedules: Record<CalendarDayKind, RoutineSlot[]>
}

export interface CitizenTripSnapshot {
  fromX: number
  fromZ: number
  toX: number
  toZ: number
  action: CitizenAction
  destBuildingId?: string
  destModelId?: string
  calendarKind: CalendarDayKind
  startedAtHour: number
  intent?: CitizenUtilityIntent
  thoughtKey?: CitizenThoughtKey
  thought?: LocalizedThought
  intentScore?: number
  cityReactive?: boolean
}

export interface ResolvedRoutineDestination {
  x: number
  z: number
  buildingId?: string
  modelId?: string
  action: CitizenAction
  slotIndex: number
  slotFrom: number
  slotTo: number
  intent?: CitizenUtilityIntent
  thoughtKey?: CitizenThoughtKey
  thought?: LocalizedThought
  intentScore?: number
  cityReactive?: boolean
}

export interface TilePoint {
  x: number
  z: number
}

/** Serializable JSON Schema (Draft 2020-12 compatible) describing CitizenProfileJSON. */
export const CITIZEN_ROUTINE_JSON_SCHEMA = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  title: 'CitizenProfileJSON',
  type: 'object',
  required: ['schemaVersion', 'id', 'name', 'role', 'home', 'work', 'jitterMinutes', 'schedules'],
  properties: {
    schemaVersion: { const: 1 },
    id: { type: 'string', minLength: 1 },
    name: {
      type: 'object',
      required: ['zh', 'en'],
      properties: {
        zh: { type: 'string', minLength: 1 },
        en: { type: 'string', minLength: 1 },
      },
    },
    role: {
      enum: [
        'engineer',
        'doctor',
        'researcher',
        'shopkeeper',
        'harbor_worker',
        'transit_dispatcher',
        'freelancer',
      ],
    },
    home: { $ref: '#/$defs/anchor' },
    work: { oneOf: [{ $ref: '#/$defs/anchor' }, { type: 'null' }] },
    jitterMinutes: { type: 'integer', minimum: -25, maximum: 25 },
    schedules: {
      type: 'object',
      required: ['weekday', 'weekend', 'holiday'],
      properties: {
        weekday: { type: 'array', items: { $ref: '#/$defs/slot' } },
        weekend: { type: 'array', items: { $ref: '#/$defs/slot' } },
        holiday: { type: 'array', items: { $ref: '#/$defs/slot' } },
      },
    },
  },
  $defs: {
    anchor: {
      type: 'object',
      required: ['buildingId', 'modelId', 'x', 'z'],
      properties: {
        buildingId: { type: ['string', 'null'] },
        modelId: { type: ['string', 'null'] },
        x: { type: 'number', minimum: 0, maximum: WORLD_SIZE - 1 },
        z: { type: 'number', minimum: 0, maximum: WORLD_SIZE - 1 },
      },
    },
    dest: {
      oneOf: [
        { type: 'object', required: ['type'], properties: { type: { const: 'home' } } },
        { type: 'object', required: ['type'], properties: { type: { const: 'work' } } },
        {
          type: 'object',
          required: ['type', 'match', 'radius'],
          properties: {
            type: { const: 'category' },
            match: { type: 'string', minLength: 1 },
            radius: { type: 'number', minimum: 0 },
          },
        },
        {
          type: 'object',
          required: ['type', 'x', 'z'],
          properties: {
            type: { const: 'point' },
            x: { type: 'number', minimum: 0, maximum: WORLD_SIZE - 1 },
            z: { type: 'number', minimum: 0, maximum: WORLD_SIZE - 1 },
          },
        },
      ],
    },
    slot: {
      type: 'object',
      required: ['from', 'to', 'choices'],
      properties: {
        from: { type: 'number', minimum: 0, maximum: 24 },
        to: { type: 'number', minimum: 0, maximum: 24 },
        choices: {
          type: 'array',
          minItems: 1,
          items: {
            type: 'object',
            required: ['weight', 'action', 'dest'],
            properties: {
              weight: { type: 'number', exclusiveMinimum: 0 },
              action: { type: 'string', minLength: 1 },
              dest: { $ref: '#/$defs/dest' },
            },
          },
        },
      },
    },
  },
} as const

/** Recurring Gregorian statutory holidays (MM-DD). */
const FIXED_GREGORIAN_HOLIDAYS = new Set<string>([
  '01-01', // New Year's Day
  '05-01', // Labor Day
  '05-02',
  '05-03',
  '10-01', // National Day Golden Week
  '10-02',
  '10-03',
  '10-04',
  '10-05',
  '10-06',
  '10-07',
  '12-25', // Christmas Day
])

/** Year-specific lunar statutory holidays mapped to Gregorian dates (YYYY-MM-DD). */
const YEAR_SPECIFIC_HOLIDAYS = new Set<string>([
  // 2026 Spring Festival (Lunar New Year: Feb 17, 2026)
  '2026-02-15',
  '2026-02-16',
  '2026-02-17',
  '2026-02-18',
  '2026-02-19',
  '2026-02-20',
  '2026-02-21',
  '2026-02-22',
  '2026-02-23',
  // 2026 Qingming Festival
  '2026-04-04',
  '2026-04-05',
  '2026-04-06',
  // 2026 Dragon Boat Festival (5th day of 5th lunar month: Jun 19, 2026)
  '2026-06-19',
  '2026-06-20',
  '2026-06-21',
  // 2026 Mid-Autumn Festival (15th day of 8th lunar month: Sep 25, 2026)
  '2026-09-25',
  '2026-09-26',
  '2026-09-27',
])

/** Natural bilingual citizen name pool (deterministic assignment by index). */
export const CITIZEN_NAME_POOL: readonly CitizenLocalizedName[] = [
  { zh: '林知夏', en: 'Clara Lin' },
  { zh: '陈景行', en: 'Ethan Chen' },
  { zh: '苏晚晴', en: 'Maya Su' },
  { zh: '周明远', en: 'Lucas Zhou' },
  { zh: '顾清欢', en: 'Hannah Gu' },
  { zh: '陆承宇', en: 'Owen Lu' },
  { zh: '沈星河', en: 'Nora Shen' },
  { zh: '许安然', en: 'Leo Xu' },
  { zh: '叶疏桐', en: 'Grace Ye' },
  { zh: '宋嘉禾', en: 'Daniel Song' },
  { zh: '唐语汐', en: 'Chloe Tang' },
  { zh: '程云起', en: 'Mason Cheng' },
  { zh: '温书瑶', en: 'Sofia Wen' },
  { zh: '贺子墨', en: 'Julian He' },
  { zh: '秦若初', en: 'Iris Qin' },
  { zh: '谢景深', en: 'Liam Xie' },
  { zh: '白慕言', en: 'Hazel Bai' },
  { zh: '江知遥', en: 'Noah Jiang' },
  { zh: '夏未央', en: 'Ruby Xia' },
  { zh: '韩思源', en: 'Caleb Han' },
  { zh: '孟青瓷', en: 'Evelyn Meng' },
  { zh: '魏斯年', en: 'Adrian Wei' },
  { zh: '钟意浓', en: 'Stella Zhong' },
  { zh: '姜泊宁', en: 'Miles Jiang' },
  { zh: '傅南枝', en: 'Audrey Fu' },
  { zh: '杜泽川', en: 'Felix Du' },
  { zh: '薛锦书', en: 'Alice Xue' },
  { zh: '曹牧野', en: 'Theo Cao' },
  { zh: '方知许', en: 'Naomi Fang' },
  { zh: '罗予安', en: 'Arthur Luo' },
  { zh: '梁清晏', en: 'Claire Liang' },
  { zh: '高维舟', en: 'Victor Gao' },
  { zh: '郑微澜', en: 'Elena Zheng' },
  { zh: '胡见山', en: 'Simon Hu' },
  { zh: '任初雪', en: 'Lydia Ren' },
  { zh: '段临风', en: 'Max Duan' },
]

/** Pure local calendar day classifier: zero network requests. */
export function classifyLocalCalendarDay(date: Date = new Date()): CalendarDayKind {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  const mmdd = `${month}-${day}`
  const yyyymmdd = `${year}-${mmdd}`

  if (FIXED_GREGORIAN_HOLIDAYS.has(mmdd) || YEAR_SPECIFIC_HOLIDAYS.has(yyyymmdd)) {
    return 'holiday'
  }
  const dow = date.getDay()
  if (dow === 0 || dow === 6) {
    return 'weekend'
  }
  return 'weekday'
}

export function formatCitizenName(profile: Pick<CitizenProfileJSON, 'name'>, locale: string): string {
  return locale.toLowerCase().startsWith('zh') ? profile.name.zh : profile.name.en
}

export function isResidentialModel(modelId: string): boolean {
  return modelId.startsWith('residencial/')
}

export function isWorkplaceModel(modelId: string): boolean {
  if (isResidentialModel(modelId)) return false
  return (
    modelId.startsWith('comercial/')
    || modelId.startsWith('publicos/')
    || modelId.startsWith('industrial/')
    || modelId.startsWith('transporte/')
    || modelId.startsWith('beira_rio/trapiche')
    || modelId.startsWith('beira_rio/barco_pesca')
    || modelId.startsWith('energia/')
    || modelId.startsWith('agua/')
    || modelId.startsWith('residuos/')
    || modelId.startsWith('agro/')
  )
}

/** Maps a real building's modelId to the citizen's occupation. */
export function inferCitizenRoleFromModelId(modelId: string | null | undefined): CitizenRole {
  if (!modelId) return 'freelancer'

  if (modelId === 'publicos/hospital' || modelId === 'publicos/posto_saude') {
    return 'doctor'
  }
  if (
    modelId === 'publicos/universidade'
    || modelId === 'publicos/escola'
    || modelId === 'publicos/biblioteca'
    || modelId === 'publicos/centro_pesquisa'
  ) {
    return 'researcher'
  }
  if (
    modelId === 'industrial/porto'
    || modelId === 'beira_rio/trapiche'
    || modelId === 'beira_rio/barco_pesca'
  ) {
    return 'harbor_worker'
  }
  if (
    modelId === 'transporte/skyport_hub'
    || modelId === 'transporte/estacao_trem'
    || modelId === 'transporte/rodoviaria'
    || modelId === 'transporte/aeroporto'
  ) {
    return 'transit_dispatcher'
  }
  if (
    modelId === 'comercial/restaurante'
    || modelId === 'comercial/loja_simples'
    || modelId === 'comercial/loja_esquina'
    || modelId === 'comercial/mercado'
    || modelId === 'comercial/feira_livre'
    || modelId === 'comercial/shopping'
    || modelId === 'comercial/hotel'
    || modelId === 'comercial/posto_combustivel'
    || modelId === 'comercial/posto_recarga'
  ) {
    return 'shopkeeper'
  }
  if (
    modelId === 'comercial/escritorio'
    || modelId === 'comercial/galeria_salas'
    || modelId === 'comercial/banco'
    || modelId === 'comercial/predio_misto'
    || modelId === 'publicos/centro_tecnologia'
    || modelId === 'publicos/prefeitura'
    || modelId === 'publicos/bombeiros'
    || modelId === 'publicos/policia'
    || modelId.startsWith('industrial/')
    || modelId.startsWith('energia/')
    || modelId.startsWith('agua/')
    || modelId.startsWith('residuos/')
    || modelId.startsWith('agro/')
  ) {
    return 'engineer'
  }
  return 'freelancer'
}

export function isShiftRole(role: CitizenRole): boolean {
  return role === 'doctor' || role === 'transit_dispatcher'
}

export function isIndoorAction(action: CitizenAction): boolean {
  return (
    action === 'sleep'
    || action === 'work'
    || action === 'commute_work'
    || action === 'commute_home'
    || action === 'dine'
    || action === 'shop'
    || action === 'coffee_errand'
  )
}

function clampTileCoord(v: number): number {
  if (!Number.isFinite(v)) return 0
  return Math.max(0, Math.min(WORLD_SIZE - 1, Math.round(v)))
}

export function buildingCenterTile(b: BuildingInstance): TilePoint {
  return {
    x: clampTileCoord(b.x + (b.w - 1) / 2),
    z: clampTileCoord(b.z + (b.h - 1) / 2),
  }
}

export function makeAnchorFromBuilding(b: BuildingInstance): CitizenAnchor {
  const center = buildingCenterTile(b)
  return {
    buildingId: b.id,
    modelId: b.modelId,
    x: center.x,
    z: center.z,
  }
}

/** Deterministic 32-bit FNV-1a hash normalized to [0, 1). */
export function hashStringToUnit(seed: string): number {
  let h = 2166136261
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  // Extra avalanche mix so adjacent seeds decorrelate cleanly.
  h ^= h >>> 13
  h = Math.imul(h, 0x5bd1e995)
  h ^= h >>> 15
  return (h >>> 0) / 4294967296
}

export function buildSchedulesForRole(role: CitizenRole, hasWork: boolean): Record<CalendarDayKind, RoutineSlot[]> {
  const shiftWorker = hasWork && isShiftRole(role)

  const weekday: RoutineSlot[] = hasWork
    ? [
        {
          from: 6.0,
          to: 7.5,
          choices: [
            { weight: 70, action: 'sleep', dest: { type: 'home' } },
            { weight: 20, action: 'stroll', dest: { type: 'category', match: 'plaza', radius: 18 } },
            { weight: 10, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 16 } },
          ],
        },
        {
          from: 7.5,
          to: 9.0,
          choices: [
            { weight: 80, action: 'commute_work', dest: { type: 'work' } },
            { weight: 20, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 20 } },
          ],
        },
        {
          from: 9.0,
          to: 12.0,
          choices: [
            { weight: 85, action: 'work', dest: { type: 'work' } },
            { weight: 15, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 16 } },
          ],
        },
        {
          from: 12.0,
          to: 13.5,
          choices: [
            { weight: 50, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 20 } },
            { weight: 25, action: 'shop', dest: { type: 'category', match: 'market', radius: 20 } },
            { weight: 15, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 26 } },
            { weight: 10, action: 'work', dest: { type: 'work' } },
          ],
        },
        {
          from: 13.5,
          to: 18.0,
          choices: [
            { weight: 85, action: 'work', dest: { type: 'work' } },
            { weight: 15, action: 'stroll', dest: { type: 'category', match: 'plaza', radius: 16 } },
          ],
        },
        {
          from: 18.0,
          to: 21.0,
          choices: [
            { weight: 45, action: 'commute_home', dest: { type: 'home' } },
            { weight: 35, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 34 } },
            { weight: 20, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 24 } },
          ],
        },
        {
          from: 21.0,
          to: 21.5,
          choices: [
            { weight: 80, action: 'commute_home', dest: { type: 'home' } },
            { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 20 } },
            { weight: 5, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 22 } },
          ],
        },
        {
          from: 21.5,
          to: 6.0,
          choices: [
            { weight: 95, action: 'sleep', dest: { type: 'home' } },
            { weight: 5, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 22 } },
          ],
        },
      ]
    : [
        {
          from: 6.0,
          to: 9.0,
          choices: [
            { weight: 55, action: 'sleep', dest: { type: 'home' } },
            { weight: 25, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 20 } },
            { weight: 20, action: 'stroll', dest: { type: 'category', match: 'plaza', radius: 20 } },
          ],
        },
        {
          from: 9.0,
          to: 12.0,
          choices: [
            { weight: 40, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 24 } },
            { weight: 35, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 28 } },
            { weight: 25, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 24 } },
          ],
        },
        {
          from: 12.0,
          to: 13.5,
          choices: [
            { weight: 50, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 22 } },
            { weight: 25, action: 'shop', dest: { type: 'category', match: 'market', radius: 22 } },
            { weight: 15, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 26 } },
            { weight: 10, action: 'commute_home', dest: { type: 'home' } },
          ],
        },
        {
          from: 13.5,
          to: 18.0,
          choices: [
            { weight: 40, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 32 } },
            { weight: 35, action: 'shop', dest: { type: 'category', match: 'market', radius: 24 } },
            { weight: 25, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 28 } },
          ],
        },
        {
          from: 18.0,
          to: 21.0,
          choices: [
            { weight: 45, action: 'commute_home', dest: { type: 'home' } },
            { weight: 35, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 34 } },
            { weight: 20, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 24 } },
          ],
        },
        {
          from: 21.0,
          to: 21.5,
          choices: [
            { weight: 80, action: 'commute_home', dest: { type: 'home' } },
            { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 20 } },
            { weight: 5, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 22 } },
          ],
        },
        {
          from: 21.5,
          to: 6.0,
          choices: [
            { weight: 95, action: 'sleep', dest: { type: 'home' } },
            { weight: 5, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 22 } },
          ],
        },
      ]

  const weekend: RoutineSlot[] = [
    {
      from: 22.0,
      to: 9.0,
      choices: [
        { weight: 95, action: 'sleep', dest: { type: 'home' } },
        { weight: 5, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 24 } },
      ],
    },
    {
      from: 9.0,
      to: 10.5,
      choices: shiftWorker
        ? [
            { weight: 45, action: 'commute_work', dest: { type: 'work' } },
            { weight: 35, action: 'sleep', dest: { type: 'home' } },
            { weight: 20, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 20 } },
          ]
        : [
            { weight: 45, action: 'sleep', dest: { type: 'home' } },
            { weight: 30, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 22 } },
            { weight: 25, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 28 } },
          ],
    },
    {
      from: 10.5,
      to: 18.0,
      choices: shiftWorker
        ? [
            { weight: 45, action: 'work', dest: { type: 'work' } },
            { weight: 25, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 36 } },
            { weight: 15, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 30 } },
            { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 24 } },
          ]
        : hasWork
          ? [
              { weight: 35, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 38 } },
              { weight: 20, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 34 } },
              { weight: 20, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 34 } },
              { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 26 } },
              { weight: 10, action: 'work', dest: { type: 'work' } },
            ]
          : [
              { weight: 40, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 38 } },
              { weight: 25, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 34 } },
              { weight: 20, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 34 } },
              { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 26 } },
            ],
    },
    {
      from: 18.0,
      to: 22.0,
      choices: [
        { weight: 35, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 26 } },
        { weight: 35, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 34 } },
        { weight: 30, action: 'commute_home', dest: { type: 'home' } },
      ],
    },
  ]

  const holiday: RoutineSlot[] = [
    {
      from: 22.5,
      to: 9.0,
      choices: [
        { weight: 92, action: 'sleep', dest: { type: 'home' } },
        { weight: 8, action: 'night_stroll', dest: { type: 'category', match: 'plaza', radius: 28 } },
      ],
    },
    {
      from: 9.0,
      to: 11.5,
      choices: shiftWorker
        ? [
            { weight: 25, action: 'work', dest: { type: 'work' } },
            { weight: 30, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 40 } },
            { weight: 25, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 36 } },
            { weight: 20, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 26 } },
          ]
        : [
            { weight: 35, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 40 } },
            { weight: 30, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 36 } },
            { weight: 20, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 26 } },
            { weight: 15, action: 'sleep', dest: { type: 'home' } },
          ],
    },
    {
      from: 11.5,
      to: 18.5,
      choices: shiftWorker
        ? [
            { weight: 20, action: 'work', dest: { type: 'work' } },
            { weight: 30, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 44 } },
            { weight: 25, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 44 } },
            { weight: 15, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 40 } },
            { weight: 10, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 28 } },
          ]
        : [
            { weight: 30, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 44 } },
            { weight: 30, action: 'leisure', dest: { type: 'category', match: 'leisure', radius: 44 } },
            { weight: 25, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 40 } },
            { weight: 15, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 28 } },
          ],
    },
    {
      from: 18.5,
      to: 22.5,
      choices: [
        { weight: 35, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 38 } },
        { weight: 30, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 28 } },
        { weight: 20, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 36 } },
        { weight: 15, action: 'commute_home', dest: { type: 'home' } },
      ],
    },
  ]

  return { weekday, weekend, holiday }
}

export interface BuildCitizenProfileParams {
  index: number
  placements: readonly BuildingInstance[]
  sidewalkFallbackTiles?: readonly TilePoint[]
  seed?: number
}

/** Builds a complete, JSON-serializable CitizenProfileJSON bound to real town buildings. */
export function buildCitizenProfile(params: BuildCitizenProfileParams): CitizenProfileJSON {
  const { index, placements, sidewalkFallbackTiles = [], seed = 20261230 } = params
  const id = `cit_${String(index + 1).padStart(3, '0')}`
  const baseName = CITIZEN_NAME_POOL[index % CITIZEN_NAME_POOL.length]
  const cycle = Math.floor(index / CITIZEN_NAME_POOL.length)
  const name: CitizenLocalizedName = cycle === 0
    ? { zh: baseName.zh, en: baseName.en }
    : { zh: `${baseName.zh}·${cycle + 1}`, en: `${baseName.en} #${cycle + 1}` }

  const homes = placements.filter((b) => isResidentialModel(b.modelId))
  const workplaces = placements.filter((b) => isWorkplaceModel(b.modelId))

  const homeRoll = hashStringToUnit(`${seed}:${id}:home`)
  let home: CitizenAnchor
  if (homes.length > 0) {
    const picked = homes[Math.floor(homeRoll * homes.length)]
    home = makeAnchorFromBuilding(picked)
  } else if (sidewalkFallbackTiles.length > 0) {
    const tile = sidewalkFallbackTiles[Math.floor(homeRoll * sidewalkFallbackTiles.length)]
    home = { buildingId: null, modelId: null, x: clampTileCoord(tile.x), z: clampTileCoord(tile.z) }
  } else {
    home = { buildingId: null, modelId: null, x: 56, z: 56 }
  }

  // ~18% of citizens remain freelancers when workplaces exist; 100% if no workplaces exist.
  const freelanceRoll = hashStringToUnit(`${seed}:${id}:freelance`)
  let work: CitizenAnchor | null = null
  if (workplaces.length > 0 && freelanceRoll >= 0.18) {
    const workRoll = hashStringToUnit(`${seed}:${id}:work`)
    const picked = workplaces[Math.floor(workRoll * workplaces.length)]
    work = makeAnchorFromBuilding(picked)
  }

  const role = inferCitizenRoleFromModelId(work?.modelId)
  const jitterRoll = hashStringToUnit(`${seed}:${id}:jitter`)
  const jitterMinutes = Math.round(jitterRoll * 50) - 25 // [-25, +25]

  return {
    schemaVersion: 1,
    id,
    name,
    role,
    home,
    work,
    jitterMinutes,
    schedules: buildSchedulesForRole(role, work !== null),
  }
}

export function normalizeHour(hour: number): number {
  if (!Number.isFinite(hour)) return 0
  return ((hour % 24) + 24) % 24
}

export function applyCitizenJitter(worldHour: number, jitterMinutes: number): number {
  return normalizeHour(worldHour + jitterMinutes / 60)
}

export function isHourInSlot(hour: number, slot: Pick<RoutineSlot, 'from' | 'to'>): boolean {
  const h = normalizeHour(hour)
  const from = normalizeHour(slot.from)
  const to = slot.to === 24 ? 24 : normalizeHour(slot.to)
  if (from < to) {
    return h >= from && h < to
  }
  if (from > to) {
    return h >= from || h < to
  }
  return true
}

export function findActiveRoutineSlot(
  profile: CitizenProfileJSON,
  calendarKind: CalendarDayKind,
  worldHour: number,
): { slot: RoutineSlot; slotIndex: number } {
  const slots = profile.schedules[calendarKind]
  const effectiveHour = applyCitizenJitter(worldHour, profile.jitterMinutes)
  for (let i = 0; i < slots.length; i++) {
    if (isHourInSlot(effectiveHour, slots[i])) {
      return { slot: slots[i], slotIndex: i }
    }
  }
  // Safe fallback if custom schedule has a gap.
  return {
    slot: slots[0] ?? {
      from: 0,
      to: 24,
      choices: [{ weight: 100, action: 'stroll', dest: { type: 'home' } }],
    },
    slotIndex: 0,
  }
}

const CATEGORY_MATCHERS: Record<string, (modelId: string) => boolean> = {
  restaurant: (m) =>
    m === 'comercial/restaurante'
    || m === 'comercial/hotel'
    || m === 'comercial/feira_livre',
  cafe_shop: (m) =>
    m === 'comercial/loja_simples'
    || m === 'comercial/loja_esquina'
    || m === 'comercial/restaurante'
    || m === 'comercial/mercado'
    || m === 'comercial/shopping'
    || m === 'industrial/torrefacao_cafe',
  market: (m) =>
    m === 'comercial/mercado'
    || m === 'comercial/shopping'
    || m === 'comercial/feira_livre'
    || m === 'comercial/loja_esquina'
    || m === 'comercial/loja_simples',
  waterfront: (m) =>
    m === 'beira_rio/trapiche'
    || m === 'beira_rio/barco_pesca'
    || m === 'industrial/porto'
    || m === 'parques/parque_linear',
  leisure: (m) =>
    m === 'lazer/parque_diversoes'
    || m === 'lazer/estadio'
    || m === 'lazer/clube'
    || m === 'lazer/campo_varzea'
    || m === 'lazer/camping'
    || m === 'publicos/museu'
    || m === 'parques/parque'
    || m === 'parques/ecoparque',
  plaza: (m) =>
    m === 'ruas/praca'
    || m === 'publicos/monumento'
    || m === 'publicos/igreja_matriz'
    || m === 'publicos/museu'
    || m === 'comercial/shopping'
    || m === 'parques/parque'
    || m === 'parques/ecoparque'
    || m === 'lazer/parque_diversoes',
  backup_hub: (m) =>
    m === 'publicos/prefeitura'
    || m === 'publicos/hospital'
    || m === 'publicos/centro_tecnologia'
    || m === 'publicos/biblioteca'
    || m === 'transporte/skyport_hub'
    || m === 'transporte/estacao_trem'
    || m.startsWith('energia/')
    || m.startsWith('agua/'),
}

/** Precomputes town-wide destination category availability once per layout sync (O(1) per citizen tick). */
export function computeNearbyAvailability(placements: readonly BuildingInstance[]): NearbyAvailability {
  let waterfront = false
  let cafe = false
  let plaza = false
  let backupHub = false
  for (let i = 0; i < placements.length; i++) {
    const m = placements[i].modelId
    if (!waterfront && CATEGORY_MATCHERS.waterfront(m)) waterfront = true
    if (!cafe && (CATEGORY_MATCHERS.cafe_shop(m) || CATEGORY_MATCHERS.restaurant(m))) cafe = true
    if (!plaza && (CATEGORY_MATCHERS.plaza(m) || CATEGORY_MATCHERS.leisure(m))) plaza = true
    if (!backupHub && CATEGORY_MATCHERS.backup_hub(m)) backupHub = true
    if (waterfront && cafe && plaza && backupHub) break
  }
  return { waterfront, cafe, plaza, backupHub }
}

function choiceForUtilityIntent(
  intent: CitizenUtilityIntent,
  effectiveHour: number,
  hasWork: boolean,
  unitRoll: number,
): RoutineChoice {
  switch (intent) {
    case 'rest':
      return { weight: 1, action: 'sleep', dest: { type: 'home' } }
    case 'commute_home':
      return { weight: 1, action: 'commute_home', dest: { type: 'home' } }
    case 'work':
      if (!hasWork) {
        return { weight: 1, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 24 } }
      }
      return {
        weight: 1,
        action: effectiveHour >= 7.0 && effectiveHour < 9.2 ? 'commute_work' : 'work',
        dest: { type: 'work' },
      }
    case 'waterfront_stroll':
      return { weight: 1, action: 'waterfront', dest: { type: 'category', match: 'waterfront', radius: 42 } }
    case 'cafe_social': {
      const mealWindow =
        (effectiveHour >= 11.5 && effectiveHour < 13.8)
        || (effectiveHour >= 17.5 && effectiveHour < 20.5)
      if (mealWindow && unitRoll < 0.55) {
        return { weight: 1, action: 'dine', dest: { type: 'category', match: 'restaurant', radius: 28 } }
      }
      return { weight: 1, action: 'coffee_errand', dest: { type: 'category', match: 'cafe_shop', radius: 28 } }
    }
    case 'plaza_gather':
      return { weight: 1, action: 'plaza', dest: { type: 'category', match: 'plaza', radius: 40 } }
    case 'seek_backup_hub':
      return { weight: 1, action: 'plaza', dest: { type: 'category', match: 'backup_hub', radius: 48 } }
  }
}

export function matchesBuildingCategory(modelId: string, match: string): boolean {
  const matcher = CATEGORY_MATCHERS[match]
  if (matcher) return matcher(modelId)
  return modelId === match || modelId.startsWith(match) || modelId.includes(match)
}

export function pickWeightedChoice(choices: readonly RoutineChoice[], unitRoll: number): RoutineChoice {
  let total = 0
  for (const c of choices) {
    if (c.weight > 0) total += c.weight
  }
  if (total <= 0) return choices[0]
  const target = Math.max(0, Math.min(0.999999999, unitRoll)) * total
  let acc = 0
  for (const c of choices) {
    if (c.weight <= 0) continue
    acc += c.weight
    if (target < acc) return c
  }
  return choices[choices.length - 1]
}

export interface RollRoutineDestinationParams {
  profile: CitizenProfileJSON
  calendarKind: CalendarDayKind
  worldHour: number
  placements: readonly BuildingInstance[]
  sidewalkFallbackTiles?: readonly TilePoint[]
  originTile?: TilePoint
  /** Optional deterministic draw seed (e.g. day/cycle index or custom string). */
  drawSeed?: string | number
  /** Optional live city utility ratios & livability; enables Utility AI decision curves. */
  citySignals?: CitySignals
  /** Optional precomputed town category availability (avoids scanning placements per citizen). */
  nearbyAvailability?: NearbyAvailability
  /** Optional active intent for Utility AI hysteresis/inertia. */
  currentIntent?: CitizenUtilityIntent | null
  /** Optional local day-of-week (0 = Sun .. 5 = Fri .. 6 = Sat) for Friday evening surge. */
  dayOfWeek?: number
}

/**
 * Deterministically picks a weighted choice (or Utility AI intent when citySignals are provided)
 * for the citizen's active RoutineSlot and resolves its DestSpec into real 128x128 map tile coordinates.
 */
export function rollRoutineDestination(params: RollRoutineDestinationParams): ResolvedRoutineDestination {
  const {
    profile,
    calendarKind,
    worldHour,
    placements,
    sidewalkFallbackTiles = [],
    originTile,
    drawSeed = 0,
    citySignals,
    nearbyAvailability,
    currentIntent,
    dayOfWeek,
  } = params

  const { slot, slotIndex } = findActiveRoutineSlot(profile, calendarKind, worldHour)
  const choiceRoll = hashStringToUnit(`${profile.id}:${calendarKind}:${slotIndex}:${drawSeed}:choice`)
  const destRoll = hashStringToUnit(`${profile.id}:${calendarKind}:${slotIndex}:${drawSeed}:dest`)

  let utilityDecision: CitizenUtilityDecision | null = null
  let choice: RoutineChoice

  if (citySignals) {
    const effectiveHour = applyCitizenJitter(worldHour, profile.jitterMinutes)
    const nearby = nearbyAvailability ?? computeNearbyAvailability(placements)
    const numericSeed = Math.floor(
      hashStringToUnit(`${profile.id}:${calendarKind}:${slotIndex}:${drawSeed}:utility`) * 0x7fffffff,
    )
    utilityDecision = evaluateCitizenUtility({
      role: profile.role,
      hasWork: profile.work !== null,
      hour: effectiveHour,
      dayType: calendarKind,
      dayOfWeek,
      city: citySignals,
      nearby,
      currentIntent,
      seed: numericSeed,
    })
    choice = choiceForUtilityIntent(utilityDecision.intent, effectiveHour, profile.work !== null, choiceRoll)
  } else {
    choice = pickWeightedChoice(slot.choices, choiceRoll)
  }

  const refX = originTile ? originTile.x : profile.home.x
  const refZ = originTile ? originTile.z : profile.home.z

  const attachUtility = (base: ResolvedRoutineDestination): ResolvedRoutineDestination => {
    if (!utilityDecision) return base
    return {
      ...base,
      intent: utilityDecision.intent,
      thoughtKey: utilityDecision.thoughtKey,
      thought: utilityDecision.thought,
      intentScore: Number(utilityDecision.score.toFixed(3)),
      cityReactive: utilityDecision.cityReactive,
    }
  }

  const resolveAnchor = (anchor: CitizenAnchor): ResolvedRoutineDestination => attachUtility({
    x: clampTileCoord(anchor.x),
    z: clampTileCoord(anchor.z),
    buildingId: anchor.buildingId ?? undefined,
    modelId: anchor.modelId ?? undefined,
    action: choice.action,
    slotIndex,
    slotFrom: slot.from,
    slotTo: slot.to,
  })

  if (choice.dest.type === 'home') {
    return resolveAnchor(profile.home)
  }

  if (choice.dest.type === 'work') {
    if (profile.work) return resolveAnchor(profile.work)
    return resolveAnchor(profile.home)
  }

  if (choice.dest.type === 'point') {
    return attachUtility({
      x: clampTileCoord(choice.dest.x),
      z: clampTileCoord(choice.dest.z),
      action: choice.action,
      slotIndex,
      slotFrom: slot.from,
      slotTo: slot.to,
    })
  }

  // Category resolution: prefer matching buildings within radius, then anywhere in town, then sidewalk/home fallback.
  const { match, radius } = choice.dest
  const allMatches = placements.filter((b) => matchesBuildingCategory(b.modelId, match))
  const inRadius = allMatches.filter((b) => {
    const c = buildingCenterTile(b)
    return Math.hypot(c.x - refX, c.z - refZ) <= radius
  })

  const pool = inRadius.length > 0 ? inRadius : allMatches
  if (pool.length > 0) {
    const picked = pool[Math.floor(destRoll * pool.length)]
    const center = buildingCenterTile(picked)
    return attachUtility({
      x: center.x,
      z: center.z,
      buildingId: picked.id,
      modelId: picked.modelId,
      action: choice.action,
      slotIndex,
      slotFrom: slot.from,
      slotTo: slot.to,
    })
  }

  // Graceful fallback when no building of the target category exists yet.
  if (sidewalkFallbackTiles.length > 0) {
    const nearby = sidewalkFallbackTiles.filter((p) => {
      const d = Math.hypot(p.x - refX, p.z - refZ)
      return d >= 2 && d <= Math.max(radius, 18)
    })
    const tilePool = nearby.length > 0 ? nearby : sidewalkFallbackTiles
    const pickedTile = tilePool[Math.floor(destRoll * tilePool.length)]
    return attachUtility({
      x: clampTileCoord(pickedTile.x),
      z: clampTileCoord(pickedTile.z),
      action: choice.action,
      slotIndex,
      slotFrom: slot.from,
      slotTo: slot.to,
    })
  }

  return resolveAnchor(profile.home)
}

export function createTripSnapshot(params: {
  fromX: number
  fromZ: number
  resolved: ResolvedRoutineDestination
  calendarKind: CalendarDayKind
  startedAtHour: number
}): CitizenTripSnapshot {
  const snapshot: CitizenTripSnapshot = {
    fromX: clampTileCoord(params.fromX),
    fromZ: clampTileCoord(params.fromZ),
    toX: clampTileCoord(params.resolved.x),
    toZ: clampTileCoord(params.resolved.z),
    action: params.resolved.action,
    destBuildingId: params.resolved.buildingId,
    destModelId: params.resolved.modelId,
    calendarKind: params.calendarKind,
    startedAtHour: Number(normalizeHour(params.startedAtHour).toFixed(2)),
  }
  if (params.resolved.intent !== undefined) snapshot.intent = params.resolved.intent
  if (params.resolved.thoughtKey !== undefined) snapshot.thoughtKey = params.resolved.thoughtKey
  if (params.resolved.thought !== undefined) snapshot.thought = params.resolved.thought
  if (params.resolved.intentScore !== undefined) snapshot.intentScore = params.resolved.intentScore
  if (params.resolved.cityReactive !== undefined) snapshot.cityReactive = params.resolved.cityReactive
  return snapshot
}
