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
import { render, screen, within } from '@testing-library/react'
import { expect, it } from 'vitest'

import { DynamicPricingBreakdown } from '../components/dynamic-pricing-breakdown'

it('prints tiered table token prices with separators and no padded decimals', () => {
  render(
    <DynamicPricingBreakdown billingExpr='tier("base", p * 1234.5 + c * 8)' />
  )

  const table = within(screen.getByRole('table'))
  expect(table.getByText('$1,234.5')).toBeInTheDocument()
  expect(table.getByText('$8')).toBeInTheDocument()
  expect(screen.queryByText(/\.0000/)).not.toBeInTheDocument()
})

it('prints tiered table token prices with the recharge rate the group tables use', () => {
  render(
    <DynamicPricingBreakdown
      billingExpr='tier("base", p * 2 + c * 8)'
      taskPriceOptions={{
        showRechargePrice: true,
        priceRate: 2,
        usdExchangeRate: 1,
      }}
    />
  )

  const table = within(screen.getByRole('table'))
  expect(table.getByText('$4')).toBeInTheDocument()
  expect(table.getByText('$16')).toBeInTheDocument()
})
