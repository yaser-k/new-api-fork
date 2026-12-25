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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  useSystemConfigStore,
  type PaymentDisplayConfig,
} from '@/stores/system-config-store'

import { SubscriptionPlansCard } from '../subscription-plans-card'

// The plan costs 50 US dollars; one US dollar of balance costs 1,250.
vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => ({
    success: true,
    data: [
      {
        plan: {
          id: 1,
          title: 'Pro',
          price_amount: 50,
          duration_unit: 'month',
          duration_value: 1,
          enabled: true,
        },
      },
    ],
  }),
  getSelfSubscriptionFull: async () => ({
    success: true,
    data: { billing_preference: 'subscription_first', subscriptions: [] },
  }),
  updateBillingPreference: async () => ({ success: true }),
}))

function renderCard(payment: Partial<PaymentDisplayConfig>): HTMLElement {
  useSystemConfigStore.getState().setConfig({
    payment: {
      currencyNames: {},
      planPriceByTopupPrice: false,
      topupPrice: 1_250,
      taxPercent: 0,
      ...payment,
    },
  })
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPlansCard topupInfo={null} />
    </QueryClientProvider>
  ).container
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('wallet plan card price by the top-up price', () => {
  it('shows the plan price times the top-up price with the payment currency name, and no US dollar sign', async () => {
    const card = renderCard({
      planPriceByTopupPrice: true,
      currencyNames: { en: 'Coin' },
    })

    expect(await screen.findByText('62,500 Coin')).toBeVisible()
    expect(card).not.toHaveTextContent('$')
  })

  it('without a payment currency name shows the whole number alone', async () => {
    const card = renderCard({ planPriceByTopupPrice: true })

    expect(await screen.findByText('62,500')).toBeVisible()
    expect(card).not.toHaveTextContent('$')
  })

  it('rounds the price to a whole number', async () => {
    renderCard({ planPriceByTopupPrice: true, topupPrice: 1_250.456 })

    expect(await screen.findByText('62,523')).toBeVisible()
  })

  it('switched off, keeps the US dollar price whatever the payment currency name', async () => {
    renderCard({ currencyNames: { en: 'Coin' } })

    expect(await screen.findByText('$50.00')).toBeVisible()
  })
})
