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
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelDetailsContent } from '../components/model-details'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

function dynamicModel(billingExpr: string): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 4,
    enable_groups: ['standard', 'partner'],
    billing_mode: 'tiered_expr',
    billing_expr: billingExpr,
  }
}

const clients: QueryClient[] = []

function renderDetails(model: PricingModel) {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={model}
        groupRatio={{ standard: 1, partner: 1.5 }}
        usableGroup={{
          standard: { desc: '', ratio: 1 },
          partner: { desc: '', ratio: 1.5 },
        }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

afterEach(async () => {
  useAuthStore.getState().auth.setUser(null)
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
  await act(() => i18next.changeLanguage('en'))
})

it('names each prompt-length tier of a group table by its condition, never by its tier name', () => {
  renderDetails(
    dynamicModel(
      'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)'
    )
  )

  expect(screen.getAllByText('Input under 200,000')).toHaveLength(2)
  expect(screen.getAllByText('Other cases')).toHaveLength(2)
  expect(screen.queryByText(/short|long/)).not.toBeInTheDocument()
  expect(screen.getAllByRole('columnheader', { name: 'Tier' })).toHaveLength(2)
})

it('writes a tier condition with the digits of the interface language', async () => {
  await act(() => i18next.changeLanguage('fa'))
  renderDetails(
    dynamicModel(
      'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)'
    )
  )

  expect(screen.getAllByText('Input under ۲۰۰٬۰۰۰')).toHaveLength(2)
})

it('names time tiers by their time window alone', () => {
  renderDetails(
    dynamicModel(
      'hour("UTC") >= 9 && hour("UTC") < 18 ? tier("peak", p * 2 + c * 8) : tier("off_peak", p * 1 + c * 4)'
    )
  )

  expect(screen.getAllByText('09:00–18:00 (UTC)')).toHaveLength(2)
  expect(screen.queryByText(/peak/)).not.toBeInTheDocument()
})

it('keeps tier names to the tiered price table of an administrator', () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
  renderDetails(
    dynamicModel(
      'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)'
    )
  )

  const tieredTable = screen.getByText('Tiered price table').parentElement
  for (const name of screen.getAllByText(/^(short|long)$/)) {
    expect(tieredTable).toContainElement(name)
  }
  expect(screen.getAllByText('Other cases')).toHaveLength(2)
})

it('drops the tier column of a group table whose only tier has no condition', () => {
  renderDetails(dynamicModel('tier("base", p * 2 + c * 8)'))

  expect(
    screen.queryByRole('columnheader', { name: 'Tier' })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('base')).not.toBeInTheDocument()
  expect(screen.getAllByRole('columnheader', { name: 'Input' })).toHaveLength(2)
})
