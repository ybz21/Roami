import { useEffect, useMemo, useState } from 'react'
import { api } from '../../../api'
import { useI18n } from '../../../i18n'
import {
  BotIcon,
  BoxIcon,
  CheckIcon,
  ClockIcon,
  CloseIcon,
  CoinIcon,
  CpuIcon,
  MoveIcon,
  PlusIcon,
  RoadIcon,
  SparkIcon,
  TargetIcon,
  TrashIcon,
  WarnIcon,
} from '../../../icons'
import { TownApiError } from '../api'
import { formatModelName } from '../catalog'
import type { CatalogItem, RoadKind, RotationQuarter, TownBalance, TownState } from '../types'
import { useExtrasCopy } from './extras-copy'

export type TownBlueprintOpKind =
  | 'buy'
  | 'move'
  | 'stash'
  | 'place_inventory'
  | 'road'
  | 'upgrade'
  | 'demolish'
  | string

export interface TownBlueprintOp {
  kind: TownBlueprintOpKind
  modelId?: string
  buildingId?: string
  x?: number
  z?: number
  fromX?: number
  fromZ?: number
  rot?: RotationQuarter
  tier?: number
  roadKind?: RoadKind | 'clear'
  credits?: number
  compute?: number
  note?: string
}

export interface TownBlueprintBudget {
  credits: number
  compute: number
  reputation?: number
}

export interface TownBlueprintProposal {
  id: string
  summary: string
  planner?: string
  baseVersion: number
  createdAt?: number
  /** Unix timestamp in milliseconds or seconds (normalized safely). */
  expiresAt: number
  budget: TownBlueprintBudget
  ops: TownBlueprintOp[]
  status?: 'pending' | 'approved' | 'rejected' | 'expired'
}

export function fromBackendBlueprint(raw: NonNullable<TownState['pendingBlueprints']>[number]): TownBlueprintProposal {
  const ops: TownBlueprintOp[] = (raw.ops ?? []).map((op) => ({
    kind: (op.kind === 'buy' || op.kind === 'move' || op.kind === 'stash' || op.kind === 'place_inventory' || op.kind === 'road'
      ? op.kind
      : 'buy') as TownBlueprintOpKind,
    modelId: op.modelId,
    buildingId: op.buildingId,
    x: op.x,
    z: op.z,
    rot: (op.rot === 0 || op.rot === 1 || op.rot === 2 || op.rot === 3 ? op.rot : 0) as RotationQuarter,
    label: op.label,
  }))
  return {
    id: raw.id,
    summary: raw.summary,
    planner: raw.planner || raw.author,
    baseVersion: raw.baseVersion,
    createdAt: normalizeTimestampMs(raw.createdAt),
    expiresAt: normalizeTimestampMs(raw.expiresAt),
    budget: {
      credits: raw.estimatedCredits ?? 0,
      compute: raw.estimatedCompute ?? 0,
    },
    ops,
  }
}

function unwrapBlueprintState(res: unknown): TownState {
  const payload =
    res && typeof res === 'object' && 'data' in res
      ? (res as { data: TownState | { state?: TownState } }).data
      : (res as TownState | { state?: TownState })
  if (payload && typeof payload === 'object' && 'state' in payload && payload.state) {
    return payload.state
  }
  return payload as TownState
}

function toBlueprintApiError(err: unknown): TownApiError {
  if (err instanceof TownApiError) return err
  const e = err as Error & { status?: number; apiError?: { code?: string; message?: string } }
  const status = e?.status
  const code = e?.apiError?.code || (status === 409 ? 'CONFLICT' : status === 403 ? 'LOCKED' : undefined)
  return new TownApiError(e?.message || 'TOWN_BLUEPRINT_ERROR', status, code)
}

/**
 * Approves a pending Agent blueprint proposal against the current TownState version.
 * Backend re-validates TTL, balance, occupancy, and locked buildings before committing.
 */
export async function approveTownBlueprint(id: string, version: number): Promise<TownState> {
  try {
    const res = await api('POST', `/town/blueprints/${encodeURIComponent(id)}/approve`, { version })
    return unwrapBlueprintState(res)
  } catch (err) {
    throw toBlueprintApiError(err)
  }
}

