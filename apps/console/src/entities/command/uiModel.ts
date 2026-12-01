import type {
  EvidenceGap,
  Lease,
  Order,
  OrderEffect,
  OrderKind,
  OrderStatus,
  Refusal,
} from '../../pages/command-control/controlWorkspace'

/**
 * How command state is read on screen.
 *
 * The two axes stay labelled separately all the way to the operator: the
 * lifecycle says what we were told, the effect says what we can see. No
 * component re-derives either, and nothing collapses them into one word like
 * "성공".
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

export const orderStatusLabel: Record<OrderStatus, string> = {
  REQUESTED: '요청됨',
  APPROVED: '승인됨',
  DISPATCHED: '전송됨',
  ACKNOWLEDGED: '수락됨',
  COMPLETED: '완료 보고',
  FAILED: '실패 보고',
  EXPIRED: '시한 만료',
  CANCELLED: '취소됨',
}

export const orderEffectLabel: Record<OrderEffect, string> = {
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

export const statusTone: Record<OrderStatus, Tone> = {
  REQUESTED: 'neutral',
  APPROVED: 'neutral',
  DISPATCHED: 'neutral',
  ACKNOWLEDGED: 'normal',
  COMPLETED: 'normal',
  FAILED: 'critical',
  EXPIRED: 'warning',
  CANCELLED: 'neutral',
}

export const effectTone: Record<OrderEffect, Tone> = {
  PENDING: 'neutral',
  CONFIRMED: 'normal',
  NOT_OBSERVED: 'critical',
  UNKNOWN: 'unknown',
}

/**
 * The sentence an operator reads about an order's effect.
 *
 * It never says an order failed on evidence the platform does not have: a
 * silent unit produces "확인 불가" with the reason, which is a different fact
 * from "효과 없음".
 */
export function explainEffect(order: Order): string {
  if (order.effect === 'CONFIRMED') {
    return order.kind === 'HOLD'
      ? '관측된 위치가 멈췄습니다.'
      : '관측된 위치가 지시대로 움직입니다.'
  }
  if (order.effect === 'NOT_OBSERVED') {
    return order.kind === 'HOLD'
      ? '수락했지만 위치가 계속 움직입니다.'
      : '수락했지만 지시한 변화가 관측되지 않습니다.'
  }
  if (order.evidenceGaps.length === 0) {
    return '아직 판정할 근거가 없습니다.'
  }
  return order.evidenceGaps.map((gap) => evidenceGapLabel[gap]).join(' · ')
}

/** Whether the order has ended, whatever its effect turned out to be. */
export function ended(order: Order): boolean {
  return ['COMPLETED', 'FAILED', 'EXPIRED', 'CANCELLED'].includes(order.status)
}

/**
 * The one line that must not be lost: an order can end while its effect stays
 * unknown, and that is neither a success nor a failure.
 */
export function endedWithoutEvidence(order: Order): boolean {
  return ended(order) && order.effect === 'UNKNOWN'
}

export function refusalMessage(refusal: Refusal): string {
  switch (refusal.code) {
    case 'CONTROL_HELD':
      return `다른 세션이 통제권을 쥐고 있습니다 (${refusal.details.heldBy ?? '알 수 없음'}, ${
        refusal.details.until === undefined ? '만료 시각 미상' : formatTime(refusal.details.until)
      }까지).`
    case 'CONTROL_NOT_HELD':
      return '이 순찰체의 통제권을 쥐고 있지 않습니다.'
    case 'LEASE_EXPIRED':
      return '통제권이 만료됐습니다. 다시 잡아야 명령할 수 있습니다.'
    case 'ORDER_IN_FLIGHT':
      return '아직 끝나지 않은 명령이 있습니다. 어느 명령을 따르는지 알 수 없게 되므로 한 번에 하나만 보냅니다.'
    case 'ORDER_NOT_CANCELLABLE':
      return '이미 기체가 받은 명령은 취소가 아니라 새 명령으로 바꿔야 합니다.'
    case 'ORDER_ENDED':
      return '이 명령은 이미 끝났습니다. 화면이 낡았으니 다시 읽고 판단하세요.'
    case 'NOT_ORDERABLE':
      return '지금 이 순찰체에 보낼 수 있는 명령이 아닙니다.'
    case 'STALE_VERSION':
      return '다른 변경이 먼저 반영됐습니다. 화면을 새로 읽고 다시 시도하세요.'
    default:
      return '요청이 거부됐습니다.'
  }
}

export function formatTime(moment: string): string {
  return new Date(moment).toLocaleTimeString('ko-KR')
}

/** The countdown an operator watches, as a short label. */
export function leaseCountdown(lease: Lease, now: string): string {
  const seconds = Math.round(
    (new Date(lease.expiresAt).getTime() - new Date(now).getTime()) / 1000,
  )
  if (seconds <= 0) return '만료됨'
  if (seconds < 60) return `${seconds}초 남음`
  return `${Math.floor(seconds / 60)}분 ${seconds % 60}초 남음`
}
