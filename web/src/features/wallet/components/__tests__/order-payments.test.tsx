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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { mapStatusDataToConfig } from '@/lib/status-query'
import { Route as BillingRoute } from '@/routes/_authenticated/billing/index'
import { Route as OrdersRoute } from '@/routes/_authenticated/orders/index'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { getUserBillingHistory } from '../../api'
import type { BillingHistoryResponse, TopupRecord } from '../../types'
import { OrderHistoryList } from '../order-history-list'

vi.mock('../../api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../api')>()),
  getUserBillingHistory: vi.fn(),
}))

const PAID = {
  state: 'paid',
  provider: { fa: 'بانک یک', en: 'First Bank' },
  reference: '240011223344',
  card: '6104-33**-****-1234',
  paid_at: 1_750_000_100,
  price: 1_454_000,
  tax: 145_400,
  total: 1_599_400,
  tax_percent: 10,
  receipt_url: 'https://pay.example.com/receipt?token=abc',
} as const

function order(changes: Partial<TopupRecord> = {}): TopupRecord {
  return {
    id: 1,
    user_id: 2,
    amount: 50,
    money: 1_454_000,
    trade_no: 'order-1',
    payment_method: 'bank',
    create_time: 1_750_000_000,
    status: 'success',
    ...changes,
  }
}

function serverHolds(
  items: TopupRecord[],
  more: Partial<BillingHistoryResponse> = {}
): void {
  vi.mocked(getUserBillingHistory).mockResolvedValue({
    success: true,
    data: { items, total: items.length, ...more },
  } as Awaited<ReturnType<typeof getUserBillingHistory>>)
}

/** The figures of the only order on screen, by their labels. */
async function figures(): Promise<Record<string, string>> {
  await screen.findByText('order-1')
  return Object.fromEntries(
    screen
      .getAllByRole('term')
      .map((term) => [
        term.textContent ?? '',
        term.nextElementSibling?.textContent ?? '',
      ])
  )
}

beforeEach(() => {
  vi.mocked(getUserBillingHistory).mockReset()
  useSystemConfigStore.getState().setConfig(
    mapStatusDataToConfig({
      quota_display_type: 'TOKENS',
      quota_per_unit: 500_000,
      payment_currency_names: { en: 'Coin' },
    })
  )
})

