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
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  DEFAULT_PAYMENT_DISPLAY_CONFIG,
  useSystemConfigStore,
  type CurrencyConfig,
  type PaymentDisplayConfig,
} from '@/stores/system-config-store'

import { BillingHistoryDialog } from '../dialogs/billing-history-dialog'

// A pack row holds the US dollars of quota bought and what was paid for it. A plan row
// holds no quota and the plan's price in US dollars, as its order does.
const PACK_ROW = {
  id: 1,
  user_id: 2,
  amount: 5,
  money: 143_750,
  trade_no: 'pack-order',
  payment_method: 'bank',
  create_time: 1_750_000_000,
  status: 'pending',
}
// A card payment is charged in the card provider's currency, not the site's.
const CARD_ROW = {
  id: 3,
  user_id: 2,
  amount: 10,
  money: 12.5,
  trade_no: 'card-order',
  payment_method: 'stripe',
  create_time: 1_750_000_000,
  status: 'success',
}
const PLAN_ROW = {
  id: 2,
  user_id: 2,
  amount: 0,
  money: 50,
  trade_no: 'plan-order',
  payment_method: 'bank',
  create_time: 1_750_000_000,
  status: 'pending',
}
// A plan order keeps the top-up price of the day it was placed.
const PRICED_PLAN_ROW = {
  id: 4,
  user_id: 2,
  amount: 0,
  money: 50,
  topup_price: 20_000,
  trade_no: 'priced-plan-order',
  payment_method: 'bank',
  create_time: 1_750_000_000,
  status: 'success',
}

vi.mock('../../hooks/use-billing-history', () => ({
  useBillingHistory: () => ({
    records: [PACK_ROW, PLAN_ROW, CARD_ROW, PRICED_PLAN_ROW],
    total: 4,
    page: 1,
    pageSize: 10,
    keyword: '',
    loading: false,
    completing: false,
    isAdmin: false,
    handlePageChange: vi.fn(),
    handlePageSizeChange: vi.fn(),
    handleSearch: vi.fn(),
    handleCompleteOrder: vi.fn(),
  }),
}))

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

function showSite(
  currency: Partial<CurrencyConfig>,
  payment: Partial<PaymentDisplayConfig>
): void {
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, ...currency },
    payment: { ...DEFAULT_PAYMENT_DISPLAY_CONFIG, ...payment },
  })
}

/** The figures of one row, by their labels. */
function rowFigures(tradeNo: string): Record<string, string> {
  const row = screen.getByText(tradeNo).closest('.rounded-lg') as HTMLElement
  const figures: Record<string, string> = {}
  for (const label of row.querySelectorAll('label')) {
    figures[label.textContent ?? ''] =
      label.nextElementSibling?.textContent ?? ''
  }
  return figures
}

describe('order history rows of packs and plans', () => {
  // A pack paid through the site's payment gateway is paid in the site's
  // payment currency, which a plan row is written in too.
  it('on a site that counts quota and prices plans in its payment currency, writes a plan row as the plan card prices it', () => {
    showSite(
      { quotaDisplayType: 'TOKENS', quotaPerUnit: 500_000 },
      {
        planPriceByTopupPrice: true,
        topupPrice: 28_750,
        currencyNames: { en: 'Coin' },
      }
    )
    render(<BillingHistoryDialog open onOpenChange={() => undefined} />)

    expect(rowFigures('pack-order')).toMatchObject({
      Amount: '2,500,000',
      Payment: '143,750 Coin',
    })
    expect(rowFigures('card-order')).toMatchObject({ Payment: '12.5' })
    expect(rowFigures('plan-order')).toMatchObject({
      Amount: 'Subscription',
      Payment: '1,437,500 Coin',
    })
  })

  it("writes a plan row with the top-up price of the day the order was placed, not today's", () => {
    showSite(
      { quotaDisplayType: 'TOKENS', quotaPerUnit: 500_000 },
      {
        planPriceByTopupPrice: true,
        topupPrice: 28_750,
        currencyNames: { en: 'Coin' },
      }
    )
    render(<BillingHistoryDialog open onOpenChange={() => undefined} />)

    expect(rowFigures('priced-plan-order')).toMatchObject({
      Amount: 'Subscription',
      Payment: '1,000,000 Coin',
    })
  })

  it('on a site that prices plans in US dollars, writes a plan row in US dollars', () => {
    showSite({ quotaDisplayType: 'USD' }, {})
    render(<BillingHistoryDialog open onOpenChange={() => undefined} />)

    expect(rowFigures('pack-order')).toMatchObject({
      Amount: '$5',
      Payment: '143,750',
    })
    expect(rowFigures('card-order')).toMatchObject({ Payment: '12.5' })
    expect(rowFigures('plan-order')).toMatchObject({
      Amount: 'Subscription',
      Payment: '$50.00',
    })
    expect(rowFigures('priced-plan-order')).toMatchObject({
      Payment: '$50.00',
    })
  })
})
