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
import { act, cleanup, render, screen, within } from '@testing-library/react'
import type { ReactElement } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CachedPriceCell } from '../components/cached-price-cell'
import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { ModelPriceCell } from '../components/model-price-cell'
import { SORT_OPTIONS } from '../constants'
import { getBillingModeLabelKey } from '../lib/billing-mode'
import { getModelQuotaType, sortModels } from '../lib/filters'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const groupRatio = { standard: 1, partner: 1.5 }
const usableGroup = {
  standard: { desc: '', ratio: 1 },
  partner: { desc: '', ratio: 1.5 },
}

// The row the page received before: ratios, with the group ratios merged in.
function ratioRow(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['standard', 'partner'],
    group_ratio: groupRatio,
    own_groups: [],
    ...overrides,
  }
}

// The row a viewer below administrator receives: each listed group's prices.
function groupRow(
  groupPrices: Record<string, unknown>,
  overrides: Record<string, unknown> = {}
): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    enable_groups: ['standard', 'partner'],
    own_groups: [],
    headline_group: 'standard',
    group_prices: groupPrices,
    ...overrides,
  } as unknown as PricingModel
}

const twoTierExpr =
  'len <= 200000 ? tier("short", p * 1.25 + c * 10) : tier("long", p * 2.5 + c * 15)'

// Each class of price, as the base priced it from ratios and as the server
// prices it per group: standard at ratio 1, partner at ratio 1.5.
const cases: { name: string; base: PricingModel; priced: PricingModel }[] = [
  {
    name: 'ratio',
    base: ratioRow({ model_ratio: 1.5, completion_ratio: 4 }),
    priced: groupRow({
      standard: { input: 3, output: 12 },
      partner: { input: 4.5, output: 18 },
    }),
  },
  {
    name: 'cache',
    base: ratioRow({
      model_ratio: 1.5,
      completion_ratio: 4,
      cache_ratio: 0.1,
      create_cache_ratio: 1.25,
    }),
    priced: groupRow({
      standard: {
        input: 3,
        output: 12,
        cache_read: 0.30000000000000004,
        cache_write: 3.75,
      },
      partner: { input: 4.5, output: 18, cache_read: 0.45, cache_write: 5.625 },
    }),
  },
  {
    name: 'per-request',
    base: ratioRow({ quota_type: 1, model_price: 0.04 }),
    priced: groupRow(
      { standard: { per_request: 0.04 }, partner: { per_request: 0.06 } },
      { quota_type: 1 }
    ),
  },
  {
    name: 'two-tier expression',
    base: ratioRow({ billing_mode: 'tiered_expr', billing_expr: twoTierExpr }),
    priced: groupRow(
      {
        standard: {
          input: 1.25,
          output: 10,
          tiers: [
            {
              input: 1.25,
              output: 10,
              condition: 'len <= 200000',
              conditions: [{ var: 'len', op: '<=', value: 200000 }],
            },
            { input: 2.5, output: 15 },
          ],
        },
        partner: {
          input: 1.875,
          output: 15,
          tiers: [
            {
              input: 1.875,
              output: 15,
              condition: 'len <= 200000',
              conditions: [{ var: 'len', op: '<=', value: 200000 }],
            },
            { input: 3.75, output: 22.5 },
          ],
        },
      },
      { billing_mode: 'tiered_expr' }
    ),
  },
  {
    name: 'one-tier expression',
    base: ratioRow({
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 2 + c * 8)',
    }),
    priced: groupRow(
      {
        standard: { input: 2, output: 8, tiers: [{ input: 2, output: 8 }] },
        partner: { input: 3, output: 12, tiers: [{ input: 3, output: 12 }] },
      },
      { billing_mode: 'tiered_expr' }
    ),
  },
  {
    name: 'image output',
    base: ratioRow({
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 5 + c * 10 + img_o * 40)',
    }),
    priced: groupRow(
      {
        standard: {
          input: 5,
          output: 10,
          image_output: 40,
          tiers: [{ input: 5, output: 10, image_output: 40 }],
        },
        partner: {
          input: 7.5,
          output: 15,
          image_output: 60,
          tiers: [{ input: 7.5, output: 15, image_output: 60 }],
        },
      },
      { billing_mode: 'tiered_expr' }
    ),
  },
]

