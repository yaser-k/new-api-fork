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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { SubscriptionPurchaseDialog } from '@/features/subscriptions/components/dialogs/subscription-purchase-dialog'
import type { PlanRecord } from '@/features/subscriptions/types'
import { api } from '@/lib/api'
import { mapStatusDataToConfig, STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { WalletPage } from './wallet-page'

const PAY_PAGE = 'https://pay.example.com/submit.php'
const METHODS = [{ name: 'Example Pay', type: 'example' }]
const SAFARI =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15'

/** The payment forms sent: where to, and the target each was sent with. */
let sentForms: Array<{ action: string; target: string | null }> = []

/** The site as /api/status describes it, read the way the console reads it. */
function withStatus(status: Record<string, unknown>): QueryClient {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, status)
  useSystemConfigStore.getState().setConfig(mapStatusDataToConfig(status))
  return client
}

async function payForATopUp(status: Record<string, unknown>): Promise<void> {
  render(
    <QueryClientProvider client={withStatus(status)}>
      <WalletPage />
    </QueryClientProvider>
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Example Pay' })
  )
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Confirm Payment',
  })
  await userEvent.click(
    within(confirm).getByRole('button', { name: 'Confirm Payment' })
  )
}

async function payForAPlan(status: Record<string, unknown>): Promise<void> {
  const plan = {
    plan: {
      id: 7,
      title: 'Monthly',
      price_amount: 50,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      total_amount: 25_000_000,
      allow_balance_pay: false,
    },
  } as unknown as PlanRecord
  render(
    <QueryClientProvider client={withStatus(status)}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        enableOnlineTopUp
        epayMethods={METHODS}
      />
    </QueryClientProvider>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Pay' }))
}

beforeEach(() => {
  sentForms = []
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'viewer', role: 1, setting: '{}' })
  vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (
    this: HTMLFormElement
  ) {
    sentForms.push({
      action: this.action,
      target: this.getAttribute('target'),
    })
  })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/info') {
      return {
        data: {
          success: true,
          data: {
            enable_online_topup: true,
            pay_methods: METHODS,
            min_topup: 10,
            amount_options: [10],
            discount: {},
          },
        },
      }
    }
    if (url === '/api/user/self') {
      return {
        data: {
          success: true,
          data: { id: 1, username: 'viewer', quota: 0, setting: '{}' },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    if (url === '/api/user/amount') {
      return { data: { success: true, data: '10' } }
    }
    if (url === '/api/user/pay' || url === '/api/subscription/epay/pay') {
      return {
        data: { message: 'success', data: { pid: '1001' }, url: PAY_PAGE },
      }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe.each([
  ['a top-up', payForATopUp],
  ['a plan', payForAPlan],
])('the Epay payment form of %s', (_name, pay) => {
  test('opens in a new tab on a site that has not asked for the same window', async () => {
    await pay({ price: 1 })

    await waitFor(() => expect(sentForms).toHaveLength(1))
    expect(sentForms[0]).toEqual({ action: PAY_PAGE, target: '_blank' })
  })

  test('opens in a new tab when the same window is switched off', async () => {
    await pay({ price: 1, epay_same_window: false })

    await waitFor(() => expect(sentForms).toHaveLength(1))
    expect(sentForms[0]).toEqual({ action: PAY_PAGE, target: '_blank' })
  })

  test('stays in the window in Safari on a site that has not asked for it, as before', async () => {
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue(SAFARI)

    await pay({ price: 1 })

    await waitFor(() => expect(sentForms).toHaveLength(1))
    expect(sentForms[0]).toEqual({ action: PAY_PAGE, target: null })
  })

  test('stays in the window on a site that asks for the same window', async () => {
    await pay({ price: 1, epay_same_window: true })

    await waitFor(() => expect(sentForms).toHaveLength(1))
    expect(sentForms[0]).toEqual({ action: PAY_PAGE, target: null })
  })
})
