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
import { describe, expect, test } from 'vitest'

import { calculatePresetPricing } from '../format'

// One US dollar of balance is 500,000 quota and costs 1,250 to top up.
const QUOTA_PER_UNIT = 500_000
const PRICE = 1_250

describe('calculatePresetPricing for presets counted in quota', () => {
  test('a preset without a discount costs its US dollar value times the price', () => {
    const pricing = calculatePresetPricing(2_500_000, PRICE, 1, 7.3, {
      quotaPerUnit: QUOTA_PER_UNIT,
    })

    expect(pricing.actualPrice).toBe(6_250)
    expect(pricing.hasDiscount).toBe(false)
    expect(pricing.savedAmount).toBe(0)
  })

  test('a discounted preset costs less and names what is saved', () => {
    const pricing = calculatePresetPricing(50_000_000, PRICE, 0.9, 7.3, {
      quotaPerUnit: QUOTA_PER_UNIT,
    })

    expect(pricing.originalPrice).toBe(125_000)
    expect(pricing.actualPrice).toBeCloseTo(112_500, 4)
    expect(pricing.savedAmount).toBeCloseTo(12_500, 4)
    expect(pricing.hasDiscount).toBe(true)
  })

  test('the figure on the button is the quota count itself, whatever the exchange rate', () => {
    const pricing = calculatePresetPricing(2_500_000, PRICE, 1, 7.3, {
      quotaPerUnit: QUOTA_PER_UNIT,
    })

    expect(pricing.displayValue).toBe(2_500_000)
  })
})

describe('calculatePresetPricing for presets in US dollars', () => {
  test('stays as before: the preset times the price, shown times the exchange rate', () => {
    expect(calculatePresetPricing(10, 5, 0.9, 7)).toEqual({
      displayValue: 70,
      originalPrice: 50,
      actualPrice: 45,
      savedAmount: 5,
      hasDiscount: true,
    })
  })
})
