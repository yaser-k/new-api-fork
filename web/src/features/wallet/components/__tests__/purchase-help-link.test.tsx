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
  DEFAULT_PAYMENT_DISPLAY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { RechargeFormCard } from '../recharge-form-card'
import { SubscriptionPlansCard } from '../subscription-plans-card'

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => ({
    success: true,
    data: [
      {
        plan: {
          id: 1,
          title: 'Monthly',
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

const LINK = 'https://docs.example.com/buying'

function setHelpLink(helpLink: string): void {
  useSystemConfigStore.getState().setConfig({
    payment: { ...DEFAULT_PAYMENT_DISPLAY_CONFIG, helpLink },
  })
}

function renderTopUpCard(onOpenBilling?: () => void): void {
  render(
    <RechargeFormCard
      topupInfo={{
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [{ name: 'Example Pay', type: 'example', min_topup: 0 }],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [10],
        discount: {},
      }}
      presetAmounts={[{ value: 10 }]}
      selectedPreset={null}
      topupAmount={10}
      paymentAmount={10}
      calculating={false}
      paymentLoading={null}
      redemptionCode=''
      redeeming={false}
      onSelectPreset={vi.fn()}
      onTopupAmountChange={vi.fn()}
      onPaymentMethodSelect={vi.fn()}
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
      onOpenBilling={onOpenBilling}
    />
  )
}

function renderPlansCard(): void {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPlansCard topupInfo={null} />
    </QueryClientProvider>
  )
}

/** The help link inside the header of the card with this title. */
function helpLinkBeside(title: string): HTMLElement | null {
  const header = screen
    .getByText(title)
    .closest<HTMLElement>('[data-slot=card-header]')
  expect(header).not.toBeNull()
  return (
    Array.from(header?.querySelectorAll('a') ?? []).find(
      (link) => link.textContent === 'How purchasing works'
    ) ?? null
  )
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('purchase help link', () => {
  it('stands beside the title of the top-up form, next to the order history, and opens in a new tab', () => {
    setHelpLink(LINK)
    renderTopUpCard(vi.fn())

    const link = helpLinkBeside('Add Funds')
    expect(link).toHaveAttribute('href', LINK)
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link).toHaveClass('text-muted-foreground', 'text-xs')
    expect(screen.getByRole('button', { name: 'Order History' })).toBeVisible()
  })

  it('stands beside the title of the top-up form that has no order history', () => {
    setHelpLink(LINK)
    renderTopUpCard()

    expect(helpLinkBeside('Add Funds')).toHaveAttribute('href', LINK)
  })

  it('stands beside the title of the plans', async () => {
    setHelpLink('/docs/buying')
    renderPlansCard()

    await screen.findByText('Monthly')
    expect(helpLinkBeside('Subscription Plans')).toHaveAttribute(
      'href',
      '/docs/buying'
    )
  })

  it('is not shown when the site has none', async () => {
    renderTopUpCard(vi.fn())
    renderPlansCard()

    await screen.findByText('Monthly')
    expect(helpLinkBeside('Add Funds')).toBeNull()
    expect(helpLinkBeside('Subscription Plans')).toBeNull()
    expect(screen.queryByText('How purchasing works')).not.toBeInTheDocument()
  })
})
