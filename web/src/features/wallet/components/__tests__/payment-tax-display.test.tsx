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
import { act, cleanup, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type PaymentDisplayConfig,
} from '@/stores/system-config-store'

import { PaymentConfirmDialog } from '../dialogs/payment-confirm-dialog'
import { RechargeFormCard } from '../recharge-form-card'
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

// A site that counts balance in quota: one US dollar of balance is 500,000
// quota and costs 1,250 Coin to top up.
function useSite(payment: Partial<PaymentDisplayConfig>): void {
  useSystemConfigStore.getState().setConfig({
    siteCurrency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: 500_000,
    },
    payment: {
      currencyNames: { en: 'Coin' },
      planPriceByTopupPrice: true,
      topupPrice: 1_250,
      taxPercent: 0,
      ...payment,
    },
  })
}

function renderForm(calculating = false): void {
  render(
    <RechargeFormCard
      topupInfo={{
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [{ name: 'Alipay', type: 'alipay', min_topup: 0 }],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [2_500_000],
        discount: {},
      }}
      presetAmounts={[{ value: 2_500_000 }]}
      selectedPreset={null}
      topupAmount={2_500_000}
      paymentAmount={6_250}
      calculating={calculating}
      paymentLoading={null}
      redemptionCode=''
      redeeming={false}
      priceRatio={1_250}
      onSelectPreset={vi.fn()}
      onTopupAmountChange={vi.fn()}
      onPaymentMethodSelect={vi.fn()}
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
    />
  )
}

function renderConfirm(calculating = false): void {
  render(
    <PaymentConfirmDialog
      open
      onOpenChange={vi.fn()}
      onConfirm={vi.fn()}
      topupAmount={2_500_000}
      paymentAmount={6_250}
      paymentMethod={{ name: 'Alipay', type: 'alipay' }}
      calculating={calculating}
      processing={false}
      priceRatio={1_250}
    />
  )
}

function renderPlans(): void {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPlansCard topupInfo={null} />
    </QueryClientProvider>
  )
}

function rowValue(label: string): HTMLElement | null {
  return screen.getByText(label).nextElementSibling as HTMLElement | null
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(async () => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  await i18next.changeLanguage('en')
})

describe('top-up form with a payment tax', () => {
  it('shows the amount, the tax on it and their total', () => {
    useSite({ taxPercent: 10 })
    renderForm()

    expect(rowValue('Amount to pay:')).toHaveTextContent(/^6,250 Coin$/)
    expect(rowValue('Tax (10%)')).toHaveTextContent(/^625 Coin$/)
    expect(rowValue('Total with tax')).toHaveTextContent(/^6,875 Coin$/)
  })

  it('without a tax shows the amount alone, as before', () => {
    useSite({ taxPercent: 0 })
    renderForm()

    expect(rowValue('Amount to pay:')).toHaveTextContent(/^6,250 Coin$/)
    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
    expect(screen.queryByText('Total with tax')).not.toBeInTheDocument()
  })

  it('shows no tax or total while the amount is being calculated', () => {
    useSite({ taxPercent: 10 })
    renderForm(true)

    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
    expect(screen.queryByText('Total with tax')).not.toBeInTheDocument()
  })

  it('writes the percent in the digits of the interface language', async () => {
    useSite({ taxPercent: 10 })
    renderForm()

    await act(async () => {
      await i18next.changeLanguage('fa')
    })

    expect(screen.getByText(/\(۱۰٪\)/)).toBeVisible()
  })
})

describe('payment confirmation with a payment tax', () => {
  it('shows the tax and the total under what is paid', () => {
    useSite({ taxPercent: 10 })
    renderConfirm()

    expect(rowValue('Tax (10%)')).toHaveTextContent(/^625 Coin$/)
    expect(rowValue('Total with tax')).toHaveTextContent(/^6,875 Coin$/)
  })

  it('without a tax shows neither', () => {
    useSite({ taxPercent: 0 })
    renderConfirm()

    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
    expect(screen.queryByText('Total with tax')).not.toBeInTheDocument()
  })

  it('shows neither while the amount is being calculated', () => {
    useSite({ taxPercent: 10 })
    renderConfirm(true)

    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
  })
})

describe('wallet plan card with a payment tax', () => {
  it('shows the plan price, the tax on it and their total', async () => {
    useSite({ taxPercent: 10 })
    renderPlans()

    expect(await screen.findByText('62,500 Coin')).toBeVisible()
    expect(rowValue('Tax (10%)')).toHaveTextContent(/^6,250 Coin$/)
    expect(rowValue('Total with tax')).toHaveTextContent(/^68,750 Coin$/)
  })

  it('without a tax shows the plan price alone', async () => {
    useSite({ taxPercent: 0 })
    renderPlans()

    expect(await screen.findByText('62,500 Coin')).toBeVisible()
    expect(screen.queryByText(/^Tax/)).not.toBeInTheDocument()
    expect(screen.queryByText('Total with tax')).not.toBeInTheDocument()
  })

  it('on a plan priced in US dollars counts the tax to the cent', async () => {
    useSite({ taxPercent: 7.5, planPriceByTopupPrice: false })
    renderPlans()

    expect(await screen.findByText('$50.00')).toBeVisible()
    expect(rowValue('Tax (7.5%)')).toHaveTextContent(/^\$3\.75$/)
    expect(rowValue('Total with tax')).toHaveTextContent(/^\$53\.75$/)
  })
})
