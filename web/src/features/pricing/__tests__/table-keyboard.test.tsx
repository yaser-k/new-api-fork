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
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { PricingTable } from '../components/pricing-table'
import type { PricingModel } from '../types'

const models: PricingModel[] = [
  {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 2,
    enable_groups: ['default'],
  },
  {
    id: 2,
    model_name: 'other-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 2,
    enable_groups: ['default'],
  },
]

describe('a model in the table view', () => {
  it.each([
    ['Enter', '{Enter}'],
    ['Space', ' '],
  ])('opens from its name with %s', async (_key, keys) => {
    const user = userEvent.setup()
    const onModelClick = vi.fn()
    render(<PricingTable models={models} onModelClick={onModelClick} />)

    const name = screen.getByRole('button', { name: 'other-model' })
    name.focus()
    await user.keyboard(keys)

    expect(name).toHaveFocus()
    expect(onModelClick).toHaveBeenCalledTimes(1)
    expect(onModelClick).toHaveBeenCalledWith('other-model')
  })

  it('is reached with the Tab key, in the order of the rows', async () => {
    const user = userEvent.setup()
    render(<PricingTable models={models} onModelClick={vi.fn()} />)
    const names = models.map((model) =>
      screen.getByRole('button', { name: model.model_name })
    )

    // Other cells may hold stops of their own between the two names.
    const reached: Element[] = []
    for (let stop = 0; stop < 20 && reached.length < names.length; stop++) {
      await user.tab()
      const focused = names.find((name) => name === document.activeElement)
      if (focused) reached.push(focused)
    }

    expect(reached).toEqual(names)
  })

  it('still opens with a click anywhere on its row', async () => {
    const user = userEvent.setup()
    const onModelClick = vi.fn()
    render(<PricingTable models={models} onModelClick={onModelClick} />)

    const row = screen.getByText('example-model').closest('tr')
    if (!row) throw new Error('no row')
    await user.click(row.cells[1])

    expect(onModelClick).toHaveBeenCalledTimes(1)
    expect(onModelClick).toHaveBeenCalledWith('example-model')
  })

  it('opens once with a click on its name', async () => {
    const user = userEvent.setup()
    const onModelClick = vi.fn()
    render(<PricingTable models={models} onModelClick={onModelClick} />)

    await user.click(screen.getByRole('button', { name: 'example-model' }))

    expect(onModelClick).toHaveBeenCalledTimes(1)
    expect(onModelClick).toHaveBeenCalledWith('example-model')
  })
})
