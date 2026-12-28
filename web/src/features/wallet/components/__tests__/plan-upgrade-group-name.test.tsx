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
import i18next from 'i18next'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { SubscriptionPlansCard } from '../subscription-plans-card'

const server = vi.hoisted(() => ({
  labels: undefined as Record<string, string> | undefined,
}))

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => ({
    success: true,
    data: [
      {
        plan: {
          id: 1,
          title: 'Monthly',
          price_amount: 50,
          duration_unit: 'month',
          duration_value: 1,
          enabled: true,
          upgrade_group: 'partner',
        },
        upgrade_group_labels: server.labels,
      },
    ],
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

afterEach(async () => {
  cleanup()
  server.labels = undefined
  await i18next.changeLanguage('en')
})

describe('wallet plan card upgrade group', () => {
  it('names the group by its display name in the interface language', async () => {
    server.labels = { en: 'Partner', fr: 'Partenaire' }
    await i18next.changeLanguage('fr')
    renderCard()

    expect(await screen.findByText('Upgrade Group: Partenaire')).toBeVisible()
  })

  it('in a language the group has no name in, uses its English name', async () => {
    server.labels = { en: 'Partner', fr: 'Partenaire' }
    await i18next.changeLanguage('ja')
    renderCard()

    expect(await screen.findByText('Upgrade Group: Partner')).toBeVisible()
  })

  it('for a group without display names shows its key, as before', async () => {
    renderCard()

    expect(await screen.findByText('Upgrade Group: partner')).toBeVisible()
  })
})
