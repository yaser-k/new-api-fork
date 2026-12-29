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
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import type { PlanRecord } from '../../types'
import { SubscriptionPurchaseDialog } from '../dialogs/subscription-purchase-dialog'

const GROUP_INCLUDED = "Your current group already includes this plan's group."

function renderDialog(included?: boolean): void {
  const plan = {
    plan: {
      id: 1,
      title: 'Lower',
      price_amount: 50,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      total_amount: 25_000_000,
      upgrade_group: 'lower',
      stripe_price_id: 'price_lower',
    },
    included_in_user_group: included,
  } as unknown as PlanRecord
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        userQuota={100_000_000}
        enableStripe
        enableOnlineTopUp
        epayMethods={[{ name: 'Alipay', type: 'alipay' }]}
      />
    </QueryClientProvider>
  )
}

const PAY_BUTTONS = ['Pay with Balance', 'Stripe', 'Pay']

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe("subscription purchase dialog for a plan the user's group already includes", () => {
  it('disables every way to pay and says why', () => {
    renderDialog(true)

    expect(screen.getByText(GROUP_INCLUDED)).toBeVisible()
    for (const name of PAY_BUTTONS) {
      expect(screen.getByRole('button', { name })).toBeDisabled()
    }
  })

  it('for any other plan offers every way to pay, without that line', () => {
    renderDialog()

    expect(screen.queryByText(GROUP_INCLUDED)).not.toBeInTheDocument()
    for (const name of PAY_BUTTONS) {
      expect(screen.getByRole('button', { name })).toBeEnabled()
    }
  })
})
