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
import {
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { SubscriptionPurchaseDialog } from '@/features/subscriptions/components/dialogs/subscription-purchase-dialog'
import type { PlanRecord } from '@/features/subscriptions/types'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Wallet } from '../index'

const TOP_UP = '/api/user/pay'
const PLAN = '/api/subscription/epay/pay'
const PLAN_BALANCE = '/api/subscription/balance/pay'
const VERIFIED = {
  email: 'ada@example.com',
  phone: '+447911123456',
  phone_display: '07911123456',
  phone_verified_at: 1,
}

// The purchase page may link to other pages.
const router = createRouter({ routeTree: createRootRoute() })

/** What the account holds; a verified contact is written back here. */
let account: Record<string, unknown> = {}
let client: QueryClient

function renderWallet(): void {
  render(
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <Wallet />
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

function renderPlanDialog(): void {
  const plan = {
    plan: {
      id: 7,
      title: 'Monthly',
      price_amount: 0,
      duration_unit: 'month',
      duration_value: 1,
      enabled: true,
      total_amount: 25_000_000,
      allow_balance_pay: true,
    },
  } as unknown as PlanRecord
  render(
    <QueryClientProvider client={client}>
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={plan}
        enableOnlineTopUp
        epayMethods={[{ name: 'Example Pay', type: 'example' }]}
      />
    </QueryClientProvider>
  )
}

function requests(url: string): unknown[] {
  return vi
    .mocked(api.post)
    .mock.calls.filter((call) => call[0] === url)
    .map((call) => call[1])
}

async function press(name: string): Promise<void> {
  await userEvent.click(await screen.findByRole('button', { name }))
}

async function startTopUp(): Promise<void> {
  await press('Example Pay')
}

async function confirmTopUp(): Promise<void> {
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Confirm Payment',
  })
  await userEvent.click(
    within(confirm).getByRole('button', { name: 'Confirm Payment' })
  )
}

const startPlanOrder = () => press('Pay')
const noStep = async (): Promise<void> => undefined

const contactsDialog = () =>
  screen.findByRole('dialog', { name: 'Verify your contact details' })

async function enterPhoneCode(): Promise<void> {
  const field = await screen.findByRole('textbox', {
    name: 'Verification code',
  })
  await userEvent.type(field, '۱۲۳ ۴۵۶')
  await press('Confirm')
}

function siteAsksFor(email: boolean, phone: boolean): void {
  client.setQueryData(STATUS_QUERY_KEY, {
    price: 1,
    verified_email_required: email,
    verified_phone_required: phone,
  })
}

