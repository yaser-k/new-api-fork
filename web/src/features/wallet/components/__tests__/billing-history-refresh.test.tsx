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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { getUserBillingHistory } from '../../api'
import type { TopupRecord } from '../../types'
import { OrderHistoryList } from '../order-history-list'

vi.mock('../../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../api')>()),
  getUserBillingHistory: vi.fn(),
}))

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
  } as Awaited<ReturnType<typeof getUserBillingHistory>>)
}

beforeEach(() => {
  vi.mocked(getUserBillingHistory).mockReset()
})

afterEach(() => {
  cleanup()
})

describe('order history contents', () => {
  it('opened after an order was made on another page, lists that order', async () => {
    serverHolds([order('trade-old')])
    const view = render(<OrderHistoryList />)
    expect(await screen.findByText('trade-old')).toBeVisible()

    view.unmount()
    serverHolds([order('trade-new')])
    render(<OrderHistoryList />)

    expect(await screen.findByText('trade-new')).toBeVisible()
    expect(screen.queryByText('trade-old')).toBeNull()
  })
})
