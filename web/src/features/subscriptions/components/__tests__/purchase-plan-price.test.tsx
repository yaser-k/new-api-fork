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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import {
  useSystemConfigStore,
  type PaymentDisplayConfig,
} from '@/stores/system-config-store'

import type { PlanRecord } from '../../types'
import { SubscriptionPurchaseDialog } from '../dialogs/subscription-purchase-dialog'

// The plan costs 50 US dollars; one US dollar of balance costs 1,250.
const plan = {
  plan: {
    id: 1,
    title: 'Pro',
    price_amount: 50,
    duration_unit: 'month',
    duration_value: 1,
    enabled: true,
    total_amount: 25_000_000,
  },
} as unknown as PlanRecord

function renderDialog(payment: Partial<PaymentDisplayConfig>): void {
  useSystemConfigStore.getState().setConfig({
    payment: {
      currencyNames: {},
      planPriceByTopupPrice: false,
      topupPrice: 1_250,
      taxPercent: 0,
      ...payment,
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        userQuota={0}
      />
    </QueryClientProvider>
  )
}

function amountDue(): HTMLElement | null {
  return screen.getByText('Amount Due').nextElementSibling as HTMLElement | null
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('subscription purchase dialog amount due by the top-up price', () => {
  it('is the plan price times the top-up price with the payment currency name, and no US dollar sign', () => {
    renderDialog({
      planPriceByTopupPrice: true,
      currencyNames: { en: 'Coin' },
    })

    expect(amountDue()).toHaveTextContent(/^62,500 Coin$/)
  })

  it('switched off, is the US dollar price as before', () => {
    renderDialog({ currencyNames: { en: 'Coin' } })

    expect(amountDue()).toHaveTextContent(/^\$50\.00$/)
  })
})

function rowValue(label: string): HTMLElement | null {
  return screen.getByText(label).nextElementSibling as HTMLElement | null
}

describe('subscription purchase dialog with a payment tax', () => {
  it('shows the tax on the amount due and their total', () => {
    renderDialog({
      planPriceByTopupPrice: true,
      currencyNames: { en: 'Coin' },
      taxPercent: 10,
    })

    expect(amountDue()).toHaveTextContent(/^62,500 Coin$/)
    expect(rowValue('Tax (10%)')).toHaveTextContent(/^6,250 Coin$/)
    expect(rowValue('Total with tax')).toHaveTextContent(/^68,750 Coin$/)
  })

  it('without a tax shows the amount due alone', () => {
    renderDialog({ planPriceByTopupPrice: true, currencyNames: { en: 'Coin' } })

    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
    expect(screen.queryByText('Total with tax')).not.toBeInTheDocument()
  })
})

describe('subscription purchase dialog plan name', () => {
  it('isolates the plan title, so a title in another script keeps its own order', () => {
    renderDialog({})

    expect(screen.getByText('Pro').tagName).toBe('BDI')
  })
})
