import { useState } from 'react'
import { Link } from 'react-router-dom'
import {
  effectTone,
  ended,
  endedWithoutEvidence,
  explainEffect,
  formatTime,
  leaseCountdown,
  orderEffectLabel,
  orderKindInstruction,
  orderKindLabel,
  orderStatusLabel,
  refusalMessage,
  statusTone,
} from '../../entities/command/uiModel'
import {
  advance,
  allowedOrders,
  approveOrder,
  cancelOrder,
  cancellable,
  heldByMe,
  leaseFor,
  mockWorkspace,
  observationSeconds,
  observeUnit,
  orderInFlight,
  releaseControl,
  renewControl,
  requestOrder,
  simulateAcknowledge,
  simulateDispatch,
  simulateReport,
  takeControl,
  type ControlUnit,
  type Order,
  type OrderKind,
  type Workspace,
} from './controlWorkspace'

/**
 * Command & Control, on mock data (step 2 of the slice order).
 *
 * The screen exists before the API so the states an operator must read are
 * found here. The platform-side events — dispatch, acknowledgement, the unit's
 * report, time passing — are buttons in a panel marked as mock, because an
 * operator cannot be shown "what happens when the acknowledgement is lost"
 * unless somebody can make it happen.
 */

const orderKinds: readonly OrderKind[] = ['HOLD', 'RESUME', 'RETURN']

export function CommandControlPage() {
  const [workspace, setWorkspace] = useState<Workspace>(() => mockWorkspace())
  const [selected, setSelected] = useState<string>('u-1')

  const unit = workspace.units.find((candidate) => candidate.id === selected)
  const lease = unit === undefined ? undefined : leaseFor(workspace, unit.id)
  const mine = unit !== undefined && heldByMe(workspace, unit.id)
  const orders = workspace.orders.filter((order) => order.unitId === selected)
  const inFlight = unit === undefined ? undefined : orderInFlight(workspace, unit.id)
  const orderable = unit === undefined ? [] : allowedOrders(workspace, unit.id)

  return (
    <main className="shell">
      <header className="topbar">
        <div>
          <p className="eyebrow">SENTINELGRID / 명령통제</p>
          <h1>Command &amp; Control</h1>
          <p className="policy">
            Mock 화면입니다. 통제권·명령·효과를 분리해 읽는 방식을 먼저 정합니다.
          </p>
        </div>
        <div className="topbar__meta">
          <p className="timestamp">기준 {formatTime(workspace.now)}</p>
          <p className="trust-note">세션 {workspace.sessionKey}</p>
          <Link className="nav-link" to="/">
            운영상황도로 이동
          </Link>
        </div>
      </header>

      {workspace.refusal === null ? null : (
        <section className="refusal" role="alert">
          <strong>{workspace.refusal.code}</strong>
          <span>{refusalMessage(workspace.refusal)}</span>
        </section>
      )}

      <section className="workspace">
        <aside className="unit-list" aria-label="순찰체 목록">
          {workspace.units.map((candidate) => (
            <UnitRow
              key={candidate.id}
              unit={candidate}
              workspace={workspace}
              selected={candidate.id === selected}
              onSelect={() => setSelected(candidate.id)}
            />
          ))}
        </aside>

        <div className="control-panel">
          {unit === undefined ? (
            <p>순찰체를 선택하세요.</p>
          ) : (
            <>
              <div className="control-panel__head">
                <h2>{unit.callsign}</h2>
                <p className="control-lease">
                  {lease === undefined
                    ? '통제권 없음'
                    : `통제권 ${lease.sessionKey === workspace.sessionKey ? '보유' : lease.sessionKey} · ${leaseCountdown(lease, workspace.now)}`}
                </p>
              </div>

              <div className="control-actions">
                <button type="button" onClick={() => setWorkspace(takeControl(workspace, unit.id))}>
                  통제권 잡기
                </button>
                <button
                  type="button"
                  disabled={!mine}
                  onClick={() => setWorkspace(renewControl(workspace, unit.id))}
                >
                  연장
                </button>
                <button
                  type="button"
                  disabled={!mine}
                  onClick={() => setWorkspace(releaseControl(workspace, unit.id))}
                >
                  놓기
                </button>
              </div>

              <div className="control-orders" aria-label="명령">
                {orderKinds.map((kind) => (
                  <button
                    key={kind}
                    type="button"
                    disabled={!orderable.includes(kind)}
                    title={orderKindInstruction[kind]}
                    onClick={() => setWorkspace(requestOrder(workspace, unit.id, kind))}
                  >
                    {orderKindLabel[kind]}
                  </button>
                ))}
              </div>
              {inFlight === undefined ? null : (
                <p className="control-note">
                  진행 중인 명령이 있어 새 명령을 보낼 수 없습니다 — 어느 명령을 따르는지 알 수
                  없게 되기 때문입니다.
                </p>
              )}

              <MockPlatform
                workspace={workspace}
                unit={unit}
                order={inFlight}
                onChange={setWorkspace}
              />

              <ol className="order-list" aria-label="명령 기록">
                {orders.length === 0 ? (
                  <li className="order-empty">아직 보낸 명령이 없습니다.</li>
                ) : (
                  [...orders].reverse().map((order) => (
                    <OrderCard
                      key={order.id}
                      order={order}
                      onApprove={() => setWorkspace(approveOrder(workspace, order.id))}
                      onCancel={() => setWorkspace(cancelOrder(workspace, order.id))}
                    />
                  ))
                )}
              </ol>
            </>
          )}
        </div>
      </section>
    </main>
  )
}

