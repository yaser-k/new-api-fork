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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import {
  processChartData,
  processUserChartData,
} from '@/features/dashboard/lib'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useDisplayCurrencyStore } from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { OverviewDashboard } from '../overview-dashboard'
import { SummaryCards } from '../summary-cards'

// A site that counts balance in quota, 500,000 to a US dollar, whose viewers
// may read it in US dollars.
const usage = [
  { created_at: 1_750_000_000, model_name: 'example', quota: 250_000 },
]

let client: QueryClient

function resetStores(): void {
  localStorage.clear()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

beforeEach(() => {
  resetStores()
  useSystemConfigStore.getState().setConfig({
    siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
    quotaUsdView: true,
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'example',
    role: 1,
    quota: 6_000_000,
    used_quota: 750_000,
    request_count: 3,
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  // The server says so on a site that counts balance in quota.
  client.setQueryData(['status'], { display_in_currency: false })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => ({
    data: { success: true, data: url === '/api/data/self' ? usage : [] },
  }))
})

afterEach(() => {
  client.clear()
  vi.restoreAllMocks()
  resetStores()
})

function chooseUsd(): void {
  useDisplayCurrencyStore.getState().setDisplayCurrency('USD')
}

async function renderPage(page: ReactNode): Promise<void> {
  const router = createRouter({
    routeTree: createRootRoute({ component: () => page }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('usage and remaining quota of a viewer who reads them in US dollars', () => {
  test('on the overview, at once', async () => {
    await renderPage(<SummaryCards />)
    expect(await screen.findByText('6,000,000')).toBeVisible()
    expect(screen.getByText('750,000')).toBeVisible()
    expect(await screen.findAllByText('250,000')).toHaveLength(2)
    expect(screen.getByText('Total consumed quota')).toBeInTheDocument()

    act(chooseUsd)

    expect(screen.getByText('$12')).toBeVisible()
    expect(screen.getByText('$1.5')).toBeVisible()
    expect(screen.getAllByText('$0.5')).toHaveLength(2)
    expect(screen.getByText('Total consumed (USD)')).toBeInTheDocument()
    expect(screen.queryByText(/^\d+,\d{3}/)).not.toBeInTheDocument()
  })

  test('on the overview, with the other figure under the balance and the total usage', async () => {
    await renderPage(<SummaryCards />)
    expect(await screen.findByText('Equal to $12')).toBeVisible()
    expect(screen.getByText('Equal to $1.5')).toBeVisible()

    act(chooseUsd)

    expect(screen.getByText('Equal to 6,000,000 units')).toBeVisible()
    expect(screen.getByText('Equal to 750,000 units')).toBeVisible()
    expect(screen.getAllByText(/^Equal to/)).toHaveLength(2)
  })

  test('on the overview, by the switch among the page actions', async () => {
    vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
    await renderPage(<OverviewDashboard />)
    expect(await screen.findByText('6,000,000')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: 'USD' }))

    expect(screen.getByText('$12')).toBeVisible()
  })

  test('on the overview, with neither where the operator does not offer it', async () => {
    useSystemConfigStore.getState().setConfig({ quotaUsdView: false })
    chooseUsd()
    await renderPage(<OverviewDashboard />)

    expect(await screen.findByText('6,000,000')).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Currency' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText(/^Equal to/)).not.toBeInTheDocument()
  })

  test('in the charts', () => {
    expect(
      processChartData(usage, 'day', undefined, undefined, 'en')
        .totalQuotaDisplay
    ).toBe('250,000')

    chooseUsd()

    expect(
      processChartData(usage, 'day', undefined, undefined, 'en')
        .totalQuotaDisplay
    ).toMatch(/^\$0\.50*$/)
    expect(
      JSON.stringify(
        processUserChartData(
          [{ ...usage[0], username: 'example' }],
          'day',
          undefined,
          10,
          'en'
        )
      )
    ).toContain('$0.50')
  })
})
