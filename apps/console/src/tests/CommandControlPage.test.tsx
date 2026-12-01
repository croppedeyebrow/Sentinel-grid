import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { CommandControlPage } from '../pages/command-control/CommandControlPage'

/**
 * What an operator can read on the Command & Control screen. The mock platform
 * panel is used the way a reliability engineer would: to make the awkward
 * states happen on purpose.
 */

function renderPage() {
  return render(
    <MemoryRouter>
      <CommandControlPage />
    </MemoryRouter>,
  )
}

function click(name: string | RegExp) {
  fireEvent.click(screen.getByRole('button', { name }))
}

function takeControlOf(callsign: string) {
  click(callsign)
  click('통제권 잡기')
}

describe('Command & Control screen', () => {
  it('cannot order a unit before taking control', () => {
    renderPage()
    click('SG-01')

    expect(screen.getByRole('button', { name: '정지' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '복귀' })).toBeDisabled()
  })

  it('says who holds a unit and until when', () => {
    // SG-06 is held by another session in the mock, which is the first thing
    // an operator meets.
    renderPage()
    click('SG-06')
    click('통제권 잡기')

    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('CONTROL_HELD')
    expect(alert).toHaveTextContent('session-other')
  })

  it('shows an order through request, dispatch and acknowledgement', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')

    const card = screen.getByLabelText('정지 명령')
    expect(within(card).getByTestId('order-status')).toHaveTextContent('요청됨')
    expect(within(card).getByTestId('order-effect')).toHaveTextContent('판정 대기')

    fireEvent.click(within(card).getByRole('button', { name: '승인' }))
    expect(within(screen.getByLabelText('정지 명령')).getByTestId('order-status')).toHaveTextContent(
      '승인됨',
    )

    click('영수증에 실어 전송')
    expect(within(screen.getByLabelText('정지 명령')).getByTestId('order-status')).toHaveTextContent(
      '전송됨',
    )

    click('기체 수락')
    expect(within(screen.getByLabelText('정지 명령')).getByTestId('order-status')).toHaveTextContent(
      '수락됨',
    )
  })

  it('counts a repeated dispatch as one order sent twice', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')
    click('승인')
    click('영수증에 실어 전송')
    click('영수증에 실어 전송')

    expect(screen.getAllByLabelText('정지 명령')).toHaveLength(1)
    expect(screen.getByLabelText('정지 명령')).toHaveTextContent('2회')
  })

  it('refuses a second order while one is in flight, and explains why', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')

    expect(screen.getByRole('button', { name: '복귀' })).toBeDisabled()
    expect(screen.getByText(/어느 명령을 따르는지 알 수/)).toBeInTheDocument()
  })

  it('confirms a hold once the unit is observed to have stopped', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')
    click('승인')
    click('영수증에 실어 전송')
    click('기체 수락')
    click('정지한 것으로 관측')
    click(/초 경과/)

    const card = screen.getByLabelText('정지 명령')
    expect(within(card).getByTestId('order-effect')).toHaveTextContent('효과 확인')
    expect(card).toHaveTextContent('관측된 위치가 멈췄습니다')
  })

  it('keeps a silent unit unknown and says it is neither success nor failure', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')
    click('승인')
    click('영수증에 실어 전송')
    click('기체 수락')
    click('완료 보고')
    click('수신 끊김으로 관측')
    click(/초 경과/)

    const card = screen.getByLabelText('정지 명령')
    expect(within(card).getByTestId('order-status')).toHaveTextContent('완료 보고')
    expect(within(card).getByTestId('order-effect')).toHaveTextContent('확인 불가')
    expect(card).toHaveTextContent('프레임이 도착하지 않습니다')
    expect(card).toHaveTextContent('성공도 실패도 아닙니다')
  })

  it('offers no cancel once the unit has the order', () => {
    renderPage()
    takeControlOf('SG-01')
    click('정지')
    click('승인')

    const card = screen.getByLabelText('정지 명령')
    expect(within(card).getByRole('button', { name: '취소' })).toBeInTheDocument()

    click('영수증에 실어 전송')
    click('기체 수락')

    const sent = screen.getByLabelText('정지 명령')
    expect(within(sent).queryByRole('button', { name: '취소' })).not.toBeInTheDocument()
    expect(sent).toHaveTextContent('철회는 새 명령으로만')
  })

  it('shows the lease running out', () => {
    renderPage()
    takeControlOf('SG-01')

    expect(screen.getByText(/통제권 보유/)).toHaveTextContent('남음')
  })
})