const clients: QueryClient[] = []

function textOf(element: ReactElement): string {
  const { container, unmount } = render(element)
  const text = container.textContent ?? ''
  unmount()
  return text
}

function details(model: PricingModel, ratios: Record<string, number>) {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  return (
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={model}
        groupRatio={ratios}
        usableGroup={usableGroup}
        endpointMap={{}}
        autoGroups={['partner', 'standard']}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

function signIn(role: number) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'viewer', role })
}

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(null)
  for (const client of clients.splice(0)) client.clear()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe.each(cases)('group prices of a $name model', ({ base, priced }) => {
  it.each([undefined, 'standard', 'partner'])(
    'match the base on the card and the list with group %s chosen',
    (selectedGroup) => {
      expect(
        textOf(
          <ModelCard
            model={base}
            onClick={vi.fn()}
            tokenUnit='M'
            selectedGroup={selectedGroup}
          />
        )
      ).toContain('$')
      for (const view of [
        (model: PricingModel) => (
          <ModelCard
            model={model}
            onClick={vi.fn()}
            tokenUnit='M'
            selectedGroup={selectedGroup}
          />
        ),
        (model: PricingModel) => (
          <ModelPriceCell
            model={model}
            options={{ tokenUnit: 'M', selectedGroup }}
          />
        ),
        (model: PricingModel) => (
          <CachedPriceCell
            model={model}
            options={{ tokenUnit: 'M', selectedGroup }}
          />
        ),
      ]) {
        expect(textOf(view(priced))).toBe(textOf(view(base)))
      }
    }
  )

  it('matches the base in the details group tables, tiers and auto group chain', () => {
    const expected = textOf(details(base, groupRatio))
    expect(expected).toContain('Auto Group Chain')
    expect(textOf(details(priced, {}))).toBe(expected)
  })

  it('files and badges the model as the base does', () => {
    expect(getModelQuotaType(priced)).toBe(getModelQuotaType(base))
    expect(getBillingModeLabelKey(priced)).toBe(getBillingModeLabelKey(base))
  })
})

