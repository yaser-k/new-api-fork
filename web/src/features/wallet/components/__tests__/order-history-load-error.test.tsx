/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getUserBillingHistory } from '../../api'
import type { TopupRecord } from '../../types'
import { OrderHistoryList } from '../order-history-list'

vi.mock('../../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../api')>()),
  getUserBillingHistory: vi.fn(),
}))

type HistoryAnswer = Awaited<ReturnType<typeof getUserBillingHistory>>

function order(tradeNo: string): TopupRecord {
  return {
    id: 1,
    user_id: 2,
    amount: 500_000,
    money: 1,
    trade_no: tradeNo,
    payment_method: 'stripe',
    create_time: 1_750_000_000,
    status: 'pending',
  } as TopupRecord
}

function serverHolds(orders: TopupRecord[]): void {
  vi.mocked(getUserBillingHistory).mockResolvedValue({
    success: true,
    data: { items: orders, total: orders.length },
  } as HistoryAnswer)
}

async function listHasSettled(): Promise<void> {
  await waitFor(() => expect(getUserBillingHistory).toHaveBeenCalled())
  await waitFor(() =>
    expect(document.querySelector('[data-slot="skeleton"]')).toBeNull()
  )
}

function expectNoEmptyState(): void {
  expect(screen.queryByText('No billing records found')).toBeNull()
  expect(
    screen.queryByText('Your transaction history will appear here')
  ).toBeNull()
}

beforeEach(() => {
  vi.mocked(getUserBillingHistory).mockReset()
})

afterEach(() => {
  cleanup()
})

describe('order history that could not be read', () => {
  it('when the read fails, says that the orders could not be loaded instead of that there are none', async () => {
    vi.mocked(getUserBillingHistory).mockRejectedValue(
      new Error('Network Error')
    )

    render(<OrderHistoryList />)
    await listHasSettled()

    expect(
      screen.getByText('The order history could not be loaded.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
    expectNoEmptyState()
  })

  it('when the server refuses the read, says that the orders could not be loaded instead of that there are none', async () => {
    vi.mocked(getUserBillingHistory).mockResolvedValue({
      success: false,
      message: 'refused',
    } as HistoryAnswer)

    render(<OrderHistoryList />)
    await listHasSettled()

    expect(
      screen.getByText('The order history could not be loaded.')
    ).toBeVisible()
    expectNoEmptyState()
  })

  it('when the retry succeeds, lists the orders and drops the error', async () => {
    vi.mocked(getUserBillingHistory).mockRejectedValue(
      new Error('Network Error')
    )
    render(<OrderHistoryList />)
    await listHasSettled()
    const readsBefore = vi.mocked(getUserBillingHistory).mock.calls.length

    serverHolds([order('trade-after-retry')])
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('trade-after-retry')).toBeVisible()
    expect(vi.mocked(getUserBillingHistory).mock.calls).toHaveLength(
      readsBefore + 1
    )
    expect(
      screen.queryByText('The order history could not be loaded.')
    ).toBeNull()
  })

  it('when the retry finds no orders, says that there are none', async () => {
    vi.mocked(getUserBillingHistory).mockRejectedValue(
      new Error('Network Error')
    )
    render(<OrderHistoryList />)
    await listHasSettled()

    serverHolds([])
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('No billing records found')).toBeVisible()
    expect(
      screen.queryByText('The order history could not be loaded.')
    ).toBeNull()
  })
})
