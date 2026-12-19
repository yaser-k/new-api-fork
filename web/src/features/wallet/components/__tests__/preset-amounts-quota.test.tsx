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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyDisplayType,
} from '@/stores/system-config-store'

import { RechargeFormCard } from '../recharge-form-card'

// One US dollar of balance is 500,000 quota and costs 1,250 to top up. The
// page passes the site's exchange rate (7.3) except on a US dollar site; it
// has no part in a quota count.
function renderPresets(
  displayType: CurrencyDisplayType,
  presets: number[],
  discount: Record<number, number> = {}
): void {
  useSystemConfigStore.getState().setConfig({
    siteCurrency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: displayType,
      quotaPerUnit: 500_000,
      usdExchangeRate: 7.3,
    },
  })
  render(
    <RechargeFormCard
      topupInfo={{
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [{ name: 'Alipay', type: 'alipay', min_topup: 0 }],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: presets,
        discount,
      }}
      presetAmounts={presets.map((value) => ({ value }))}
      selectedPreset={null}
      topupAmount={presets[0]}
      paymentAmount={0}
      calculating={false}
      paymentLoading={null}
      redemptionCode=''
      redeeming={false}
      priceRatio={1_250}
      usdExchangeRate={displayType === 'USD' ? 1 : 7.3}
      onSelectPreset={vi.fn()}
      onTopupAmountChange={vi.fn()}
      onPaymentMethodSelect={vi.fn()}
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
    />
  )
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('preset amounts on a site that counts balance in quota', () => {
  it('names the preset by its quota count and prices it by its US dollar value', () => {
    renderPresets('TOKENS', [2_500_000])

    const preset = screen.getByRole('button', { name: /2,500,000/ })
    expect(within(preset).getByText('Pay 6,250')).toBeVisible()
  })

  it('prices a discounted preset after the discount and names what is saved', () => {
    renderPresets('TOKENS', [50_000_000], { 50_000_000: 0.9 })

    const preset = screen.getByRole('button', { name: /50,000,000/ })
    expect(preset).toHaveTextContent('Pay 112,500')
    expect(preset).toHaveTextContent('Save 12,500')
  })
})

describe('preset amounts on a site that counts balance in US dollars', () => {
  it('names the preset in US dollars and prices it by the top-up price, as before', () => {
    renderPresets('USD', [10])

    const preset = screen.getByRole('button', { name: /^10/ })
    expect(within(preset).getByText('Pay 12,500')).toBeVisible()
  })
})
