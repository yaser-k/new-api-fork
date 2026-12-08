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
import { render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelDetailsContent } from '../components/model-details'
import { PricingSidebar } from '../components/pricing-sidebar'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const groupRatio = { standard: 1, partner: 1.5 }
const usableGroup = {
  standard: { desc: '', ratio: 1 },
  partner: { desc: '', ratio: 1.5 },
}

function pricingModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 4,
    enable_groups: ['standard', 'partner'],
    ...overrides,
  }
}

const tieredModel = pricingModel({
  billing_mode: 'tiered_expr',
  billing_expr:
    'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)',
})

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
        groupRatio={groupRatio}
        usableGroup={usableGroup}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

function renderSidebar() {
  render(
    <PricingSidebar
      quotaTypeFilter='all'
      endpointTypeFilter='all'
      vendorFilter='all'
      groupFilter='all'
      tagFilter='all'
      onQuotaTypeChange={vi.fn()}
      onEndpointTypeChange={vi.fn()}
      onVendorChange={vi.fn()}
      onGroupChange={vi.fn()}
      onTagChange={vi.fn()}
      vendors={[]}
      groups={['standard', 'partner']}
      groupRatios={groupRatio}
      tags={[]}
      models={[]}
      hasActiveFilters={false}
      onClearFilters={vi.fn()}
    />
  )
}

afterEach(() => {
  useAuthStore.getState().auth.setUser(null)
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
})

describe.each([
  { viewer: 'an administrator', role: ROLE.ADMIN, shown: true },
  { viewer: 'a signed-in user', role: ROLE.USER, shown: false },
  { viewer: 'a visitor', role: null, shown: false },
])('base prices and group ratios for $viewer', ({ role, shown }) => {
  function signIn() {
    if (role !== null) {
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'viewer', role })
    }
  }

  it(`${shown ? 'shows' : 'hides'} the tiered price table, the base price and the group box ratio of a dynamic model`, () => {
    signIn()
    renderDetails(tieredModel)

    expect(Boolean(screen.queryByText('Tiered price table'))).toBe(shown)
    expect(Boolean(screen.queryByText('Base Price'))).toBe(shown)
    expect(Boolean(screen.queryByText('1.5x'))).toBe(shown)
    // Each group still lists its own prices.
    expect(screen.getAllByText('$3').length).toBeGreaterThan(0)
  })

  it(`${shown ? 'shows' : 'hides'} the base price and the ratio column of a token-priced model`, () => {
    signIn()
    renderDetails(pricingModel())

    expect(Boolean(screen.queryByText('Base Price'))).toBe(shown)
    expect(
      Boolean(screen.queryByRole('columnheader', { name: 'Ratio' }))
    ).toBe(shown)
    expect(Boolean(screen.queryByText('1.5x'))).toBe(shown)
    expect(screen.getByRole('columnheader', { name: 'Input' })).toBeVisible()
  })

  it(`${shown ? 'shows' : 'hides'} the group ratio on the sidebar group chips`, () => {
    signIn()
    renderSidebar()

    const partner = screen.getByRole('button', { name: /partner/ })
    expect(partner.textContent?.includes('x1.5')).toBe(shown)
  })
})
