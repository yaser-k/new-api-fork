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
import { render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { getBillingModeLabelKey } from '../lib/billing-mode'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

function expressionModel(billingExpr: string): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 4,
    enable_groups: ['standard'],
    billing_mode: 'tiered_expr',
    billing_expr: billingExpr,
  }
}

const ONE_TIER = 'tier("base", p * 2 + c * 8)'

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
        groupRatio={{ standard: 1 }}
        usableGroup={{ standard: { desc: '', ratio: 1 } }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  useAuthStore.getState().auth.setUser(null)
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
})

describe('an expression whose price does not depend on the request', () => {
  it('is labelled token-based pricing', () => {
    expect(getBillingModeLabelKey(expressionModel(ONE_TIER))).toBe(
      'Token-based'
    )
  })

  it('is labelled per-request pricing when its only tier is a fixed price', () => {
    expect(
      getBillingModeLabelKey(expressionModel('tier("base", fixed(0.01))'))
    ).toBe('Per Request')
  })

  it('carries the token-based badge on its card', () => {
    render(
      <ModelCard model={expressionModel(ONE_TIER)} onClick={vi.fn()} />
    )

    expect(screen.getByText('Token-based')).toBeVisible()
    expect(screen.queryByText('Dynamic Pricing')).not.toBeInTheDocument()
  })

  it('is not called dynamic in the details type or the breakdown header', () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'admin', role: ROLE.ADMIN })
    renderDetails(expressionModel(ONE_TIER))

    expect(screen.queryByText('Dynamic Pricing')).not.toBeInTheDocument()
    expect(
      screen.queryByText('Prices vary by usage tier and request conditions')
    ).not.toBeInTheDocument()
    expect(screen.getAllByText('Token-based').length).toBeGreaterThan(0)
  })
})

describe.each([
  {
    name: 'two tiers',
    expression:
      'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)',
  },
  {
    name: 'a request header condition',
    expression: `(${ONE_TIER}) * (header("x-priority") == "high" ? 2 : 1)`,
  },
  {
    name: 'a request parameter condition',
    expression: `(${ONE_TIER}) * (param("service_tier") == "flex" ? 0.5 : 1)`,
  },
  {
    name: 'a time condition',
    expression: `(${ONE_TIER}) * (hour("UTC") >= 22 ? 0.5 : 1)`,
  },
])('an expression with $name', ({ expression }) => {
  it('stays labelled dynamic pricing', () => {
    expect(getBillingModeLabelKey(expressionModel(expression))).toBe(
      'Dynamic Pricing'
    )
  })

  it('keeps the dynamic badge and breakdown header', () => {
    renderDetails(expressionModel(expression))

    const header = screen.getByRole('banner')
    expect(within(header).getByText('Dynamic Pricing')).toBeVisible()
    expect(
      screen.getByText('Prices vary by usage tier and request conditions')
    ).toBeVisible()
  })
})
