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
} from '@/stores/system-config-store'

import { RechargeFormCard } from '../recharge-form-card'

function renderPresets(discount: Record<number, number> = {}): void {
  const presets = [2_500_000, 50_000_000]
  useSystemConfigStore.getState().setConfig({
    siteCurrency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: 500_000,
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
      usdExchangeRate={1}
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

describe('preset amounts layout', () => {
  it('in a card narrowed by a neighbour stays two across: the columns follow the width of the card, not of the window', () => {
    renderPresets()

    const grid = screen.getByRole('button', { name: /2,500,000/ }).parentElement
    expect(grid).toHaveClass('grid-cols-2', '@3xl:grid-cols-4')
    expect(grid).not.toHaveClass('md:grid-cols-4')
    expect(grid?.closest('.\\@container')).not.toBeNull()
  })

  it('with a discount label too wide for the preset moves the label to its own line instead of over the amount', () => {
    renderPresets({ 50_000_000: 0.9 })

    const preset = screen.getByRole('button', { name: /50,000,000/ })
    const amountRow = preset.firstElementChild
    expect(amountRow).toHaveTextContent(/^50,000,000.+/)
    expect(amountRow).toHaveClass('flex-wrap')
  })

  it('with a price line that wraps grows with it instead of keeping the fixed height of a button', () => {
    renderPresets({ 50_000_000: 0.9 })

    const preset = screen.getByRole('button', { name: /50,000,000/ })
    expect(preset).toHaveClass('h-auto', 'min-h-16')
    expect(preset.className).not.toMatch(/(^|\s)h-\d/)
  })
})
