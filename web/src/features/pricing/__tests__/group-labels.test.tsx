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
import { act, render, screen, within } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { ModelDetailsApi } from '../components/model-details-api'
import { ModelDetailsPerformance } from '../components/model-details-performance'
import { PricingSidebar } from '../components/pricing-sidebar'
import { PricingTable } from '../components/pricing-table'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

// standard has a French label, partner only an English one, internal none.
const groupLabels = {
  standard: { en: 'Standard plan', fr: 'Forfait standard' },
  partner: { en: 'Partner plan' },
}
const groups = ['standard', 'partner', 'internal']
const groupRatio = { standard: 1, partner: 1.5, internal: 0.5 }
const usableGroup = {
  standard: { desc: '', ratio: 1 },
  partner: { desc: '', ratio: 1.5 },
  internal: { desc: '', ratio: 0.5 },
}

function pricingModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 4,
    enable_groups: groups,
    group_labels: groupLabels,
    ...overrides,
  }
}

const clients: QueryClient[] = []

function queryClient() {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  return client
}

function renderDetails(model: PricingModel) {
  const client = queryClient()
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={model}
        groupRatio={groupRatio}
        usableGroup={usableGroup}
        endpointMap={{}}
        autoGroups={groups}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

function groupPricing() {
  const section = screen.getByText('Pricing by Group').closest('section')
  if (!section) throw new Error('no group pricing section')
  return within(section)
}

function section(title: string) {
  const element = screen.getByText(title).closest('section')
  if (!element) throw new Error(`no ${title} section`)
  return within(element)
}

function performanceGroup(group: string) {
  const point = {
    ts: 1789387200,
    avg_ttft_ms: 100,
    avg_latency_ms: 1000,
    success_rate: 100,
    avg_tps: 5,
  }
  const { ts: _ts, ...averages } = point
  return { group, ...averages, series: [point] }
}

function renderSidebar(labels?: PricingModel['group_labels']) {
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
      groups={groups}
      groupLabels={labels}
      tags={[]}
      models={[]}
      hasActiveFilters={false}
      onClearFilters={vi.fn()}
    />
  )
}

beforeEach(async () => {
  await act(() => i18next.changeLanguage('fr'))
})

afterEach(async () => {
  for (const client of clients.splice(0)) client.clear()
  vi.restoreAllMocks()
  await act(() => i18next.changeLanguage('en'))
})

describe('group labels fall back from the interface language to English to the group key', () => {
  it('on the sidebar group filter', () => {
    renderSidebar(groupLabels)

    expect(
      screen.getByRole('button', { name: 'Forfait standard' })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Partner plan' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'internal' })).toBeVisible()
  })

  it('in the group list of a model card', () => {
    render(<ModelCard model={pricingModel()} onClick={vi.fn()} />)

    const first = screen.getByText('Forfait standard')
    expect(first).toHaveAttribute(
      'title',
      'Forfait standard, Partner plan, internal'
    )
    expect(screen.getByText('+2')).toHaveAttribute(
      'title',
      'Partner plan, internal'
    )
  })

  it('in the token table and the auto group chain', () => {
    renderDetails(pricingModel())

    // Once in the auto group chain, once in the token table.
    const section = groupPricing()
    expect(section.getAllByText('Forfait standard')).toHaveLength(2)
    expect(section.getAllByText('Partner plan')).toHaveLength(2)
    expect(section.getAllByText('internal')).toHaveLength(2)
    expect(section.queryByText('standard')).not.toBeInTheDocument()
    expect(section.queryByText('partner')).not.toBeInTheDocument()
  })

  it('in the group boxes of a dynamic model', () => {
    renderDetails(
      pricingModel({
        billing_mode: 'tiered_expr',
        billing_expr:
          'p < 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)',
      })
    )

    const section = groupPricing()
    expect(section.getAllByText('Forfait standard')).toHaveLength(2)
    expect(section.getAllByText('Partner plan')).toHaveLength(2)
    expect(section.queryByText('standard')).not.toBeInTheDocument()
    expect(section.queryByText('partner')).not.toBeInTheDocument()
  })

  it('in the groups of the model details', () => {
    renderDetails(pricingModel())

    const cell = screen.getByText('Groups').parentElement
    if (!cell) throw new Error('no groups cell')
    const pills = within(cell)
    expect(pills.getByText('Forfait standard')).toBeVisible()
    expect(pills.getByText('Partner plan')).toBeVisible()
    expect(pills.getByText('internal')).toBeVisible()
    expect(pills.queryByText('standard')).not.toBeInTheDocument()
    expect(pills.queryByText('partner')).not.toBeInTheDocument()
  })

  it('in the group column of the model table', () => {
    render(
      <PricingTable
        models={[
          pricingModel({ enable_groups: ['standard', 'partner'] }),
          pricingModel({
            id: 2,
            model_name: 'other-model',
            enable_groups: ['internal'],
          }),
        ]}
      />
    )

    expect(screen.getByText('Forfait standard')).toBeVisible()
    expect(screen.getByText('Partner plan')).toBeVisible()
    expect(screen.getByText('internal')).toBeVisible()
    expect(screen.queryByText('standard')).not.toBeInTheDocument()
    expect(screen.queryByText('partner')).not.toBeInTheDocument()
  })

  it('in the per-group performance table', () => {
    const client = queryClient()
    client.setQueryData(['perf-metrics', 'example-model'], {
      success: true,
      data: {
        model_name: 'example-model',
        summary: { success_rate: 100, avg_latency_ms: 1000, avg_tps: 5 },
        series: [],
        window_start: 1789387200,
        window_end: 1789387200 + 24 * 3600,
        groups: groups.map(performanceGroup),
      },
    })
    render(
      <QueryClientProvider client={client}>
        <ModelDetailsPerformance model={pricingModel()} />
      </QueryClientProvider>
    )

    const table = section('Per-group performance')
    expect(table.getByText('Forfait standard')).toBeVisible()
    expect(table.getByText('Partner plan')).toBeVisible()
    expect(table.getByText('internal')).toBeVisible()
    expect(table.queryByText('standard')).not.toBeInTheDocument()
    expect(table.queryByText('partner')).not.toBeInTheDocument()
  })

  it('in no section on the API tab, which states no limit per group', () => {
    render(
      <QueryClientProvider client={queryClient()}>
        <ModelDetailsApi model={pricingModel()} endpointMap={{}} />
      </QueryClientProvider>
    )

    expect(screen.getByText('Supported parameters')).toBeVisible()
    expect(screen.queryByText('Rate limits')).not.toBeInTheDocument()
    for (const name of ['RPM', 'TPM', 'RPD']) {
      expect(
        screen.queryByRole('columnheader', { name })
      ).not.toBeInTheDocument()
    }
    expect(screen.queryByText('Partner plan')).not.toBeInTheDocument()
  })
})

describe('a server that sends no group labels', () => {
  it('names every sidebar group by its key', () => {
    renderSidebar(undefined)

    expect(screen.getByRole('button', { name: 'standard' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'partner' })).toBeVisible()
  })

  it('names every card group by its key', () => {
    render(
      <ModelCard
        model={pricingModel({ group_labels: undefined })}
        onClick={vi.fn()}
      />
    )

    expect(screen.getByText('standard')).toHaveAttribute(
      'title',
      'standard, partner, internal'
    )
  })
})
