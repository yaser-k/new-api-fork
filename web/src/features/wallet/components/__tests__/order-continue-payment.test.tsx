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

import { mapStatusDataToConfig } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { getUserBillingHistory } from '../../api'
import type { OrderPayment, TopupRecord } from '../../types'
import { OrderHistoryList } from '../order-history-list'

vi.mock('../../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../api')>()),
  getUserBillingHistory: vi.fn(),
}))

const CONTINUE = 'https://pay.example.com/continue?order=order-1'
const RECEIPT = 'https://pay.example.com/receipt?token=abc'

function order(
  status: TopupRecord['status'],
  payment?: OrderPayment
): TopupRecord {
  return {
    id: 1,
    user_id: 2,
    amount: 50,
    money: 1_454_000,
    trade_no: 'order-1',
    payment_method: 'bank',
    create_time: 1_750_000_000,
    status,
    payment,
  }
}

/** Draws the order history of a site with `status` holding the one order. */
async function showOrder(
  record: TopupRecord,
  status: Record<string, unknown> = {}
): Promise<void> {
  useSystemConfigStore.getState().setConfig(
    mapStatusDataToConfig({
      quota_display_type: 'TOKENS',
      quota_per_unit: 500_000,
      payment_currency_names: { en: 'Coin' },
      ...status,
    })
  )
  vi.mocked(getUserBillingHistory).mockResolvedValue({
    success: true,
    data: { items: [record], total: 1 },
  } as Awaited<ReturnType<typeof getUserBillingHistory>>)
  render(<OrderHistoryList />)
  await screen.findByText('order-1')
}

function continueLink(): HTMLElement | null {
  return screen.queryByRole('link', { name: 'Continue payment' })
}

beforeEach(() => {
  vi.mocked(getUserBillingHistory).mockReset()
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('an order is not offered to be continued', () => {
  it('when the payment provider gave no address for it', async () => {
    await showOrder(order('pending', { state: 'unpaid' }))

    expect(screen.getByText('Not paid')).toBeVisible()
    expect(continueLink()).toBeNull()
  })

  it.each(['unpaid', 'failed'] as const)(
    'when it is completed here, though its payment is %s with an address',
    async (state) => {
      await showOrder(order('success', { state, continue_url: CONTINUE }))

      expect(screen.getByText('Success')).toBeVisible()
      expect(continueLink()).toBeNull()
    }
  )

  // The gateway completes an order only while it is pending here.
  it.each([
    ['expired', 'Expired'],
    ['failed', 'Payment failed'],
  ] as const)(
    'when it is %s here, though its payment is unpaid with an address',
    async (status, badge) => {
      await showOrder(
        order(status, { state: 'unpaid', continue_url: CONTINUE })
      )

      expect(screen.getByText(badge)).toBeVisible()
      expect(continueLink()).toBeNull()
    }
  )

  it.each(['paid', 'processing', 'refunded'] as const)(
    'when its payment is %s, though the answer carries an address',
    async (state) => {
      await showOrder(order('pending', { state, continue_url: CONTINUE }))

      expect(continueLink()).toBeNull()
    }
  )
})

describe('an order that can still be paid', () => {
  it.each([
    ['unpaid', 'Not paid'],
    ['failed', 'Payment failed'],
  ] as const)(
    'whose payment is %s is offered to be continued at the address of the provider, in a new tab',
    async (state, badge) => {
      await showOrder(order('pending', { state, continue_url: CONTINUE }))

      expect(screen.getByText(badge)).toBeVisible()
      const link = continueLink()
      expect(link).toHaveAttribute('href', CONTINUE)
      expect(link).toHaveAttribute('target', '_blank')
      expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    }
  )

  it('is continued in the same window on a site that keeps Epay payments there', async () => {
    await showOrder(
      order('pending', { state: 'unpaid', continue_url: CONTINUE }),
      { epay_same_window: true }
    )

    const link = continueLink()
    expect(link).toHaveAttribute('href', CONTINUE)
    expect(link).not.toHaveAttribute('target')
  })

  it('shows a whole card for an answer that holds only the state and the address', async () => {
    await showOrder(
      order('pending', { state: 'unpaid', continue_url: CONTINUE })
    )

    expect(screen.getByText('Not paid')).toBeVisible()
    expect(screen.getAllByRole('term').map((term) => term.textContent)).toEqual(
      ['Payment Method', 'Price']
    )
    expect(screen.queryByText(/The payment was not completed/)).toBeNull()
    expect(screen.getAllByRole('link')).toEqual([continueLink()])
  })

  it('names continuing before the receipt', async () => {
    await showOrder(
      order('pending', {
        state: 'failed',
        continue_url: CONTINUE,
        receipt_url: RECEIPT,
      })
    )

    expect(screen.getAllByRole('link').map((link) => link.textContent)).toEqual(
      ['Continue payment', 'View receipt']
    )
  })
})
