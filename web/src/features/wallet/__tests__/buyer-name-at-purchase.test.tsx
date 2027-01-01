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
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { WalletPage } from './wallet-page'

const TOP_UP = '/api/user/pay'
const PLAN = '/api/subscription/epay/pay'

/** What the account holds; a saved name is written back here. */
let accountSetting = '{}'
/** When set, the account is not answered until this is called. */
let holdAccount: Promise<void> | null = null

function queryClient(required: boolean): QueryClient {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    price: 1,
    buyer_name_required: required,
  })
  return client
}

function renderWallet(required: boolean): void {
  render(
    <QueryClientProvider client={queryClient(required)}>
      <WalletPage />
    </QueryClientProvider>
  )
}

function planDialog(required: boolean, open: boolean) {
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
  return (
    <QueryClientProvider client={planClient(required)}>
      <SubscriptionPurchaseDialog
        open={open}
        onOpenChange={() => undefined}
        plan={plan}
        enableOnlineTopUp
        epayMethods={PLAN_METHODS}
      />
    </QueryClientProvider>
  )
}

const PLAN_METHODS = [{ name: 'Example Pay', type: 'example' }]
let planClients: Record<string, QueryClient> = {}

/** One client per test and setting, so that a rerender keeps its status. */
function planClient(required: boolean): QueryClient {
  return (planClients[String(required)] ??= queryClient(required))
}

function renderPlanDialog(required: boolean) {
  return render(planDialog(required, true))
}

function orderRequests(url: string): unknown[] {
  return vi
    .mocked(api.post)
    .mock.calls.filter((call) => call[0] === url)
    .map((call) => call[1])
}

/** Chooses the payment method; the order is reviewed after that. */
async function startTopUp(): Promise<void> {
  // The method carries this bare name once the amount allows it.
  await userEvent.click(
    await screen.findByRole('button', { name: 'Example Pay' })
  )
}

async function confirmTopUp(): Promise<void> {
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Confirm Payment',
  })
  await userEvent.click(
    within(confirm).getByRole('button', { name: 'Confirm Payment' })
  )
}

async function startPlanOrder(): Promise<void> {
  await userEvent.click(await screen.findByRole('button', { name: 'Pay' }))
}

async function enterName(): Promise<void> {
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'First name' }),
    'Ada'
  )
  await userEvent.type(
    screen.getByRole('textbox', { name: 'Last name' }),
    'Lovelace'
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'Save and continue' })
  )
}

beforeEach(() => {
  accountSetting = '{}'
  holdAccount = null
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'viewer', role: 1, setting: '{}' })
  vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(
    () => undefined
  )
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/info') {
      return {
        data: {
          success: true,
          data: {
            enable_online_topup: true,
            pay_methods: [{ name: 'Example Pay', type: 'example' }],
            min_topup: 10,
            amount_options: [10],
            discount: {},
          },
        },
      }
    }
    if (url === '/api/user/self') {
      await holdAccount
      return {
        data: {
          success: true,
          data: {
            id: 1,
            username: 'viewer',
            quota: 0,
            setting: accountSetting,
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    if (url === '/api/user/amount') {
      return { data: { success: true, data: '10' } }
    }
    if (url === TOP_UP || url === PLAN) {
      return {
        data: {
          message: 'success',
          data: { pid: '1001' },
          url: 'https://pay.example.com/submit.php',
        },
      }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
  vi.spyOn(api, 'put').mockImplementation(async (url: string, body) => {
    if (url !== '/api/user/self') throw new Error(`Unexpected PUT ${url}`)
    accountSetting = JSON.stringify(body)
    return { data: { success: true } }
  })
})

afterEach(() => {
  planClients = {}
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

const noStep = async (): Promise<void> => undefined

// A top-up is reviewed after its payment method is chosen; a plan is paid
// from the dialog that already shows it.
describe.each([
  ['a top-up', TOP_UP, renderWallet, startTopUp, confirmTopUp],
  ['a plan', PLAN, renderPlanDialog, startPlanOrder, noStep],
])('buyer name when paying for %s', (...scenario) => {
  const [, url, renderPage, startOrder, confirmOrder] = scenario

  test('is not asked on a site that does not need it', async () => {
    renderPage(false)

    await startOrder()
    await confirmOrder()

    await waitFor(() => expect(orderRequests(url)).toHaveLength(1))
    expect(
      screen.queryByRole('textbox', { name: 'First name' })
    ).not.toBeInTheDocument()
  })

  test('is asked before the first order, which is made once the name is saved', async () => {
    renderPage(true)

    await startOrder()

    expect(
      await screen.findByRole('textbox', { name: 'First name' })
    ).toBeVisible()
    expect(orderRequests(url)).toHaveLength(0)

    await enterName()
    await confirmOrder()

    await waitFor(() => expect(orderRequests(url)).toHaveLength(1))
    expect(api.put).toHaveBeenCalledWith('/api/user/self', {
      first_name: 'Ada',
      last_name: 'Lovelace',
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('textbox', { name: 'First name' })
      ).not.toBeInTheDocument()
    )
  })

  test('is not asked again once the account holds it', async () => {
    accountSetting = '{"first_name":"Ada","last_name":"Lovelace"}'
    renderPage(true)

    await startOrder()
    await confirmOrder()

    await waitFor(() => expect(orderRequests(url)).toHaveLength(1))
    expect(
      screen.queryByRole('textbox', { name: 'First name' })
    ).not.toBeInTheDocument()
  })
})

describe('a plan order while the account is being read', () => {
  function holdAccountRead(): () => void {
    let release: () => void = () => undefined
    holdAccount = new Promise<void>((resolve) => {
      release = resolve
    })
    return release
  }

  test('is made once however often Pay is pressed', async () => {
    accountSetting = '{"first_name":"Ada","last_name":"Lovelace"}'
    const release = holdAccountRead()
    renderPlanDialog(true)

    const pay = await screen.findByRole('button', { name: 'Pay' })
    await userEvent.click(pay)
    await userEvent.click(pay)
    release()

    await waitFor(() => expect(orderRequests(PLAN)).toHaveLength(1))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(orderRequests(PLAN)).toHaveLength(1)
  })

  test('is not made once its dialog has been closed', async () => {
    accountSetting = '{"first_name":"Ada","last_name":"Lovelace"}'
    const release = holdAccountRead()
    const page = renderPlanDialog(true)

    await userEvent.click(await screen.findByRole('button', { name: 'Pay' }))
    page.rerender(planDialog(true, false))
    release()

    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(orderRequests(PLAN)).toHaveLength(0)
  })

  test('does not ask for a name in a dialog opened after its own was closed', async () => {
    const release = holdAccountRead()
    const page = renderPlanDialog(true)

    await userEvent.click(await screen.findByRole('button', { name: 'Pay' }))
    page.rerender(planDialog(true, false))
    release()
    await new Promise((resolve) => setTimeout(resolve, 50))
    page.rerender(planDialog(true, true))

    expect(await screen.findByRole('button', { name: 'Pay' })).toBeVisible()
    expect(
      screen.queryByRole('textbox', { name: 'First name' })
    ).not.toBeInTheDocument()
    expect(orderRequests(PLAN)).toHaveLength(0)
  })
})
