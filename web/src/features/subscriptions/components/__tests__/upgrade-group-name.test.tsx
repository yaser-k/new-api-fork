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
import { afterEach, describe, expect, it } from 'vitest'

import type { PlanRecord } from '../../types'
import { SubscriptionPurchaseDialog } from '../dialogs/subscription-purchase-dialog'

function renderDialog(labels?: Record<string, string>): void {
  const plan = {
    plan: {
      id: 1,
      title: 'Monthly',
      price_amount: 50,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      upgrade_group: 'partner',
    },
    upgrade_group_labels: labels,
  } as unknown as PlanRecord
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        userQuota={0}
      />
    </QueryClientProvider>
  )
}

function upgradeGroup(): HTMLElement | null {
  return screen.getByText('Upgrade Group').nextElementSibling as HTMLElement
}

afterEach(async () => {
  cleanup()
  await i18next.changeLanguage('en')
})

describe('subscription purchase dialog upgrade group', () => {
  it('names the group by its display name in the interface language', async () => {
    await i18next.changeLanguage('fr')
    renderDialog({ en: 'Partner', fr: 'Partenaire' })

    expect(upgradeGroup()).toHaveTextContent(/^Partenaire$/)
  })

  it('in a language the group has no name in, uses its English name', async () => {
    await i18next.changeLanguage('ja')
    renderDialog({ en: 'Partner', fr: 'Partenaire' })

    expect(upgradeGroup()).toHaveTextContent(/^Partner$/)
  })

  it('for a group without display names shows its key, as before', () => {
    renderDialog()

    expect(upgradeGroup()).toHaveTextContent(/^partner$/)
  })
})
