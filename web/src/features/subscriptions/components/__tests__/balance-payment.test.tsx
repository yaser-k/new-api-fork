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

const NO_BALANCE_PAY = 'This plan does not allow balance redemption'

function renderDialog(options: {
  allowBalancePay?: boolean
  withOnlinePayment: boolean
}): void {
  const plan = {
    plan: {
      id: 1,
      title: 'Pro',
      price_amount: 50,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      total_amount: 25_000_000,
      allow_balance_pay: options.allowBalancePay,
    },
  } as unknown as PlanRecord
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        userQuota={100_000_000}
        enableOnlineTopUp={options.withOnlinePayment}
        epayMethods={
          options.withOnlinePayment ? [{ name: 'Alipay', type: 'alipay' }] : []
        }
      />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('subscription purchase dialog balance payment', () => {
  it('for a plan that cannot be paid from the balance, with another way to pay, leaves the balance part out', () => {
    renderDialog({ allowBalancePay: false, withOnlinePayment: true })

    expect(
      screen.queryByRole('button', { name: 'Pay with Balance' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Required')).not.toBeInTheDocument()
    expect(screen.queryByText('Available')).not.toBeInTheDocument()
    expect(screen.queryByText(NO_BALANCE_PAY)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Pay' })).toBeEnabled()
  })

  it('for a plan that cannot be paid from the balance, with no other way to pay, says so and offers no balance payment', () => {
    renderDialog({ allowBalancePay: false, withOnlinePayment: false })

    expect(screen.getByText(NO_BALANCE_PAY)).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Pay with Balance' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Required')).not.toBeInTheDocument()
  })

  it('for a plan that can be paid from the balance shows what it needs, what there is and the balance payment', () => {
    renderDialog({ withOnlinePayment: true })

    expect(screen.getByText('Required')).toBeVisible()
    expect(screen.getByText('Available')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Pay with Balance' })
    ).toBeEnabled()
  })
})