afterEach(async () => {
  cleanup()
  await i18next.changeLanguage('en')
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('the payment of an order', () => {
  it('is shown as the payment provider recorded it, with its receipt', async () => {
    serverHolds([order({ payment: PAID })])
    render(<OrderHistoryList />)

    const shown = await figures()
    expect(shown).toMatchObject({
      'Payment Method': 'First Bank',
      'Tax (10%)': expect.stringMatching(/^145,400/),
      'Total paid': expect.stringMatching(/^1,599,400/),
      'Bank reference number': '240011223344',
      'Card number': '6104-33**-****-1234',
    })
    expect(shown.Price).toMatch(/^1,454,000/)
    expect(shown['Payment time']).toMatch(/2025/)
    const receipt = screen.getByRole('link', { name: 'View receipt' })
    expect(receipt).toHaveAttribute('href', PAID.receipt_url)
    expect(receipt).toHaveAttribute('target', '_blank')
  })

  it('leaves out what nobody knows about an order without a record', async () => {
    serverHolds([order()])
    render(<OrderHistoryList />)

    expect(Object.keys(await figures())).toEqual(['Payment Method', 'Price'])
    expect(screen.queryByRole('link')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it.each([
    ['bank', 'Online payment', 'Online payment'],
    ['bank', undefined, 'bank'],
    ['alipay', '支付宝', 'Alipay'],
  ])(
    'made with the method %s, named %s by the site, is said to be by %s',
    async (method, name, shown) => {
      serverHolds([
        order({ payment_method: method, payment_method_name: name }),
      ])
      render(<OrderHistoryList />)

      expect(await figures()).toHaveProperty('Payment Method', shown)
    }
  )

  it('that failed says why in the words of the provider, or with its code in another language', async () => {
    serverHolds([
      order({
        status: 'pending',
        payment: {
          state: 'failed',
          price: 1_454_000,
          tax: 145_400,
          total: 1_599_400,
          tax_percent: 10,
          paid_at: 1_750_000_100,
          result: { fa: 'خریدار انصراف داد.' },
          code: '17',
        },
      }),
    ])
    render(<OrderHistoryList />)

    const shown = await figures()
    expect(shown).toHaveProperty('Total with tax')
    expect(shown).not.toHaveProperty('Total paid')
    expect(shown).not.toHaveProperty('Payment time')
    expect(
      screen.getByText('The payment was not completed. Bank answer code: 17')
    ).toBeVisible()

    cleanup()
    await i18next.changeLanguage('fa')
    render(<OrderHistoryList />)
    expect(await screen.findByText('خریدار انصراف داد.')).toBeVisible()
  })

  it('that failed is not explained on an order completed all the same', async () => {
    serverHolds([order({ payment: { state: 'failed', code: '17' } })])
    render(<OrderHistoryList />)

    expect(await screen.findByText('Success')).toBeVisible()
    expect(screen.queryByText(/The payment was not completed/)).toBeNull()
  })

  it.each([
    ['success', 'paid', 'Success'],
    ['success', undefined, 'Success'],
    ['success', 'refunded', 'Refunded'],
    ['pending', 'paid', 'Confirming payment'],
    ['pending', 'processing', 'Confirming payment'],
    ['pending', 'failed', 'Payment failed'],
    ['pending', 'unpaid', 'Not paid'],
    ['pending', 'refunded', 'Refunded'],
    ['pending', undefined, 'Pending'],
    ['expired', 'unpaid', 'Expired'],
    ['failed', undefined, 'Payment failed'],
  ] as const)(
    'of an order that is %s here and %s at the provider reads as %s',
    async (status, state, label) => {
      serverHolds([order({ status, payment: state ? { state } : undefined })])
      render(<OrderHistoryList />)

      expect(await screen.findByText(label)).toBeVisible()
    }
  )

  it('that could not be read is said once, and can be asked for again', async () => {
    serverHolds([order()], { payments_unavailable: true })
    render(<OrderHistoryList />)

    const notice = await screen.findByRole('alert')
    expect(screen.getByText('order-1')).toBeVisible()

    serverHolds([order({ payment: PAID })])
    await userEvent.click(within(notice).getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText(PAID.reference)).toBeVisible()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('what an order was for', () => {
  it.each([
    [
      'a plan, by its title',
      { amount: 0, plan_title: 'Monthly 25M' },
      'Monthly 25M',
    ],
    ['a plan whose title is gone', { amount: 0 }, 'Subscription'],
    ['a pack, by its quantity', { amount: 50 }, 'Amount: 25,000,000'],
  ])('names %s', async (_name, changes, heading) => {
    serverHolds([order(changes)])
    render(<OrderHistoryList />)

    expect(await screen.findByRole('heading', { name: heading })).toBeVisible()
  })
})

describe('the address of the order history', () => {
  async function open(address: string) {
    const root = createRootRoute()
    const auth = createRoute({
      getParentRoute: () => root,
      id: '_authenticated',
      component: Outlet,
    })
    const billing = createRoute({
      getParentRoute: () => auth,
      path: 'billing/',
      validateSearch: BillingRoute.options.validateSearch,
      beforeLoad: BillingRoute.options.beforeLoad as unknown as () => void,
      component: () => <p>purchase page</p>,
    })
    const orders = createRoute({
      getParentRoute: () => auth,
      path: 'orders/',
      component: OrdersRoute.options.component,
    })
    const router = createRouter({
      routeTree: root.addChildren([auth.addChildren([billing, orders])]),
      history: createMemoryHistory({ initialEntries: [address] }),
    })
    render(<RouterProvider router={router} />)
    return router
  }

  it('is a page of its own, which the old address of the dialog leads to', async () => {
    serverHolds([order()])
    const router = await open('/billing?show_history=true')

    expect(
      await screen.findByRole('heading', { name: 'Order History' })
    ).toBeVisible()
    expect(await screen.findByText('order-1')).toBeVisible()
    expect(router.state.location.pathname).toBe('/orders')
  })

  it('leaves the purchase page to every other address of it', async () => {
    await open('/billing?plan_tab=pro')

    expect(await screen.findByText('purchase page')).toBeVisible()
  })
})
