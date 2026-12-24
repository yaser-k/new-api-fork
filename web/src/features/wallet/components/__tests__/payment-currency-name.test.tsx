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
import { act, cleanup, render, screen, within } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { PaymentConfirmDialog } from '../dialogs/payment-confirm-dialog'
import { RechargeFormCard } from '../recharge-form-card'

// A site that counts balance in quota: one US dollar of balance is 500,000
// quota and costs 1,250 to top up.
function useSite(currencyNames: Record<string, string>): void {
  useSystemConfigStore.getState().setConfig({
    siteCurrency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: 500_000,
      usdExchangeRate: 7.3,
    },
    payment: {
      currencyNames,
      planPriceByTopupPrice: false,
      topupPrice: 1_250,
      taxPercent: 0,
    },
  })
}

function renderForm(): void {
  render(
    <RechargeFormCard
      topupInfo={{
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [{ name: 'Alipay', type: 'alipay', min_topup: 0 }],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [2_500_000, 50_000_000],
        discount: { 50_000_000: 0.9 },
      }}
      presetAmounts={[{ value: 2_500_000 }, { value: 50_000_000 }]}
      selectedPreset={null}
      topupAmount={2_500_000}
      paymentAmount={6_250}
      calculating={false}
      paymentLoading={null}
      redemptionCode=''
      redeeming={false}
      priceRatio={1_250}
      usdExchangeRate={7.3}
      onSelectPreset={vi.fn()}
      onTopupAmountChange={vi.fn()}
      onPaymentMethodSelect={vi.fn()}
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
    />
  )
}

function renderConfirm(discountRate?: number): void {
  render(
    <PaymentConfirmDialog
      open
      onOpenChange={vi.fn()}
      onConfirm={vi.fn()}
      topupAmount={50_000_000}
      paymentAmount={112_500}
      paymentMethod={{ name: 'Alipay', type: 'alipay' }}
      calculating={false}
      processing={false}
      discountRate={discountRate}
      usdExchangeRate={7.3}
      priceRatio={1_250}
    />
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

describe('top-up form amounts to pay', () => {
  it('are followed by the payment currency name of the interface language', () => {
    useSite({ en: 'Coin' })
    renderForm()

    expect(rowValue('Amount to pay:')).toHaveTextContent(/^6,250 Coin$/)
    expect(
      within(screen.getByRole('button', { name: /^2,500,000/ })).getByText(
        'Pay 6,250 Coin'
      )
    ).toBeVisible()
    const discounted = screen.getByRole('button', { name: /^50,000,000/ })
    expect(discounted).toHaveTextContent('Pay 112,500 Coin')
    expect(discounted).toHaveTextContent('Save 12,500 Coin')
  })

  it('stand alone without a name for the interface language, as before', () => {
    useSite({ fr: 'Pièce' })
    renderForm()

    expect(rowValue('Amount to pay:')).toHaveTextContent(/^6,250$/)
    expect(screen.getByText('Pay 6,250')).toBeVisible()
  })

  it('take the name of the new language when the interface language changes', async () => {
    useSite({ en: 'Coin', fr: 'Pièce' })
    renderForm()

    await act(async () => {
      await i18next.changeLanguage('fr')
    })

    expect(rowValue('Amount to pay:')).toHaveTextContent(
      /6[\s\u202f]250 Pièce$/
    )
  })
})

describe('payment confirmation', () => {
  it('names a quota top-up by its quota count, not as an amount of money', () => {
    useSite({ en: 'Coin' })
    renderConfirm()

    expect(rowValue('Topup Amount')).toHaveTextContent(/^50,000,000 units$/)
  })

  it('follows what is paid, the price before the discount and the saving with the payment currency name', () => {
    useSite({ en: 'Coin' })
    renderConfirm(0.9)

    const dialog = screen.getByRole('alertdialog')
    expect(dialog).toHaveTextContent('112,500 Coin')
    expect(dialog).toHaveTextContent('125,000 Coin')
    expect(dialog).toHaveTextContent('12,500 Coin')
    expect(dialog).not.toHaveTextContent('$')
  })

  it('on a US dollar site keeps the top-up amount in US dollars, as before', () => {
    useSystemConfigStore.getState().setConfig({
      siteCurrency: { ...DEFAULT_CURRENCY_CONFIG },
    })
    render(
      <PaymentConfirmDialog
        open
        onOpenChange={vi.fn()}
        onConfirm={vi.fn()}
        topupAmount={10}
        paymentAmount={73}
        paymentMethod={{ name: 'Alipay', type: 'alipay' }}
        calculating={false}
        processing={false}
      />
    )

    expect(rowValue('Topup Amount')).toHaveTextContent(/^\$10$/)
    expect(rowValue('You Pay')).toHaveTextContent(/^73$/)
  })
})