function UnitRow({
  unit,
  workspace,
  selected,
  onSelect,
}: {
  unit: ControlUnit
  workspace: Workspace
  selected: boolean
  onSelect: () => void
}) {
  const lease = leaseFor(workspace, unit.id)
  const mine = lease !== undefined && lease.sessionKey === workspace.sessionKey

  return (
    <button
      type="button"
      className={`unit-row${selected ? ' unit-row--selected' : ''}`}
      aria-label={unit.callsign}
      aria-pressed={selected}
      onClick={onSelect}
    >
      <span className="unit-row__callsign">{unit.callsign}</span>
      <span className={`unit-row__control unit-row__control--${mine ? 'mine' : lease === undefined ? 'free' : 'other'}`}>
        {lease === undefined ? '통제권 없음' : mine ? '내 통제권' : '다른 세션'}
      </span>
      <span className="unit-row__evidence">
        {unit.streaming ? (unit.positionTrusted ? '관측 신뢰' : '위치 낡음') : '수신 끊김'}
      </span>
    </button>
  )
}

function OrderCard({
  order,
  onApprove,
  onCancel,
}: {
  order: Order
  onApprove: () => void
  onCancel: () => void
}) {
  return (
    <li className="order-card" aria-label={`${orderKindLabel[order.kind]} 명령`}>
      <div className="order-card__head">
        <strong>{orderKindLabel[order.kind]}</strong>
        <span className={`chip chip--${statusTone[order.status]}`} data-testid="order-status">
          {orderStatusLabel[order.status]}
        </span>
        <span className={`chip chip--${effectTone[order.effect]}`} data-testid="order-effect">
          {orderEffectLabel[order.effect]}
        </span>
      </div>

      <p className="order-card__effect">{explainEffect(order)}</p>

      {endedWithoutEvidence(order) ? (
        <p className="order-card__warning">
          명령은 끝났지만 효과를 확인하지 못했습니다. 성공도 실패도 아닙니다.
        </p>
      ) : null}

      <dl className="order-card__facts">
        <div>
          <dt>요청</dt>
          <dd>{formatTime(order.requestedAt)}</dd>
        </div>
        <div>
          <dt>시한</dt>
          <dd>{formatTime(order.validUntil)}</dd>
        </div>
        <div>
          <dt>전송</dt>
          <dd>{order.dispatches}회</dd>
        </div>
        <div>
          <dt>수락</dt>
          <dd>{order.acknowledgedAt === null ? '—' : formatTime(order.acknowledgedAt)}</dd>
        </div>
      </dl>

      {order.status === 'REQUESTED' ? (
        <button type="button" onClick={onApprove}>
          승인
        </button>
      ) : null}
      {cancellable(order) ? (
        <button type="button" onClick={onCancel}>
          취소
        </button>
      ) : (
        !ended(order) && (
          <p className="order-card__note">
            기체가 이미 받은 명령입니다. 철회는 새 명령으로만 가능합니다.
          </p>
        )
      )}
    </li>
  )
}

/**
 * The platform's side, as buttons.
 *
 * Marked as mock on screen so nobody mistakes it for an operator control. It
 * is here because the states worth designing for — a lost acknowledgement, a
 * unit that acknowledges and ignores the order, a lease lapsing mid-order —
 * cannot be seen otherwise.
 */
function MockPlatform({
  workspace,
  unit,
  order,
  onChange,
}: {
  workspace: Workspace
  unit: ControlUnit
  order: Order | undefined
  onChange: (next: Workspace) => void
}) {
  return (
    <section className="mock-platform" aria-label="플랫폼 모사">
      <p className="mock-platform__label">플랫폼 모사 (Mock)</p>
      <div className="mock-platform__actions">
        <button
          type="button"
          disabled={order === undefined}
          onClick={() => order && onChange(simulateDispatch(workspace, order.id))}
        >
          영수증에 실어 전송
        </button>
        <button
          type="button"
          disabled={order === undefined}
          onClick={() => order && onChange(simulateAcknowledge(workspace, order.id))}
        >
          기체 수락
        </button>
        <button
          type="button"
          disabled={order === undefined}
          onClick={() => order && onChange(simulateReport(workspace, order.id, 'COMPLETED'))}
        >
          완료 보고
        </button>
        <button type="button" onClick={() => onChange(advance(workspace, observationSeconds + 5))}>
          {observationSeconds + 5}초 경과
        </button>
        <button
          type="button"
          onClick={() => onChange(observeUnit(workspace, unit.id, { moving: !unit.moving }))}
        >
          {unit.moving ? '정지한 것으로 관측' : '움직이는 것으로 관측'}
        </button>
        <button
          type="button"
          onClick={() => onChange(observeUnit(workspace, unit.id, { streaming: !unit.streaming }))}
        >
          {unit.streaming ? '수신 끊김으로 관측' : '수신 복구로 관측'}
        </button>
      </div>
    </section>
  )
}
