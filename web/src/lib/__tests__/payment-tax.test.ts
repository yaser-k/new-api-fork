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

import { calculatePaymentTax } from '../payment-tax'

describe('calculatePaymentTax', () => {
  test('is the percent of the amount, and the two together', () => {
    expect(calculatePaymentTax(6_250, 10)).toEqual({
      tax: 625,
      total: 6_875,
    })
  })

  test('rounds the tax to a whole number, a half upwards', () => {
    expect(calculatePaymentTax(6_285, 10)).toEqual({
      tax: 629,
      total: 6_914,
    })
  })

  test('keeps as many fraction digits of the tax as asked for', () => {
    const result = calculatePaymentTax(49.99, 7.5, 2)

    expect(result?.tax).toBe(3.75)
    expect(result?.total).toBeCloseTo(53.74, 10)
  })

  test.each([0, -10, Number.NaN, Number.POSITIVE_INFINITY])(
    'a percent of %s is no tax',
    (percent) => {
      expect(calculatePaymentTax(6_250, percent)).toBeNull()
    }
  )

  test.each([0, -5, Number.NaN])('an amount of %s has no tax', (amount) => {
    expect(calculatePaymentTax(amount, 10)).toBeNull()
  })
})
