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

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyDisplayType,
} from '@/stores/system-config-store'

import { RechargeFormCard } from '../recharge-form-card'

// One US dollar of balance is 500,000 quota. A site that counts balance in
// quota tops up whole US dollars only, so the amount moves in steps of 500,000.
function renderCard(displayType: CurrencyDisplayType, amount: number): void {
  const currency = {
    ...DEFAULT_CURRENCY_CONFIG,
    quotaDisplayType: displayType,
    quotaPerUnit: 500_000,
  }
  useSystemConfigStore.getState().setConfig({ siteCurrency: currency })
  render(
    <RechargeFormCard
      topupInfo={{
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [{ name: 'Alipay', type: 'alipay', min_topup: 0 }],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [],
        discount: {},
      }}
      presetAmounts={[]}
      selectedPreset={null}
      topupAmount={amount}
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
      enableWaffoTopup
      waffoPayMethods={[{ name: 'Card' }]}
      waffoMinTopup={0}
      onWaffoMethodSelect={vi.fn()}
    />
  )
}

const STEP_MESSAGE = 'Amount must be a multiple of 500,000'

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('custom amount on a site that counts balance in quota', () => {
  it('refuses an amount between two steps: it says why and no payment method can be chosen', () => {
    renderCard('TOKENS', 2_700_000)

    const field = screen.getByLabelText('Custom Amount')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(field).toHaveAccessibleDescription(STEP_MESSAGE)
    expect(screen.getByText(STEP_MESSAGE)).toBeVisible()
    expect(screen.getByRole('button', { name: /Alipay/ })).toBeDisabled()
    expect(screen.getByRole('button', { name: /Card/ })).toBeDisabled()
  })

  it('accepts an amount on a step', () => {
    renderCard('TOKENS', 3_000_000)

    expect(screen.getByLabelText('Custom Amount')).not.toHaveAttribute(
      'aria-invalid',
      'true'
    )
    expect(screen.queryByText(STEP_MESSAGE)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Alipay' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Card' })).toBeEnabled()
  })
})

describe('custom amount on a site that counts balance in a currency', () => {
  it.each(['USD', 'CNY', 'CUSTOM'] as const)(
    'on a %s site any whole amount is accepted, as before',
    (displayType) => {
      renderCard(displayType, 27)

      expect(screen.queryByText(/Amount must be a multiple/)).toBeNull()
      expect(screen.getByRole('button', { name: 'Alipay' })).toBeEnabled()
      expect(screen.getByRole('button', { name: 'Card' })).toBeEnabled()
    }
  )
})
