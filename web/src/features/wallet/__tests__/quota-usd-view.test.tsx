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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import {
  useDisplayCurrencyStore,
  type DisplayCurrency,
} from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  DEFAULT_PAYMENT_DISPLAY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { OrderHistoryList } from '../components/order-history-list'
import { useRedemption } from '../hooks/use-redemption'
import { WalletPage } from './wallet-page'

// The site counts balance in quota, 500,000 to a US dollar, sells it for 20,000
// Coin a US dollar and lets a viewer read usage and remaining quota in US
// dollars. What it sells reads the same in both views.
const PRICE = 20_000

const now = Math.floor(Date.now() / 1000)
const answers: Record<string, unknown> = {
  '/api/user/self': {
    id: 1,
    username: 'example',
    quota: 6_000_000,
    used_quota: 750_000,
    request_count: 3,
    aff_quota: 1_000_000,
    aff_history_quota: 1_500_000,
  },
  '/api/user/topup/info': {
    enable_online_topup: true,
    pay_methods: [{ name: 'Example Pay', type: 'example' }],
    min_topup: 1,
    amount_options: [500_000, 5_000_000],
    discount: {},
  },
  '/api/subscription/plans': [
    {
      plan: {
        id: 1,
        title: 'Example plan',
        price_amount: 10,
        duration_unit: 'month',
        duration_value: 1,
        enabled: true,
        total_amount: 5_000_000,
        allow_balance_pay: true,
      },
    },
  ],
  '/api/subscription/self': {
    billing_preference: 'subscription_first',
    subscriptions: [],
    all_subscriptions: [
      {
        subscription: {
          id: 7,
          plan_id: 1,
          status: 'active',
          start_time: now - 86_400,
          end_time: now + 30 * 86_400,
          amount_total: 5_000_000,
          amount_used: 1_250_000,
        },
      },
    ],
  },
  '/api/user/topup/self': {
    items: [
      {
        id: 1,
        user_id: 1,
        amount: 5,
        money: 100_000,
        trade_no: 'example-order',
        payment_method: 'example',
        create_time: 1_750_000_000,
        status: 'success',
      },
    ],
    total: 1,
  },
}

let client: QueryClient

