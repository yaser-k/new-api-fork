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

import { DEFAULT_CURRENCY_CONFIG } from '@/stores/system-config-store'

import type { TopupInfo } from '../../types'
import {
  getTopupQuotaStep,
  isTopupAmountOnStep,
  scaleTopupMinimums,
} from '../quota-topup'

const info: TopupInfo = {
  enable_online_topup: true,
  enable_stripe_topup: true,
  pay_methods: [
    { name: 'Example Pay', type: 'example', min_topup: 0 },
    { name: 'Other Pay', type: 'other', min_topup: 3_000_000 },
    { name: 'Stripe', type: 'stripe', min_topup: 2 },
  ],
  min_topup: 5,
  stripe_min_topup: 2,
  amount_options: [],
  discount: {},
}

describe('getTopupQuotaStep', () => {
  test('is the quota of one US dollar on a site that counts balance in quota', () => {
    expect(
      getTopupQuotaStep({
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'TOKENS',
        quotaPerUnit: 500_000,
      })
    ).toBe(500_000)
  })

  test.each(['USD', 'CNY', 'CUSTOM'] as const)(
    'a site that shows balance in %s has no step',
    (quotaDisplayType) => {
      expect(
        getTopupQuotaStep({ ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType })
      ).toBeUndefined()
    }
  )

  test('an unusable quota per US dollar is no step', () => {
    expect(
      getTopupQuotaStep({
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'TOKENS',
        quotaPerUnit: 0,
      })
    ).toBeUndefined()
  })
})

describe('isTopupAmountOnStep', () => {
  test.each([
    { amount: 3_000_000, onStep: true },
    { amount: 2_700_000, onStep: false },
    { amount: 500_001, onStep: false },
    { amount: 0, onStep: true },
  ])('$amount on a step of 500,000: $onStep', ({ amount, onStep }) => {
    expect(isTopupAmountOnStep(amount, 500_000)).toBe(onStep)
  })

  test('without a step every amount is on it', () => {
    expect(isTopupAmountOnStep(7, undefined)).toBe(true)
  })
})

describe('scaleTopupMinimums', () => {
  test('counts the minimums the site sets in US dollars of balance in quota', () => {
    const scaled = scaleTopupMinimums(info, 500_000)

    expect(scaled.min_topup).toBe(2_500_000)
    expect(scaled.stripe_min_topup).toBe(1_000_000)
    expect(scaled.pay_methods.find((m) => m.type === 'stripe')?.min_topup).toBe(
      1_000_000
    )
  })

  test("keeps a payment method's own minimum as the operator wrote it", () => {
    const scaled = scaleTopupMinimums(info, 500_000)

    expect(scaled.pay_methods.find((m) => m.type === 'other')?.min_topup).toBe(
      3_000_000
    )
  })

  test('without a step answers the minimums unchanged', () => {
    expect(scaleTopupMinimums(info, undefined)).toEqual(info)
  })
})
