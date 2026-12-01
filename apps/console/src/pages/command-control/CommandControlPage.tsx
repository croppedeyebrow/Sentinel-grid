import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import type {
  CommandControlDto,
  CommandDto,
  ControlledUnit,
  OrderKind,
} from '../../entities/command/model'
import {
  controlCountdown,
  controlStateLabel,
  effectTone,
  ended,
  endedWithoutEvidence,
  explainEffect,
  explainUnitEvidence,
  formatTime,
  orderEffectLabel,
  orderInFlight,
  orderKindInstruction,
  orderKindLabel,
  orderStatusLabel,
  ordersFor,
  statusTone,
} from '../../entities/command/uiModel'
import { refusalMessage } from '../../entities/mission/uiModel'
import { ApiRefusal } from '../../shared/api/apiError'
import {
  approveOrder,
  cancelOrder,
  getCommandControl,
  order as sendOrder,
  releaseControl,
  rememberSession,
  rememberedSession,
  startSession,
  takeControl,
} from '../../shared/api/commandControl'

/**
 * Command & Control, wired to the real service.
 *
 * The mock platform panel is gone: dispatch, acknowledgement and the unit's
 * report now happen because a gateway carried an order and a unit answered it.
 * What the screen still owes the operator is the same as in the draft — the
 * two axes kept apart, the reason an effect cannot be judged, and a refusal
 * that says what could be done instead.
 */

const orderKinds: readonly OrderKind[] = ['HOLD', 'RESUME', 'RETURN']

interface Notice {
  kind: 'ok' | 'refusal'
  text: string
}

