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
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { WalletPage } from './wallet-page'

// A plan title written in a right-to-left script, with a Latin letter at its
// end, is laid out on its own: in a left-to-right interface the letter stays
// at the end of the title instead of jumping to its start.
const TITLE = 'اشتراک ۲۵M'

beforeEach(() => {
  localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/subscription/plans') {
      return {
        data: {
          success: true,
          data: [
            {
              plan: {
                id: 1,
                title: TITLE,
                price_amount: 50,
                duration_unit: 'month',
                duration_value: 1,
                enabled: true,
              },
            },
          ],
        },
      }
    }
    if (url === '/api/subscription/self') {
      const subscription = {
        id: 7,
        plan_id: 1,
        status: 'active',
        amount_total: 100,
        amount_used: 0,
        start_time: 1,
        end_time: 4_000_000_000,
      }
      return {
        data: {
          success: true,
          data: {
            billing_preference: 'subscription_first',
            subscriptions: [{ subscription }],
            all_subscriptions: [{ subscription }],
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

it("isolates a plan's title on its card and in the list of the user's subscriptions", async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { price: 1 })
  render(
    <QueryClientProvider client={client}>
      <WalletPage />
    </QueryClientProvider>
  )

  const titles = await screen.findAllByText(TITLE)
  expect(titles.length).toBeGreaterThanOrEqual(2)
  for (const title of titles) {
    expect(title.tagName).toBe('BDI')
  }
})