describe('group prices on the pricing page', () => {
  it('sorts by price as the base does', () => {
    const named = (model: PricingModel, index: number) => ({
      ...model,
      model_name: `model-${index}`,
    })
    const names = (models: PricingModel[]) =>
      models.map((model) => model.model_name)
    const base = cases.map((item, index) => named(item.base, index))
    const priced = cases.map((item, index) => named(item.priced, index))
    for (const sort of [
      SORT_OPTIONS.INPUT_PRICE_LOW,
      SORT_OPTIONS.INPUT_PRICE_HIGH,
      SORT_OPTIONS.OUTPUT_PRICE_LOW,
      SORT_OPTIONS.REQUEST_PRICE_LOW,
    ]) {
      expect(names(sortModels(priced, sort))).toEqual(
        names(sortModels(base, sort))
      )
    }
  })

  it('shows the group prices of a ratio-priced model with a plugin usage schema', () => {
    const schemaModel = groupRow(
      {
        standard: { input: 4, output: 12 },
        partner: { input: 6, output: 18 },
      },
      { task_billing: true }
    )
    render(<ModelCard model={schemaModel} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('$4')).toBeVisible()
    expect(screen.getByText('$12')).toBeVisible()
    expect(
      screen.queryByText('Usage-based billing · price not configured')
    ).not.toBeInTheDocument()
    // It keeps the category the base gave it.
    expect(getModelQuotaType(schemaModel)).toBe('task')
    expect(getBillingModeLabelKey(schemaModel)).toBe('Task billing')
  })

  it('shows no price for a row without prices', () => {
    const unpriced = groupRow({ standard: {}, partner: {} })
    for (const view of [
      <ModelCard key='card' model={unpriced} onClick={vi.fn()} />,
      <ModelPriceCell key='cell' model={unpriced} />,
      <CachedPriceCell key='cache' model={unpriced} options={{}} />,
      details(unpriced, {}),
    ]) {
      const text = textOf(view)
      expect(text).not.toContain('$')
      expect(text).not.toContain('NaN')
    }
    render(<ModelCard model={unpriced} onClick={vi.fn()} />)
    expect(screen.getByText('Unset price')).toBeVisible()
  })

  it('heads a time-priced model with the tier in effect now', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T21:59:59Z'))
    const tiered = groupRow(
      {
        standard: {
          input: 1,
          output: 4,
          tiers: [
            {
              input: 1,
              output: 4,
              condition: '(hour("UTC") >= 22)',
              time_conditions: [
                { condition: 'hour("UTC") >= 22', matches: true },
              ],
            },
            {
              input: 2,
              output: 8,
              condition: '!(hour("UTC") >= 22)',
              time_conditions: [
                { condition: 'hour("UTC") >= 22', matches: false },
              ],
            },
          ],
        },
        partner: {},
      },
      { billing_mode: 'tiered_expr' }
    )
    render(<ModelCard model={tiered} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('Current period price')).toBeVisible()
    expect(screen.getByText('$2')).toBeVisible()
    act(() => vi.advanceTimersByTime(1000))
    expect(screen.getByText('$1')).toBeVisible()
  })

  it('lists request multipliers as the base does', () => {
    const rule = {
      condition: 'param("service_tier") == "priority"',
      multiplier: 2,
    }
    const tier = { input: 2, output: 8 }
    const base = ratioRow({
      billing_mode: 'tiered_expr',
      billing_expr:
        'tier("base", p * 2 + c * 8) * (param("service_tier") == "priority" ? 2 : 1)',
    })
    const priced = groupRow(
      {
        standard: { ...tier, tiers: [tier], request_rules: [rule] },
        partner: {
          input: 3,
          output: 12,
          tiers: [{ input: 3, output: 12 }],
          request_rules: [rule],
        },
      },
      { billing_mode: 'tiered_expr' }
    )
    const expected = textOf(details(base, groupRatio))
    expect(expected).toContain('Conditional multipliers')
    expect(expected).toContain('2x')
    expect(textOf(details(priced, {}))).toBe(expected)
    expect(getBillingModeLabelKey(priced)).toBe(getBillingModeLabelKey(base))
  })

  it('names task usage prices, which are not sent per group', () => {
    const taskUsage = groupRow(
      { standard: { task_usage: true }, partner: { task_usage: true } },
      { billing_mode: 'tiered_expr', task_billing: true }
    )
    render(<ModelCard model={taskUsage} onClick={vi.fn()} />)
    expect(screen.getByText('Usage-based billing')).toBeVisible()
    expect(screen.getByText('Task billing')).toBeVisible()
    cleanup()
    render(details(taskUsage, {}))
    expect(screen.getByText('Usage-based billing')).toBeVisible()
    expect(document.body.textContent).not.toContain('$')
    cleanup()
    // A per-call price beside plugin prices is sent.
    const perCall = groupRow(
      {
        standard: { task_usage: true, per_request: 0.04 },
        partner: { task_usage: true, per_request: 0.06 },
      },
      { quota_type: 1 }
    )
    render(<ModelCard model={perCall} onClick={vi.fn()} />)
    expect(screen.getByText('$0.04')).toBeVisible()
    cleanup()
    render(details(perCall, {}))
    const partner = screen.getByRole('row', { name: /partner/ })
    expect(within(partner).getByText('$0.06')).toBeVisible()
  })

  it('lists the task tiers sent per group as the base lists the plugin’s', () => {
    const label = (en: string) => ({ en })
    const schema = {
      seconds: {
        type: 'number',
        unit: 'second',
        description: label('Video generation unit price'),
      },
      resolution: {
        enum: ['480P', '720P'],
        enumLabels: { '480P': label('480p'), '720P': label('720p') },
        description: label('Output video resolution'),
      },
    }
    const base = ratioRow({
      billing_mode: 'tiered_expr',
      billing_expr:
        '(u("resolution") == "480P" ? tier("480p", u("seconds") * 0.05) : tier("720p", u("seconds") * 0.1)) * (param("audio") == true ? 1.5 : 1)',
      billing_usage_schema: schema,
      task_billing: true,
    } as Partial<PricingModel>)
    const tiers = (ratio: number) => [
      {
        conditions: [
          {
            field: 'resolution',
            value: '480P',
            field_label: label('Output video resolution'),
            value_label: label('480p'),
          },
        ],
        unit_prices: [
          {
            field: 'seconds',
            price: 0.05 * ratio,
            unit: 'second',
            label: label('Video generation unit price'),
          },
        ],
      },
      {
        unit_prices: [
          {
            field: 'seconds',
            price: 0.1 * ratio,
            unit: 'second',
            label: label('Video generation unit price'),
          },
        ],
      },
    ]
    const rules = [{ condition: 'param("audio") == true', multiplier: 1.5 }]
    const priced = groupRow(
      {
        standard: {
          task_usage: true,
          task_tiers: tiers(1),
          request_rules: rules,
        },
        partner: {
          task_usage: true,
          task_tiers: tiers(1.5),
          request_rules: rules,
        },
      },
      { billing_mode: 'tiered_expr', task_billing: true }
    )
    for (const view of [
      (model: PricingModel) => (
        <ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />
      ),
      (model: PricingModel) => (
        <ModelPriceCell model={model} options={{ tokenUnit: 'M' }} />
      ),
    ]) {
      expect(textOf(view(priced))).toBe(textOf(view(base)))
    }
    const expected = textOf(details(base, groupRatio))
    expect(expected).toContain('720p$0.15')
    // The tier no condition selects is named for what it is: the values the
    // server leaves unsent may not be all it covers.
    expect(textOf(details(priced, {}))).toBe(
      expected.replaceAll('720p$', 'Other cases$')
    )
    expect(textOf(details(priced, {}))).not.toContain('Usage-based billing')
  })

  it('lists a price per video by mode with the plugin’s labels', () => {
    const tiers = (ratio: number) => [
      {
        conditions: [
          {
            field: 'tier',
            value: 'PRO',
            field_label: { en: 'Generation mode' },
            value_label: { en: 'Pro' },
          },
        ],
        unit_prices: [
          {
            field: 'videos',
            price: 1 * ratio,
            unit: 'count',
            label: { en: 'Per-video generation unit price' },
            unit_label: { en: 'video' },
          },
        ],
      },
      {
        unit_prices: [
          {
            field: 'videos',
            price: 0.5 * ratio,
            unit: 'count',
            label: { en: 'Per-video generation unit price' },
            unit_label: { en: 'video' },
          },
        ],
      },
    ]
    const perVideo = groupRow(
      {
        standard: { task_usage: true, task_tiers: tiers(1) },
        partner: { task_usage: true, task_tiers: tiers(1.5) },
      },
      { billing_mode: 'tiered_expr', task_billing: true }
    )
    render(<ModelCard model={perVideo} onClick={vi.fn()} />)
    expect(screen.getByText('Per-video generation unit price')).toBeVisible()
    expect(document.body.textContent).toContain('$0.5 – $1 / video')
    cleanup()
    render(details(perVideo, {}))
    const text = document.body.textContent ?? ''
    expect(text).toContain('Pro$1.5')
    expect(text).toContain('Other cases$0.75')
    expect(text).not.toContain('Usage-based billing')
  })

  it('lists the keyed prices of a model priced per image', () => {
    const imagePrices = (ratio: number) => [
      { key: '1024X1024', per_image: 0.08 * ratio },
      { key: '1024X1024+HIGH', per_image: 0.16 * ratio },
      { over_pixels: 2610000, per_image: 0.02 * ratio },
      { edits: true, per_image: 0.06 * ratio },
    ]
    const perImage = groupRow(
      {
        standard: {
          per_request: 0.04,
          per_image: true,
          image_prices: imagePrices(1),
        },
        partner: {
          per_request: 0.06,
          per_image: true,
          image_prices: imagePrices(1.5),
        },
      },
      { quota_type: 1 }
    )
    render(<ModelCard model={perImage} onClick={vi.fn()} />)
    expect(document.body.textContent).toContain('$0.04 / image')
    // Surcharges are added to a price, not prices of their own.
    expect(document.body.textContent).toContain(
      'Prices by image option: $0.06 – $0.16 / image'
    )
    cleanup()
    render(<ModelPriceCell model={perImage} options={{ tokenUnit: 'M' }} />)
    expect(screen.getByText('Per image')).toBeVisible()
    expect(document.body.textContent).toContain('USD / image')
    cleanup()
    render(details(perImage, {}))
    expect(screen.getByText('Price per image')).toBeVisible()
    expect(screen.getByText('Image option')).toBeVisible()
    const option = (name: string) => screen.getByRole('row', { name })
    expect(
      within(option('1024X1024 $0.08 $0.12')).getByText('1024X1024')
    ).toBeVisible()
    expect(option('1024X1024 + HIGH $0.16 $0.24')).toBeVisible()
    expect(
      option('Over 2,610,000 pixels, added per image $0.02 $0.03')
    ).toBeVisible()
    expect(option('Image edits $0.06 $0.09')).toBeVisible()
  })

  it('names a per-call price per request unless it is charged per image', () => {
    const perCall = groupRow(
      { standard: { per_request: 0.04 }, partner: { per_request: 0.06 } },
      { quota_type: 1 }
    )
    render(<ModelCard model={perCall} onClick={vi.fn()} />)
    expect(document.body.textContent).toContain('$0.04 / request')
    expect(document.body.textContent).not.toContain('Prices by image option')
    cleanup()
    render(details(perCall, {}))
    expect(screen.queryByText('Image option')).not.toBeInTheDocument()
    expect(screen.queryByText('Price per image')).not.toBeInTheDocument()
  })

  it('marks a special price without an expression to show', () => {
    const special = groupRow(
      { standard: { special: true }, partner: { special: true } },
      { billing_mode: 'tiered_expr' }
    )
    render(details(special, {}))
    expect(screen.getAllByText('Special billing expression').length).toBe(2)
    expect(screen.queryByText('Raw expression')).not.toBeInTheDocument()
    cleanup()
    render(<ModelCard model={special} onClick={vi.fn()} />)
    expect(screen.getByText('Special billing expression')).toBeVisible()
    expect(getBillingModeLabelKey(special)).toBe('Dynamic Pricing')
  })

  it('still draws an administrator’s prices from ratios', () => {
    signIn(ROLE.ADMIN)
    const admin = ratioRow({
      model_ratio: 1.5,
      completion_ratio: 4,
      cache_ratio: 0.1,
      // Group prices beside ratios do not replace them.
      group_prices: { standard: { input: 99, output: 99 } },
    } as Partial<PricingModel>)
    render(<ModelCard model={admin} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('$3')).toBeVisible()
    expect(screen.getByText('$12')).toBeVisible()
    expect(screen.getByText('$0.3')).toBeVisible()
    expect(screen.queryByText('$99')).not.toBeInTheDocument()
    cleanup()
    render(details(admin, groupRatio))
    expect(screen.getByText('Base Price')).toBeVisible()
    const partner = screen.getByRole('row', { name: /partner/ })
    expect(within(partner).getByText('1.5x')).toBeVisible()
    expect(within(partner).getByText('$4.5')).toBeVisible()
    expect(within(partner).getByText('$18')).toBeVisible()
  })
})