beforeEach(() => {
  account = {}
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  siteAsksFor(true, true)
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
      return {
        data: {
          success: true,
          data: { id: 1, username: 'viewer', quota: 0, ...account },
        },
      }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'account.binding.bind',
            methods: [{ method: 'password', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url: string) => {
    const answer = (data: unknown) => ({ data: { success: true, data } })
    switch (url) {
      case '/api/user/amount':
        return answer('10')
      case '/api/verify':
        return answer({
          scope: 'account.binding.bind',
          method: 'password',
          proof_token: 'proof',
          expires_at: Date.now() / 1000 + 60,
        })
      case '/api/oauth/email/bind/start':
        return answer({
          flow_token: 'email-flow',
          email: VERIFIED.email,
          old_email_required: false,
          expires_at: Date.now() / 1000 + 600,
          resend_at: Date.now() / 1000 + 60,
        })
      case '/api/oauth/email/bind':
        account = { ...account, email: VERIFIED.email }
        return answer({})
      case '/api/user/phone/bind/start':
        return answer({
          flow_token: 'phone-flow',
          phone: VERIFIED.phone_display,
          code_length: 6,
          resend_after: 60,
        })
      case '/api/user/phone/bind':
        account = { ...account, ...VERIFIED, email: account.email }
        return answer({})
      case TOP_UP:
      case PLAN:
        return {
          data: {
            message: 'success',
            data: { pid: '1001' },
            url: 'https://pay.example.com/submit.php',
          },
        }
      case PLAN_BALANCE:
        return answer(null)
    }
    throw new Error(`Unexpected POST ${url}`)
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

// A top-up is reviewed after its payment method is chosen; a plan is paid
// from the dialog that already shows it.
describe.each([
  ['a top-up', TOP_UP, renderWallet, startTopUp, confirmTopUp],
  ['a plan', PLAN, renderPlanDialog, startPlanOrder, noStep],
])('verified contacts when paying for %s', (...scenario) => {
  const [, url, renderPage, startOrder, confirmOrder] = scenario

  test.each([
    ['the site does not need them', false, {}],
    ['the account holds them', true, VERIFIED],
  ])('are not asked for when %s', async (_, required, holds) => {
    siteAsksFor(required, required)
    account = holds
    renderPage()

    await startOrder()
    await confirmOrder()

    await waitFor(() => expect(requests(url)).toHaveLength(1))
    expect(
      screen.queryByRole('dialog', { name: 'Verify your contact details' })
    ).not.toBeInTheDocument()
  })

  test('a stored number is proved with its code, then the order is made', async () => {
    account = { ...VERIFIED, phone_verified_at: 0 }
    renderPage()

    await startOrder()

    const dialog = await contactsDialog()
    expect(within(dialog).getByText(VERIFIED.email)).toBeVisible()
    expect(within(dialog).getByText('Verified')).toBeVisible()
    expect(within(dialog).getByText(VERIFIED.phone_display)).toBeVisible()
    expect(requests(url)).toHaveLength(0)

    await press('Verify')
    expect(
      screen.queryByRole('textbox', { name: 'Mobile number' })
    ).not.toBeInTheDocument()
    await press('Send code')
    await enterPhoneCode()
    await confirmOrder()

    await waitFor(() => expect(requests(url)).toHaveLength(1))
    expect(requests('/api/user/phone/bind')).toEqual([
      expect.objectContaining({ flow_token: 'phone-flow', code: '123456' }),
    ])
    expect(requests('/api/verify')).toHaveLength(0)
  })

  test('nothing is ordered when the dialog is closed', async () => {
    renderPage()

    await startOrder()
    await contactsDialog()
    await userEvent.keyboard('{Escape}')

    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Verify your contact details' })
      ).not.toBeInTheDocument()
    )
    expect(requests(url)).toHaveLength(0)
  })
})

test('an account without contacts adds both, each with a security check', async () => {
  renderPlanDialog()

  await startPlanOrder()
  const dialog = await contactsDialog()
  expect(within(dialog).getAllByText('Not added yet')).toHaveLength(2)

  const enterPassword = async () => {
    await userEvent.type(
      await screen.findByLabelText('Password', { selector: 'input' }),
      'viewer-password'
    )
    await press('Verify')
  }
  await userEvent.click(
    within(dialog).getAllByRole('button', { name: 'Add and verify' })[0]
  )
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'Email Address' }),
    VERIFIED.email
  )
  await press('Continue')
  await enterPassword()
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'New email verification code' }),
    '123456'
  )
  await press('Confirm email')

  // The email address is done; the number is still asked for.
  const next = await contactsDialog()
  expect(within(next).getByText('Verified')).toBeVisible()
  expect(requests(PLAN)).toHaveLength(0)
  await press('Add and verify')
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'Mobile number' }),
    '07911 123456'
  )
  await press('Send code')
  await enterPassword()
  await enterPhoneCode()

  await waitFor(() => expect(requests(PLAN)).toHaveLength(1))
  expect(requests('/api/verify')).toEqual([
    expect.objectContaining({
      context: { provider: 'email', email: VERIFIED.email },
    }),
    expect.objectContaining({
      context: { provider: 'phone', phone: '07911 123456' },
    }),
  ])
  expect(requests('/api/user/phone/bind/start')).toEqual([
    expect.objectContaining({ phone: '07911 123456' }),
  ])
})

test('a plan paid from the balance waits for the contacts too', async () => {
  renderPlanDialog()

  await press('Pay with Balance')

  await contactsDialog()
  expect(requests(PLAN_BALANCE)).toHaveLength(0)
})