function resetStores(): void {
  localStorage.clear()
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

function readIn(choice: DisplayCurrency): void {
  useDisplayCurrencyStore.getState().setDisplayCurrency(choice)
}

async function renderWallet(choice: DisplayCurrency): Promise<void> {
  readIn(choice)
  render(
    <QueryClientProvider client={client}>
      <WalletPage />
    </QueryClientProvider>
  )
  await screen.findByRole('button', { name: 'Subscribe Now' })
  await screen.findByText('Amount to pay:')
  await waitFor(() =>
    expect(screen.getByText('Amount to pay:').parentElement).toHaveTextContent(
      '20,000'
    )
  )
}

/** The plan cards and the top-up form, as read. */
function offers(): string[] {
  const plan = screen
    .getByRole('button', { name: 'Subscribe Now' })
    .closest('[data-slot="card-content"]')
  const topUp = document.querySelector('#wallet-add-funds')
  return [plan?.textContent ?? '', topUp?.textContent ?? '']
}

beforeEach(() => {
  resetStores()
  useSystemConfigStore.getState().setConfig({
    siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
    quotaUsdView: true,
    payment: {
      ...DEFAULT_PAYMENT_DISPLAY_CONFIG,
      currencyNames: { en: 'Coin' },
      planPriceByTopupPrice: true,
      topupPrice: PRICE,
      taxPercent: 10,
    },
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { price: PRICE })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => ({
    data: { success: true, data: answers[url.split('?')[0]] ?? null },
  }))
  vi.spyOn(api, 'post').mockImplementation(async (url: string, body) => {
    if (url === '/api/user/topup') {
      return { data: { success: true, data: 750_000 } }
    }
    const { amount } = body as { amount: number }
    return {
      data: { success: true, data: String((amount / 500_000) * PRICE) },
    }
  })
})

afterEach(() => {
  client.clear()
  vi.restoreAllMocks()
  resetStores()
})

describe('the purchase page of a viewer who reads usage in US dollars', () => {
  test('shows the plan cards and the top-up form word for word as in the unit view', async () => {
    await renderWallet('site')
    const inUnits = offers()
    expect(inUnits[0]).toContain('Total Quota: 5,000,000')
    expect(inUnits[1]).toContain('5,000,000')

    act(() => readIn('USD'))

    expect(offers()).toEqual(inUnits)
    expect(offers().join()).not.toMatch(/\$|USD/)
  })

  test('shows the plan dialog word for word as in the unit view', async () => {
    await renderWallet('site')
    await userEvent.click(screen.getByRole('button', { name: 'Subscribe Now' }))
    const dialog = await screen.findByRole('dialog')
    const inUnits = dialog.textContent
    expect(inUnits).toContain('Plan Quota5,000,000')
    expect(inUnits).toContain('Available6,000,000')

    act(() => readIn('USD'))

    expect(dialog.textContent).toBe(inUnits)
    expect(dialog.textContent).not.toMatch(/\$|USD/)
  })

  test('shows the pre-invoice of a top-up word for word as in the unit view', async () => {
    await renderWallet('site')
    await userEvent.click(screen.getByRole('button', { name: /Example Pay/ }))
    const dialog = await screen.findByRole('alertdialog')
    await waitFor(() => expect(dialog).toHaveTextContent('20,000 Coin'))
    const inUnits = dialog.textContent
    expect(inUnits).toContain('500,000 units')

    act(() => readIn('USD'))

    expect(dialog.textContent).toBe(inUnits)
    expect(dialog.textContent).not.toMatch(/\$|USD/)
  })

  test('keeps the quantity of an order in units', async () => {
    readIn('USD')
    render(<OrderHistoryList />)

    const order = (await screen.findByText('example-order')).closest(
      '.rounded-lg'
    ) as HTMLElement
    expect(within(order).getByRole('heading')).toHaveTextContent('2,500,000')
    expect(order.textContent).not.toMatch(/\$|USD/)
  })

  test('says in units what a redemption code added', async () => {
    const { toast } = await import('sonner')
    const success = vi.spyOn(toast, 'success')
    readIn('USD')
    function Redeem() {
      const { redeemCode } = useRedemption()
      return (
        <button type='button' onClick={() => redeemCode('example')}>
          Redeem
        </button>
      )
    }
    render(<Redeem />)

    await userEvent.click(screen.getByRole('button', { name: 'Redeem' }))

    await waitFor(() =>
      expect(success).toHaveBeenCalledWith(
        'Redemption successful! Added: 750,000'
      )
    )
  })
})

describe('the plan status page', () => {
  test('reads the balance, the usage and the use of a plan in the view chosen, at once', async () => {
    await renderWallet('site')
    expect(screen.getByText('6,000,000')).toBeVisible()
    expect(screen.getByText('750,000')).toBeVisible()
    expect(
      screen.getByText('1,250,000/5,000,000 · Remaining 3,750,000')
    ).toBeVisible()
    expect(screen.getByText('1,000,000')).toBeVisible()

    act(() => readIn('USD'))

    expect(screen.getByText('$12')).toBeVisible()
    expect(screen.getByText('$1.5')).toBeVisible()
    expect(screen.getByText('$2.5/$10 · Remaining $7.5')).toBeVisible()
    expect(screen.getByText('$2')).toBeVisible()
    expect(screen.queryByText('6,000,000')).not.toBeInTheDocument()
  })

  test('has the switch among the page actions, and the other figure under the balance and the total usage', async () => {
    await renderWallet('site')
    const offered = offers()
    expect(screen.getByText('Equal to $12')).toBeVisible()
    expect(screen.getByText('Equal to $1.5')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: 'USD' }))

    expect(screen.getByText('$12')).toBeVisible()
    expect(screen.getByText('Equal to 6,000,000 units')).toBeVisible()
    expect(screen.getByText('Equal to 750,000 units')).toBeVisible()
    expect(offers()).toEqual(offered)
  })

  test('keeps its three figures on shared rows when only two have another figure under them', async () => {
    await renderWallet('site')

    for (const label of ['Current Balance', 'Total Usage', 'API Requests']) {
      expect(screen.getByText(label).closest('.grid-rows-subgrid')).toHaveClass(
        'row-span-2'
      )
    }
  })

  test('has neither where the operator does not offer US dollars', async () => {
    useSystemConfigStore.getState().setConfig({ quotaUsdView: false })
    await renderWallet('USD')

    expect(screen.getByText('6,000,000')).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Currency' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText(/^Equal to/)).not.toBeInTheDocument()
    expect(
      screen.getByText('Current Balance').closest('.grid-rows-subgrid')
    ).toBeNull()
  })
})
