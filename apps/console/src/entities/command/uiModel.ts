import type {
  CommandControlDto,
  CommandDto,
  CommandStatus,
  Control,
  ControlledUnit,
  Effect,
  EvidenceGap,
  OrderKind,
} from './model'

/**
 * How command state is read on screen.
 *
 * The two axes stay labelled separately all the way to the operator: the
 * lifecycle says what we instructed and what the unit told us, the effect says
 * what the platform can observe. Nothing here collapses them into one word
 * like "성공", and no component re-derives either — both arrive judged.
 */

export const orderKindLabel: Record<OrderKind, string> = {
  HOLD: '정지',
  RESUME: '재개',
  RETURN: '복귀',
}

export const orderKindInstruction: Record<OrderKind, string> = {
  HOLD: '현재 위치에서 정지하고 대기',
  RESUME: '순찰 재개',
  RETURN: '기지로 복귀',
}

export const orderStatusLabel: Record<CommandStatus, string> = {
  REQUESTED: '요청됨',
  APPROVED: '승인됨',
  DISPATCHED: '전송됨',
  ACKNOWLEDGED: '수락됨',
  COMPLETED: '완료 보고',
  FAILED: '실패 보고',
  EXPIRED: '시한 만료',
  CANCELLED: '취소됨',
}

export const orderEffectLabel: Record<Effect, string> = {
  PENDING: '판정 대기',
  CONFIRMED: '효과 확인',
  NOT_OBSERVED: '효과 없음',
  UNKNOWN: '확인 불가',
}

export const evidenceGapLabel: Record<EvidenceGap, string> = {
  SILENT: '프레임이 도착하지 않습니다',
  STALE_POSITION: '위치가 최신이 아닙니다',
  INCOMPLETE_STREAM: '수신에 누락 구간이 있습니다',
  TOO_EARLY: '관측 시간이 더 필요합니다',
}

export type Tone = 'normal' | 'warning' | 'critical' | 'unknown' | 'neutral'

export const statusTone: Record<CommandStatus, Tone> = {
  REQUESTED: 'neutral',
  APPROVED: 'neutral',
  DISPATCHED: 'neutral',
  ACKNOWLEDGED: 'normal',
  COMPLETED: 'normal',
  FAILED: 'critical',
  EXPIRED: 'warning',
  CANCELLED: 'neutral',
}

export const effectTone: Record<Effect, Tone> = {
  PENDING: 'neutral',
  CONFIRMED: 'normal',
  NOT_OBSERVED: 'critical',
  UNKNOWN: 'unknown',
}

export const controlStateLabel: Record<Control['state'], string> = {
  FREE: '통제권 없음',
  HELD_BY_YOU: '내 통제권',
  HELD_BY_OTHER: '다른 세션',
}

/**
 * The sentence an operator reads about an order's effect.
 *
 * It never claims an order failed on evidence the platform does not have: a
 * silent unit produces "확인 불가" with the reason, which is a different fact
 * from "효과 없음".
 */
export function explainEffect(command: CommandDto): string {
  if (command.effect === 'CONFIRMED') {
    return command.kind === 'HOLD'
      ? '관측된 위치가 멈췄습니다.'
      : '관측된 위치가 지시대로 움직입니다.'
  }
  if (command.effect === 'NOT_OBSERVED') {
    return command.kind === 'HOLD'
      ? '수락했지만 위치가 계속 움직입니다.'
      : '수락했지만 지시한 변화가 관측되지 않습니다.'
  }
  if (command.evidenceGaps.length === 0) {
    return '아직 판정할 근거가 없습니다.'
  }
  return command.evidenceGaps.map((gap) => evidenceGapLabel[gap]).join(' · ')
}

/** Whether the order has ended, whatever its effect turned out to be. */
export function ended(command: CommandDto): boolean {
  return ['COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED'].includes(command.status)
}

/**
 * The line that must not be lost: an order can end while its effect stays
 * unknown, and that is neither a success nor a failure.
 */
export function endedWithoutEvidence(command: CommandDto): boolean {
  return ended(command) && command.effect === 'UNKNOWN'
}

/** What would stop an order's effect from being judged, before ordering. */
export function explainUnitEvidence(unit: ControlledUnit): string {
  if (unit.evidenceGaps.length === 0) return '관측 근거가 충분합니다.'
  return `${unit.evidenceGaps.map((gap) => evidenceGapLabel[gap]).join(' · ')} — 지금 명령하면 효과를 확인하지 못할 수 있습니다.`
}

/**
 * The countdown an operator watches.
 *
 * It uses the seconds the platform published rather than subtracting the
 * browser's clock from an expiry: a console on a skewed clock would otherwise
 * show control lapsing at the wrong moment.
 */
export function controlCountdown(control: Control): string {
  if (control.state === 'FREE') return '통제권 없음'
  const seconds = control.remainingSeconds
  if (seconds <= 0) return '만료됨'
  if (seconds < 60) return `${seconds}초 남음`
  return `${Math.floor(seconds / 60)}분 ${seconds % 60}초 남음`
}

export function formatTime(moment: string | null): string {
  if (moment === null) return '—'
  return new Date(moment).toLocaleTimeString('ko-KR')
}

/** The orders this unit would accept, as the platform decided. */
export function orderableKinds(unit: ControlledUnit): readonly OrderKind[] {
  return unit.allowedOrders
}

/** The unit's current instruction, if the platform is carrying one. */
export function orderInFlight(
  picture: CommandControlDto,
  unitId: string,
): CommandDto | undefined {
  return picture.commands.find((command) => command.unitId === unitId && !ended(command))
}

/** Orders for one unit, newest first as the platform published them. */
export function ordersFor(picture: CommandControlDto, unitId: string): readonly CommandDto[] {
  return picture.commands.filter((command) => command.unitId === unitId)
}
