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
import { render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { ModelCard } from '../components/model-card'
import {
  ModelPriceCell,
  type ModelPriceCellOptions,
} from '../components/model-price-cell'
import type { PricingModel } from '../types'

// $3 input and $12 output per 1M tokens. One US dollar is 500,000 quota, so
// 1M input tokens use 1,500,000 quota and 1M output tokens 6,000,000.
function pricingModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1.5,
    completion_ratio: 4,
    enable_groups: ['default'],
    group_ratio: { default: 1 },
    ...overrides,
  }
}

function renderCell(
  model: PricingModel,
  options?: ModelPriceCellOptions
): HTMLElement {
  return render(<ModelPriceCell model={model} options={options} />).container
}

beforeEach(() => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: 500_000,
    },
  })
  // The pricing formatters use the runtime locale; pin it so digit grouping
  // does not depend on the machine running the tests.
  const NativeNumberFormat = Intl.NumberFormat
  vi.spyOn(Intl, 'NumberFormat').mockImplementation(function (
    locales?: Intl.LocalesArgument,
    options?: Intl.NumberFormatOptions
  ) {
    return new NativeNumberFormat(locales ?? 'en-US', options)
  } as typeof Intl.NumberFormat)
})

afterEach(() => {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

describe('model price cell on a site that counts balance in quota', () => {
  it('shows the quota 1M tokens use, not a US dollar price', () => {
    const cell = renderCell(pricingModel())

    expect(screen.getByText('1,500,000')).toBeVisible()
    expect(screen.getByText('6,000,000')).toBeVisible()
    expect(screen.getByText('units / 1M tokens')).toBeVisible()
    expect(cell).not.toHaveTextContent(/USD|\$/)
  })

  it('shows the per 1K tokens view when it is asked for', () => {
    renderCell(pricingModel(), { tokenUnit: 'K' })

    expect(screen.getByText('1,500')).toBeVisible()
    expect(screen.getByText('6,000')).toBeVisible()
    expect(screen.getByText('units / 1K tokens')).toBeVisible()
  })

  it('shows the quota one request uses for a model priced per request', () => {
    const cell = renderCell(pricingModel({ quota_type: 1, model_price: 0.04 }))

    expect(screen.getByText('20,000')).toBeVisible()
    expect(screen.getByText('units / request')).toBeVisible()
    expect(cell).not.toHaveTextContent(/USD|\$/)
  })

  it('has no top-up price view: quota use does not depend on the top-up price', () => {
    renderCell(pricingModel(), {
      showRechargePrice: true,
      priceRate: 1_250,
      usdExchangeRate: 7.3,
    })

    expect(screen.getByText('1,500,000')).toBeVisible()
    expect(screen.getByText('6,000,000')).toBeVisible()
  })
})

describe('model card on a site that counts balance in quota', () => {
  it('names the quota unit after each price', () => {
    const card = render(
      <ModelCard model={pricingModel()} tokenUnit='K' onClick={vi.fn()} />
    ).container

    expect(screen.getByText('1,500 units')).toBeVisible()
    expect(screen.getByText('6,000 units')).toBeVisible()
    expect(card).not.toHaveTextContent(/USD|\$/)
  })
})

// `ratio` is a model ratio and `usd` a US dollar price of a billing
// expression, both per 1M tokens: they use the same quota.
describe.each([
  {
    quota: '116,999.9999',
    ratio: 0.1169999999,
    usd: 0.2339999998,
    listed: '117,000',
  },
  { quota: '3,217.5', ratio: 0.0032175, usd: 0.006435, listed: '3,218' },
  { quota: '1,000', ratio: 0.001, usd: 0.002, listed: '1,000' },
  { quota: '999.6', ratio: 0.0009996, usd: 0.0019992, listed: '999.6' },
  { quota: '1.463', ratio: 0.000001463, usd: 0.000002926, listed: '1.463' },
])(
  'a listed price of $quota quota on a site that counts balance in quota',
  ({ ratio, usd, listed }) => {
    const priced = {
      'a ratio': { model_ratio: ratio },
      'a tiered billing expression': {
        billing_mode: 'tiered_expr',
        billing_expr: `len <= 200000 ? tier("short", p * ${usd.toFixed(12)} + c * 12) : tier("long", p * 6 + c * 24)`,
      },
    }

    it.each(['a ratio', 'a tiered billing expression'] as const)(
      `reads ${listed} by %s, with the unit word on the card and without it in the cell`,
      (by) => {
        render(<ModelCard model={pricingModel(priced[by])} onClick={vi.fn()} />)
        renderCell(pricingModel(priced[by]))

        expect(screen.getByText(`${listed} units`)).toBeVisible()
        expect(screen.getByText(listed)).toBeVisible()
      }
    )
  }
)

describe('other listed prices on a site that counts balance in quota', () => {
  it('keeps the decimals of a cheap model in the per 1K tokens view', () => {
    renderCell(pricingModel({ model_ratio: 0.0032175 }), { tokenUnit: 'K' })

    expect(screen.getByText('3.2175')).toBeVisible()
    expect(screen.getByText('12.87')).toBeVisible()
  })

  it('writes a price per request of 1,000 quota or more as a whole number', () => {
    renderCell(pricingModel({ quota_type: 1, model_price: 0.0041235 }))

    expect(screen.getByText('2,062')).toBeVisible()
  })

  it('leaves a currency of less than 1,000 to the dollar its decimals from 1,000 up', () => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CUSTOM',
        customCurrencySymbol: 'L',
        customCurrencyExchangeRate: 500,
      },
    })
    renderCell(pricingModel({ model_ratio: 3.2175 }))

    expect(screen.getByText('3,217.5')).toBeVisible()
  })
})