/**
 * Rejects and removes a pending Agent blueprint proposal.
 */
export async function rejectTownBlueprint(
  id: string,
  version: number,
  reason?: string,
): Promise<TownState> {
  try {
    const body = reason ? { version, reason } : { version }
    const res = await api('POST', `/town/blueprints/${encodeURIComponent(id)}/reject`, body)
    return unwrapBlueprintState(res)
  } catch (err) {
    throw toBlueprintApiError(err)
  }
}

/** Normalizes Unix seconds or milliseconds into milliseconds. */
export function normalizeTimestampMs(timestamp: number): number {
  if (!Number.isFinite(timestamp) || timestamp <= 0) return 0
  return timestamp < 1_000_000_000_000 ? timestamp * 1000 : timestamp
}

export interface BlueprintCountdown {
  expired: boolean
  remainingMs: number
  text: string
}

export function formatBlueprintCountdown(expiresAt: number, nowMs = Date.now()): BlueprintCountdown {
  const expiresMs = normalizeTimestampMs(expiresAt)
  const remainingMs = Math.max(0, expiresMs - nowMs)
  if (remainingMs <= 0) {
    return { expired: true, remainingMs: 0, text: '00:00' }
  }
  const totalSec = Math.ceil(remainingMs / 1000)
  const hours = Math.floor(totalSec / 3600)
  const minutes = Math.floor((totalSec % 3600) / 60)
  const seconds = totalSec % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  const text = hours > 0 ? `${hours}h ${pad(minutes)}m` : `${pad(minutes)}m ${pad(seconds)}s`
  return { expired: false, remainingMs, text }
}

function OpGlyph({ kind }: { kind: TownBlueprintOpKind }) {
  if (kind === 'move') return <MoveIcon size={12} />
  if (kind === 'stash' || kind === 'place_inventory') return <BoxIcon size={12} />
  if (kind === 'road') return <RoadIcon size={12} />
  if (kind === 'upgrade') return <SparkIcon size={12} />
  if (kind === 'demolish') return <TrashIcon size={12} />
  return <PlusIcon size={12} />
}

export interface TownBlueprintPanelProps {
  blueprints: TownBlueprintProposal[]
  stateVersion: number
  balance: TownBalance
  catalogMap?: Map<string, CatalogItem>
  previewingBlueprintId?: string | null
  busy?: boolean
  previewMode?: boolean
  /** Optional clock override for deterministic unit tests. */
  nowMs?: number
  onPreviewBlueprint?: (blueprint: TownBlueprintProposal | null) => void
  onApproved?: (state: TownState, blueprint: TownBlueprintProposal) => void
  onRejected?: (state: TownState, blueprint: TownBlueprintProposal) => void
  onApproveRequest?: (blueprint: TownBlueprintProposal, version: number) => Promise<TownState>
  onRejectRequest?: (blueprint: TownBlueprintProposal, version: number) => Promise<TownState>
  onClose?: () => void
}