export function CommandControlPage() {
  const client = useQueryClient()
  const [session, setSession] = useState<string | null>(() => rememberedSession())
  const [selected, setSelected] = useState<string | null>(null)
  const [notice, setNotice] = useState<Notice | null>(null)

  const query = useQuery({
    queryKey: ['command-control', session],
    queryFn: () => getCommandControl(session),
  })

  // The platform decides whether a remembered key still means anything. A
  // console that reloads after its session lapsed starts a new one rather than
  // showing an operator controls that cannot work.
  const picture = query.data
  const needsSession = picture !== undefined && picture.session === null

  const issue = useMutation({
    mutationFn: startSession,
    onSuccess: (issued) => {
      setSession(issued.key)
      void client.invalidateQueries({ queryKey: ['command-control'] })
    },
  })

  useEffect(() => {
    if (!needsSession || issue.isPending) return
    rememberSession(null)
    issue.mutate()
  }, [needsSession, issue])

  const act = useMutation({
    mutationFn: (task: () => Promise<CommandControlDto>) => task(),
    onSuccess: (next, _task, context) => {
      client.setQueryData(['command-control', session], next)
      const message = (context as { success?: string } | undefined)?.success
      setNotice(message === undefined ? null : { kind: 'ok', text: message })
    },
    onError: (error) => {
      setNotice({
        kind: 'refusal',
        text:
          error instanceof ApiRefusal && error.code !== 'UNKNOWN'
            ? refusalMessage(error.code, error.details)
            : '요청이 실패했습니다. 화면을 새로 읽고 다시 시도하세요.',
      })
    },
  })

  function run(task: () => Promise<CommandControlDto>, success?: string) {
    setNotice(null)
    act.mutate(task, { onSuccess: undefined, context: { success } } as never)
  }

  if (query.isPending) {
    return (
      <main className="state-panel" role="status">
        명령통제 화면을 불러오는 중입니다.
      </main>
    )
  }

  if (query.isError || picture === undefined) {
    return (
      <main className="state-panel state-panel--error" role="alert">
        <h1>Mission API에 연결할 수 없습니다.</h1>
        <p>{query.error instanceof Error ? query.error.message : '알 수 없는 오류입니다.'}</p>
        <button type="button" onClick={() => void query.refetch()}>
          다시 시도
        </button>
      </main>
    )
  }

  const unit =
    picture.units.find((candidate) => candidate.unitId === selected) ?? picture.units[0] ?? null
  const orders = unit === null ? [] : ordersFor(picture, unit.unitId)
  const inFlight = unit === null ? undefined : orderInFlight(picture, unit.unitId)
  const canOrder = session !== null && picture.session !== null

  return (
    <main className="shell">
      <header className="topbar">
        <div>
          <p className="eyebrow">SENTINELGRID / 명령통제</p>
          <h1>Command &amp; Control</h1>
          <p className="policy">
            통제권을 쥔 뒤 명령합니다. 효과는 관측으로 판정하며, 근거가 없으면 확인 불가로 남습니다
            (관측 {picture.observationWindowSeconds}초).
          </p>
        </div>
        <div className="topbar__meta">
          <p className="timestamp">기준 {formatTime(picture.generatedAt)}</p>
          <p className="trust-note">
            {picture.session === null ? '세션 없음' : `세션 ${picture.session.key}`}
          </p>
          <Link className="nav-link" to="/">
            운영상황도로 이동
          </Link>
        </div>
      </header>

      {notice === null ? null : (
        <section
          className={notice.kind === 'refusal' ? 'refusal' : 'notice'}
          role={notice.kind === 'refusal' ? 'alert' : 'status'}
        >
          <span>{notice.text}</span>
        </section>
      )}

      <section className="workspace">
        <aside className="unit-list" aria-label="순찰체 목록">
          {picture.units.map((candidate) => (
            <UnitRow
              key={candidate.unitId}
              unit={candidate}
              selected={unit !== null && candidate.unitId === unit.unitId}
              onSelect={() => setSelected(candidate.unitId)}
            />
          ))}
        </aside>

        <div className="control-panel">
          {unit === null ? (
            <p>표시할 순찰체가 없습니다.</p>
          ) : (
            <>
              <div className="control-panel__head">
                <h2>{unit.callsign}</h2>
                <p className="control-lease" data-testid="control-state">
                  {controlStateLabel[unit.control.state]}
                  {unit.control.state === 'FREE' ? '' : ` · ${controlCountdown(unit.control)}`}
                  {unit.control.state === 'HELD_BY_OTHER' ? ` · ${unit.control.holder ?? ''}` : ''}
                </p>
              </div>

              <p className="control-note">{explainUnitEvidence(unit)}</p>

              <div className="control-actions">
                <button
                  type="button"
                  disabled={!canOrder || act.isPending}
                  onClick={() =>
                    run(() => takeControl(unit.unitId, session as string), '통제권을 잡았습니다.')
                  }
                >
                  {unit.control.state === 'HELD_BY_YOU' ? '통제권 연장' : '통제권 잡기'}
                </button>
                <button
                  type="button"
                  disabled={!canOrder || unit.control.state !== 'HELD_BY_YOU' || act.isPending}
                  onClick={() =>
                    run(() => releaseControl(unit.unitId, session as string), '통제권을 놓았습니다.')
                  }
                >
                  놓기
                </button>
              </div>

              <div className="control-orders" aria-label="명령">
                {orderKinds.map((kind) => (
                  <button
                    key={kind}
                    type="button"
                    disabled={!canOrder || !unit.allowedOrders.includes(kind) || act.isPending}
                    title={orderKindInstruction[kind]}
                    onClick={() =>
                      run(
                        () => sendOrder({ unitId: unit.unitId, kind }, session as string),
                        `${orderKindLabel[kind]} 명령을 요청했습니다.`,
                      )
                    }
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

              <ol className="order-list" aria-label="명령 기록">
                {orders.length === 0 ? (
                  <li className="order-empty">아직 보낸 명령이 없습니다.</li>
                ) : (
                  orders.map((command) => (
                    <OrderCard
                      key={command.id}
                      command={command}
                      busy={act.isPending}
                      onApprove={() =>
                        run(
                          () => approveOrder(command.id, command.version, session as string),
                          '명령을 승인했습니다.',
                        )
                      }
                      onCancel={() =>
                        run(
                          () => cancelOrder(command.id, command.version, session as string),
                          '명령을 취소했습니다.',
                        )
                      }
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
  selected,
  onSelect,
}: {
  unit: ControlledUnit
  selected: boolean
  onSelect: () => void
}) {
  const tone =
    unit.control.state === 'HELD_BY_YOU'
      ? 'mine'
      : unit.control.state === 'HELD_BY_OTHER'
        ? 'other'
        : 'free'

  return (
    <button
      type="button"
      className={`unit-row${selected ? ' unit-row--selected' : ''}`}
      aria-label={unit.callsign}
      aria-pressed={selected}
      onClick={onSelect}
    >
      <span className="unit-row__callsign">{unit.callsign}</span>
      <span className={`unit-row__control unit-row__control--${tone}`}>
        {controlStateLabel[unit.control.state]}
      </span>
      <span className="unit-row__evidence">
        {unit.evidenceGaps.length === 0 ? '관측 근거 충분' : unit.evidenceGaps.join(' · ')}
      </span>
    </button>
  )
}

function OrderCard({
  command,
  busy,
  onApprove,
  onCancel,
}: {
  command: CommandDto
  busy: boolean
  onApprove: () => void
  onCancel: () => void
}) {
  return (
    <li className="order-card" aria-label={`${orderKindLabel[command.kind]} 명령`}>
      <div className="order-card__head">
        <strong>{orderKindLabel[command.kind]}</strong>
        <span className={`chip chip--${statusTone[command.status]}`} data-testid="order-status">
          {orderStatusLabel[command.status]}
        </span>
        <span className={`chip chip--${effectTone[command.effect]}`} data-testid="order-effect">
          {orderEffectLabel[command.effect]}
        </span>
      </div>

      <p className="order-card__effect">{explainEffect(command)}</p>

      {endedWithoutEvidence(command) ? (
        <p className="order-card__warning">
          명령은 끝났지만 효과를 확인하지 못했습니다. 성공도 실패도 아닙니다.
        </p>
      ) : null}

      <dl className="order-card__facts">
        <div>
          <dt>요청</dt>
          <dd>{formatTime(command.requestedAt)}</dd>
        </div>
        <div>
          <dt>시한</dt>
          <dd>{formatTime(command.validUntil)}</dd>
        </div>
        <div>
          <dt>전송</dt>
          <dd>{command.dispatches}회</dd>
        </div>
        <div>
          <dt>수락</dt>
          <dd>{formatTime(command.acknowledgedAt)}</dd>
        </div>
      </dl>

      {command.status === 'REQUESTED' ? (
        <button type="button" disabled={busy} onClick={onApprove}>
          승인
        </button>
      ) : null}
      {command.cancellable ? (
        <button type="button" disabled={busy} onClick={onCancel}>
          취소
        </button>
      ) : (
        !ended(command) && (
          <p className="order-card__note">
            기체가 이미 받은 명령입니다. 철회는 새 명령으로만 가능합니다.
          </p>
        )
      )}
    </li>
  )
}
