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
import { afterEach, describe, expect, test } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyConfig,
} from '@/stores/system-config-store'

import { formatListedPrice } from '../lib/price'

/** The digits the pricing pages ask for a token price. */
const LISTED = { digitsLarge: 4, digitsSmall: 6, abbreviate: false } as const

function showPricesIn(currency: Partial<CurrencyConfig>) {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG, ...currency } })
}

function showPricesAtRate(customCurrencyExchangeRate: number) {
  showPricesIn({
    quotaDisplayType: 'CUSTOM',
    customCurrencySymbol: 'L',
    customCurrencyExchangeRate,
  })
}

afterEach(() => showPricesIn({}))

describe('a listed price in a custom currency', () => {
  test.each([
    { usd: 0.234, shown: 'L 68,047' }, // 68,047.2
    { usd: 0.26125, shown: 'L 75,972' }, // 75,971.5
    { usd: 3.9, shown: 'L 1,134,120' },
    { usd: 0.000975, shown: 'L 284' }, // 283.53
    { usd: 0.000234, shown: 'L 68.05' }, // 68.0472
    { usd: 0.0000029, shown: 'L 0.84332' },
  ])(
    'is whole from 100 up and has two digits below where a dollar is thousands: $usd USD is $shown',
    ({ usd, shown }) => {
      showPricesAtRate(290_800)
      expect(formatListedPrice(usd, LISTED)).toBe(shown)
    }
  )

  test('keeps every digit asked for where a dollar is less than a thousand', () => {
    showPricesAtRate(999)
    expect(formatListedPrice(0.23456, LISTED)).toBe('L 234.3254')
    showPricesAtRate(0.9)
    expect(formatListedPrice(150.123456, LISTED)).toBe('L 135.1111')
  })

  test('keeps every digit where an exact price is asked for', () => {
    showPricesAtRate(290_800)
    expect(formatListedPrice(0.234, { ...LISTED, exactQuota: true })).toBe(
      'L 68,047.2'
    )
  })

  test('changes neither US dollars nor quota', () => {
    showPricesIn({
      quotaDisplayType: 'USD',
      customCurrencyExchangeRate: 290_800,
    })
    expect(formatListedPrice(1234.5678, LISTED)).toBe('$1,234.5678')
    showPricesIn({
      quotaDisplayType: 'TOKENS',
      customCurrencyExchangeRate: 290_800,
    })
    expect(formatListedPrice(0.0011111, LISTED)).toBe('555.55 units')
    expect(formatListedPrice(0.0111111, LISTED)).toBe('5,556 units')
  })
})
