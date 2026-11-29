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
import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { TieredPricingEditor } from '../tiered-pricing-editor'
import { getSyncExpressionPricing } from '../upstream-ratio-sync-helpers'

// vid_sec * 490 is USD 0.00049 per second of input video.
const videoExpression = 'tier("base", c * 7.5 + vid_sec * 490)'

test('a video seconds price is shown and entered per second', () => {
  const onBillingExprChange = vi.fn()
  render(
    <TieredPricingEditor
      billingExpr={videoExpression}
      requestRuleExpr=''
      onBillingExprChange={onBillingExprChange}
      onRequestRuleExprChange={vi.fn()}
    />
  )
  // A single tier opens expanded, with its summary above the price fields.
  const tier = within(screen.getByRole('group', { name: 'Pricing tier base' }))
  expect(tier.getByText(/Video seconds/)).toHaveTextContent(
    'Video seconds: $0.00049/second'
  )
  const price = tier.getByRole('textbox', { name: 'Video input price' })
  expect(price).toHaveValue('0.00049')
  expect(tier.getByText('$/second')).toBeVisible()

  fireEvent.change(price, { target: { value: '0.001' } })
  expect(onBillingExprChange.mock.lastCall?.[0]).toContain('vid_sec * 1000')
  expect(onBillingExprChange.mock.lastCall?.[0]).toContain('c * 7.5')
})

test('the price sync shows an upstream video seconds price per second', () => {
  const pricing = getSyncExpressionPricing(videoExpression, (key) => key)
  expect(pricing?.tiers).toHaveLength(1)
  expect(pricing?.tiers[0].lines).toEqual([
    { label: 'Output', value: '$7.5' },
    { label: 'Video seconds', value: '$0.00049/second' },
  ])
})
