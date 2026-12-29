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
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useDisplayCurrencyStore } from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { UsageLogs } from '../index'

let client: QueryClient

function resetStores(): void {
  localStorage.clear()
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

async function renderLogs(quotaUsdView: boolean): Promise<void> {
  useSystemConfigStore.getState().setConfig({
    siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
    quotaUsdView,
  })
  const root = createRootRoute()
  const console = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
    component: Outlet,
  })
  const logs = createRoute({
    getParentRoute: () => console,
    path: 'usage-logs/$section',
    component: UsageLogs,
  })
  const router = createRouter({
    routeTree: root.addChildren([console.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: ['/usage-logs/common'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('heading', { name: 'Common Logs' })
}

beforeEach(() => {
  resetStores()
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], {})
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url.startsWith('/api/log/self/stat')) {
      return { data: { success: true, data: { quota: 4000, rpm: 0, tpm: 0 } } }
    }
    if (url.startsWith('/api/log/self')) {
      const items = [
        {
          id: 1,
          user_id: 1,
          created_at: 1_750_000_000,
          type: 2,
          content: '',
          username: 'example',
          token_name: 'example',
          model_name: 'example-model',
          quota: 137,
          prompt_tokens: 1,
          completion_tokens: 1,
          use_time: 1,
          is_stream: false,
          other: '',
        },
      ]
      return { data: { success: true, data: { items, total: 1 } } }
    }
    return { data: { success: true, data: [] } }
  })
})

afterEach(() => {
  client.clear()
  vi.restoreAllMocks()
  resetStores()
})

test('the switch over the usage logs writes every cost anew, at once', async () => {
  await renderLogs(true)
  expect(await screen.findByText('137')).toBeVisible()
  expect(await screen.findByText('4,000')).toBeVisible()

  await userEvent.click(screen.getByRole('button', { name: 'USD' }))

  expect(screen.getByText('$0.000274')).toBeVisible()
  expect(screen.getByText('$0.008')).toBeVisible()

  await userEvent.click(screen.getByRole('button', { name: 'units' }))
  expect(screen.getByText('137')).toBeVisible()
})

test('the usage logs have no switch where the operator offers none', async () => {
  await renderLogs(false)

  expect(await screen.findByText('137')).toBeVisible()
  expect(
    screen.queryByRole('group', { name: 'Currency' })
  ).not.toBeInTheDocument()
})
