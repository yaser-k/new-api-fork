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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { SubscriptionPlansCard } from '../subscription-plans-card'

const GROUP_INCLUDED = "Your current group already includes this plan's group."

function planRecord(id: number, title: string, included?: boolean): object {
  return {
    plan: {
      id,
      title,
      price_amount: 50,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      upgrade_group: title.toLowerCase(),
    },
    included_in_user_group: included,
  }
}

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => ({
    success: true,
    data: [planRecord(1, 'Higher'), planRecord(2, 'Lower', true)],
  }),
  getSelfSubscriptionFull: async () => ({
    success: true,
    data: { billing_preference: 'subscription_first', subscriptions: [] },
  }),
  updateBillingPreference: async () => ({ success: true }),
}))

function renderCard(): void {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPlansCard topupInfo={null} />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
})

describe("wallet plan card for a plan the user's group already includes", () => {
  it('disables the buy button of that plan and says why under it', async () => {
    renderCard()

    const button = await screen.findByRole('button', {
      name: 'Subscribe Now',
      description: GROUP_INCLUDED,
    })
    expect(button).toBeDisabled()
    expect(screen.getByText(GROUP_INCLUDED)).toBeVisible()
    expect(
      button.compareDocumentPosition(screen.getByText(GROUP_INCLUDED)) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('leaves the buy button of every other plan as it was', async () => {
    renderCard()

    await screen.findByText(GROUP_INCLUDED)
    const enabled = screen
      .getAllByRole('button', { name: 'Subscribe Now' })
      .filter((button) => !(button as HTMLButtonElement).disabled)
    expect(enabled).toHaveLength(1)
    expect(enabled[0]).not.toHaveAccessibleDescription()
    expect(screen.getAllByText(GROUP_INCLUDED)).toHaveLength(1)

    await userEvent.click(enabled[0])
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('Higher')
    expect(dialog).not.toHaveTextContent(GROUP_INCLUDED)
  })
})