export default function TownBlueprintPanel({
  blueprints,
  stateVersion,
  balance,
  catalogMap,
  previewingBlueprintId = null,
  busy = false,
  previewMode = false,
  nowMs,
  onPreviewBlueprint,
  onApproved,
  onRejected,
  onApproveRequest,
  onRejectRequest,
  onClose,
}: TownBlueprintPanelProps) {
  const { t, locale } = useI18n()
  const copy = useExtrasCopy()
  const [liveNowMs, setLiveNowMs] = useState<number>(() => nowMs ?? Date.now())
  const [pendingAction, setPendingAction] = useState<{ id: string; kind: 'approve' | 'reject' } | null>(null)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)

  const effectiveNowMs = nowMs ?? liveNowMs

  const hasActiveBlueprint = useMemo(
    () => blueprints.some((bp) => !formatBlueprintCountdown(bp.expiresAt, effectiveNowMs).expired),
    [blueprints, effectiveNowMs],
  )

  useEffect(() => {
    if (nowMs !== undefined || !hasActiveBlueprint) return
    const timer = window.setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return
      setLiveNowMs(Date.now())
    }, 1000)
    return () => window.clearInterval(timer)
  }, [nowMs, hasActiveBlueprint])

  const formatError = (err: unknown): string => {
    const apiErr = toBlueprintApiError(err)
    if (apiErr.status === 409 || apiErr.code === 'CONFLICT') return copy.blueprintConflictError
    if (apiErr.status === 403 || apiErr.code === 'LOCKED') return copy.blueprintLockedError
    return copy.blueprintActionFailed
  }

  const handleApprove = async (bp: TownBlueprintProposal) => {
    if (pendingAction || busy || previewMode) return
    setErrorMsg(null)
    setPendingAction({ id: bp.id, kind: 'approve' })
    try {
      const nextState = onApproveRequest
        ? await onApproveRequest(bp, stateVersion)
        : await approveTownBlueprint(bp.id, stateVersion)
      if (previewingBlueprintId === bp.id) {
        onPreviewBlueprint?.(null)
      }
      onApproved?.(nextState, bp)
    } catch (err) {
      setErrorMsg(formatError(err))
    } finally {
      setPendingAction(null)
    }
  }

  const handleReject = async (bp: TownBlueprintProposal) => {
    if (pendingAction || busy || previewMode) return
    setErrorMsg(null)
    setPendingAction({ id: bp.id, kind: 'reject' })
    try {
      const nextState = onRejectRequest
        ? await onRejectRequest(bp, stateVersion)
        : await rejectTownBlueprint(bp.id, stateVersion)
      if (previewingBlueprintId === bp.id) {
        onPreviewBlueprint?.(null)
      }
      onRejected?.(nextState, bp)
    } catch (err) {
      setErrorMsg(formatError(err))
    } finally {
      setPendingAction(null)
    }
  }

  const formatOpTarget = (op: TownBlueprintOp): string => {
    const item = op.modelId ? catalogMap?.get(op.modelId) : undefined
    const name = item ? formatModelName(item, locale) : op.modelId || op.buildingId || ''
    const hasFrom = typeof op.fromX === 'number' && typeof op.fromZ === 'number'
    const hasTo = typeof op.x === 'number' && typeof op.z === 'number'
    const coords =
      hasFrom && hasTo
        ? `(${op.fromX},${op.fromZ}) -> (${op.x},${op.z})`
        : hasTo
          ? `(${op.x},${op.z})`
          : ''
    const tierText = typeof op.tier === 'number' ? `T${op.tier}` : ''
    return [name, coords, tierText, op.note].filter(Boolean).join(' · ')
  }

  return (
    <section className="town-extras-blueprint-panel" aria-label={copy.blueprintHeading}>
      <header className="town-extras-panel-header">
        <div className="town-extras-modal-title-row">
          <BotIcon size={15} />
          <h3>{copy.blueprintHeading}</h3>
          {blueprints.length > 0 && (
            <span className="town-extras-pill accent">{copy.blueprintCount(blueprints.length)}</span>
          )}
        </div>
        {onClose && (
          <button
            type="button"
            className="town-extras-btn"
            aria-label={copy.blueprintClose}
            onClick={onClose}
          >
            <CloseIcon size={14} />
          </button>
        )}
      </header>

      {errorMsg && (
        <div className="town-extras-alert danger" role="alert">
          <WarnIcon size={14} />
          <span>{errorMsg}</span>
        </div>
      )}

      <div className="town-extras-blueprint-list">
        {blueprints.length === 0 ? (
          <div className="town-extras-empty">{copy.blueprintNoItems}</div>
        ) : (
          blueprints.map((bp) => {
            const countdown = formatBlueprintCountdown(bp.expiresAt, effectiveNowMs)
            const isExpired = countdown.expired || bp.status === 'expired'
            const lacksCredits = bp.budget.credits > balance.credits
            const lacksCompute = bp.budget.compute > balance.compute
            const affordable = !lacksCredits && !lacksCompute
            const versionDrifted = bp.baseVersion !== stateVersion
            const isPreviewing = previewingBlueprintId === bp.id
            const isApproving = pendingAction?.id === bp.id && pendingAction.kind === 'approve'
            const isRejecting = pendingAction?.id === bp.id && pendingAction.kind === 'reject'
            const rowLocked = busy || previewMode || pendingAction !== null

            return (
              <article
                key={bp.id}
                className={`town-extras-bp-card${isPreviewing ? ' previewing' : ''}${isExpired ? ' expired' : ''}`}
                data-blueprint-id={bp.id}
              >
                <div className="town-extras-bp-head">
                  <div className="town-extras-bp-title-col">
                    <h4 className="town-extras-bp-summary">{bp.summary}</h4>
                    {bp.planner && <span className="town-extras-meta">{bp.planner}</span>}
                  </div>
                  <span className={`town-extras-pill${isExpired ? ' danger' : ''}`}>
                    <ClockIcon size={11} />
                    <span>
                      {isExpired ? copy.blueprintExpired : copy.blueprintExpiresIn(countdown.text)}
                    </span>
                  </span>
                </div>

                <div className="town-extras-bp-budget">
                  <span className="town-extras-meta">{copy.blueprintBudgetLabel}</span>
                  <div className="town-extras-cost-pair">
                    <span className={`town-extras-badge${lacksCredits ? ' danger' : ''}`}>
                      <CoinIcon size={12} />
                      <span>{bp.budget.credits}</span>
                      <span>{t('town.credits')}</span>
                    </span>
                    <span className={`town-extras-badge${lacksCompute ? ' danger' : ''}`}>
                      <CpuIcon size={12} />
                      <span>{bp.budget.compute}</span>
                      <span>{t('town.compute')}</span>
                    </span>
                  </div>
                </div>

                {versionDrifted && !isExpired && (
                  <div className="town-extras-bp-note warn">
                    <WarnIcon size={12} />
                    <span>{copy.blueprintVersionDrift(bp.baseVersion, stateVersion)}</span>
                  </div>
                )}

                {!affordable && !isExpired && (
                  <div className="town-extras-bp-note danger">
                    <WarnIcon size={12} />
                    <span>{copy.blueprintInsufficientBalance}</span>
                  </div>
                )}

                <div className="town-extras-bp-ops">
                  <div className="town-extras-section-label">
                    {copy.blueprintOpsHeading(bp.ops.length)}
                  </div>
                  <ul className="town-extras-ops-list">
                    {bp.ops.map((op, idx) => (
                      <li key={`${bp.id}-op-${idx}`} className="town-extras-op-row">
                        <span className="town-extras-badge">
                          <OpGlyph kind={op.kind} />
                          <span>{copy.blueprintOpLabels[op.kind] ?? op.kind}</span>
                        </span>
                        <span className="town-extras-op-detail">{formatOpTarget(op)}</span>
                        {(typeof op.credits === 'number' && op.credits > 0) && (
                          <span className="town-extras-op-cost">
                            <CoinIcon size={11} />
                            <span>{op.credits}</span>
                          </span>
                        )}
                      </li>
                    ))}
                  </ul>
                </div>

                <div className="town-extras-bp-actions">
                  {onPreviewBlueprint && (
                    <button
                      type="button"
                      className={`town-extras-btn${isPreviewing ? ' active' : ''}`}
                      aria-pressed={isPreviewing}
                      disabled={isExpired}
                      onClick={() => onPreviewBlueprint(isPreviewing ? null : bp)}
                    >
                      <TargetIcon size={13} />
                      <span>{isPreviewing ? copy.blueprintPreviewing : copy.blueprintPreview}</span>
                    </button>
                  )}

                  <button
                    type="button"
                    className="town-extras-btn ok"
                    disabled={rowLocked || isExpired || !affordable}
                    onClick={() => void handleApprove(bp)}
                  >
                    <CheckIcon size={13} />
                    <span>{isApproving ? copy.blueprintApproving : copy.blueprintApprove}</span>
                  </button>

                  <button
                    type="button"
                    className="town-extras-btn danger"
                    disabled={rowLocked}
                    onClick={() => void handleReject(bp)}
                  >
                    <CloseIcon size={13} />
                    <span>{isRejecting ? copy.blueprintRejecting : copy.blueprintReject}</span>
                  </button>
                </div>
              </article>
            )
          })
        )}
      </div>
    </section>
  )
}
