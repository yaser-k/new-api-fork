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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { WalletPage } from './wallet-page'

const PLAN = {
  plan: {
    id: 1,
    title: 'Monthly',
    price_amount: 50,
    duration_unit: 'month',
    duration_value: 1,
    enabled: true,
  },
}

function renderPage(plans: unknown[]): void {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/info') {
      return {
        data: {
          success: true,
          data: {
            enable_online_topup: true,
            pay_methods: [{ name: 'Example Pay', type: 'example' }],
            min_topup: 10,
            amount_options: [10, 20],
            discount: {},
          },
        },
      }
    }
    if (url === '/api/subscription/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url === '/api/subscription/self') {
      return {
        data: {
          success: true,
          data: { billing_preference: 'subscription_first', subscriptions: [] },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: '10' },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { price: 1 })
  render(
    <QueryClientProvider client={client}>
      <WalletPage />
    </QueryClientProvider>
  )
}

function plansPlaceholder(): Element | null {
  return document.querySelector('[data-plans-loading]')
}

beforeEach(() => {
  localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('purchase page layout', () => {
  it('puts the plans in a row of their own above the top-up form, not beside it', async () => {
    renderPage([PLAN])

    const plans = await screen.findByText('Subscription Plans')
    const topUp = screen.getByText('Add Funds')
    expect(
      plans.compareDocumentPosition(topUp) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    const form = document.querySelector('#wallet-add-funds')
    expect(form).toContainElement(topUp)
    expect(form).not.toContainElement(plans)
    expect(form?.parentElement).toContainElement(plans)
    expect(form?.parentElement?.className).not.toMatch(/grid-cols/)
  })

  it('lays the plans out by the width of their card: one, two, then three across', async () => {
    renderPage([PLAN])

    const grid = (await screen.findByText('Monthly')).closest('.grid')
    expect(grid).toHaveClass(
      'grid-cols-1',
      '@2xl:grid-cols-2',
      '@4xl:grid-cols-3'
    )
    expect(grid?.className).not.toMatch(/(^|\s)2xl:grid-cols/)
    expect(grid?.closest('.\\@container')).not.toBeNull()
  })

  it('holds the place of the plans while they load, on a first visit and after a visit that showed plans', async () => {
    renderPage([PLAN])
    expect(plansPlaceholder()).not.toBeNull()
    await screen.findByText('Subscription Plans')
    expect(plansPlaceholder()).toBeNull()

    cleanup()
    renderPage([PLAN])
    expect(plansPlaceholder()).not.toBeNull()
    await screen.findByText('Subscription Plans')
  })

  it('on a site that had no plans at the last visit, holds no place for them, so the top-up form does not jump when they load', async () => {
    renderPage([])
    expect(plansPlaceholder()).not.toBeNull()
    await waitFor(() => expect(plansPlaceholder()).toBeNull())

    cleanup()
    renderPage([])
    expect(plansPlaceholder()).toBeNull()
    expect(await screen.findByText('Add Funds')).toBeVisible()

    // Plans that were added since then show once they are loaded, and hold
    // their place again from the next visit on.
    cleanup()
    renderPage([PLAN])
    expect(plansPlaceholder()).toBeNull()
    await screen.findByText('Subscription Plans')
    cleanup()
    renderPage([PLAN])
    expect(plansPlaceholder()).not.toBeNull()
    await screen.findByText('Subscription Plans')
  })

  it('without plans shows the top-up form alone', async () => {
    renderPage([])

    expect(await screen.findByText('Add Funds')).toBeVisible()
    expect(screen.queryByText('Subscription Plans')).not.toBeInTheDocument()
  })

  it('in a narrow card puts the amount to pay under the amount field, with its label whole and the figure on one line', async () => {
    renderPage([])

    const label = await screen.findByText('Amount to pay:')
    expect(label).not.toHaveClass('truncate')
    expect(label).toHaveClass('whitespace-nowrap')
    const figure = label.nextElementSibling
    expect(figure).toHaveClass('whitespace-nowrap')
    const row = label.parentElement?.parentElement
    expect(row).toHaveClass('grid-cols-1')
    expect(row?.className).toMatch(/@lg:grid-cols-\[/)
    expect(row?.className).not.toMatch(/(^|\s)lg:grid-cols/)
    expect(row?.closest('.\\@container')).not.toBeNull()
  })
})
