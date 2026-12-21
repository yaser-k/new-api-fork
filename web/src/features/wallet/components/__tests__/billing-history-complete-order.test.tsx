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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { BillingHistoryDialog } from '../dialogs/billing-history-dialog'

const QUOTA_TEXT =
  'Are you sure you want to manually complete this order? The user will be credited with the corresponding quota.'
const PLAN_TEXT =
  'Are you sure you want to manually complete this order? The user will be granted the subscription plan the order is for.'

function pendingOrder(id: number, tradeNo: string, amount: number) {
  return {
    id,
    user_id: 2,
    amount,
    money: 10,
    trade_no: tradeNo,
    payment_method: 'bank',
    create_time: 1_750_000_000,
    status: 'pending',
  }
}

vi.mock('../../hooks/use-billing-history', () => ({
  useBillingHistory: () => ({
    // A top-up order adds its amount to the balance; a plan order has none.
    records: [
      pendingOrder(1, 'topup-order', 5),
      pendingOrder(2, 'plan-order', 0),
    ],
    total: 2,
    page: 1,
    pageSize: 10,
    keyword: '',
    loading: false,
    completing: false,
    isAdmin: true,
    handlePageChange: vi.fn(),
    handlePageSizeChange: vi.fn(),
    handleSearch: vi.fn(),
    handleCompleteOrder: vi.fn(),
  }),
}))

afterEach(cleanup)

async function askToComplete(tradeNo: string): Promise<HTMLElement> {
  render(<BillingHistoryDialog open onOpenChange={() => undefined} />)
  const row = screen.getByText(tradeNo).closest('.rounded-lg')
  expect(row).not.toBeNull()
  await userEvent.click(
    within(row as HTMLElement).getByRole('button', { name: 'Complete Order' })
  )
  return screen.findByRole('alertdialog')
}

it('tells an administrator that completing a top-up order credits quota', async () => {
  const confirmation = await askToComplete('topup-order')

  expect(confirmation).toHaveTextContent(QUOTA_TEXT)
})

it('tells an administrator that completing a plan order grants the plan, not quota', async () => {
  const confirmation = await askToComplete('plan-order')

  expect(confirmation).toHaveTextContent(PLAN_TEXT)
  expect(confirmation).not.toHaveTextContent('quota')
})
