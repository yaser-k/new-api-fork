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
  createRootRouteWithContext,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { applyTextOverrides } from '@/i18n/text-overrides'
import { api } from '@/lib/api'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { mapStatusDataToConfig } from '@/lib/status-query'
import { Route as ModelDetailsRoute } from '@/routes/pricing/$modelId/index'
import { Route as PricingRoute } from '@/routes/pricing/index'
import { useAuthStore } from '@/stores/auth-store'
import {
  useDisplayCurrencyStore,
  type DisplayCurrency,
} from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyDisplayType,
} from '@/stores/system-config-store'

import type { BillingUsageSchema, PricingData, PricingModel } from '../types'

vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: ReactNode }) => <div>{props.children}</div>,
}))

// The performance charts need a canvas, which jsdom does not have.
vi.mock('../components/model-details-charts', () => ({
  LatencyTrendChart: () => null,
  UptimeTrendChart: () => null,
}))

vi.mock('@/features/performance-metrics/api', () => ({
  getPerfMetricsSummary: async () => ({
    success: true,
    data: { models: [], recent_success_series: {} },
  }),
  getPerfMetrics: () => new Promise(() => undefined),
}))

const model: PricingModel = {
  id: 1,
  model_name: 'example-model',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 4,
  enable_groups: ['default'],
}

const pricingData: PricingData = {
  success: true,
  data: [model],
  vendors: [],
  group_ratio: { default: 1 },
  usable_group: { default: { desc: 'Default', ratio: 1 } },
  supported_endpoint: {},
  auto_groups: [],
}

/** A page outside pricing that reads figures without subscribing. */
function Elsewhere() {
  return <p>Balance {formatQuotaWithCurrency(750_000)}</p>
}

const rootRoute = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: Outlet,
})
const routeTree = rootRoute.addChildren([
  PricingRoute.update({
    id: '/pricing/',
    path: '/pricing/',
    getParentRoute: () => rootRoute,
  } as never),
  ModelDetailsRoute.update({
    id: '/pricing/$modelId/',
    path: '/pricing/$modelId/',
    getParentRoute: () => rootRoute,
  } as never),
  createRoute({
    getParentRoute: () => rootRoute,
    path: '/elsewhere',
    component: Elsewhere,
  }),
])

function showSite(type: CurrencyDisplayType): void {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: type,
      usdExchangeRate: 7,
      customCurrencySymbol: 'L',
      customCurrencyExchangeRate: 250,
    },
  })
}

function preferCurrency(displayCurrency: DisplayCurrency): void {
  useDisplayCurrencyStore.getState().setDisplayCurrency(displayCurrency)
}

function storedPreference(): unknown {
  return JSON.parse(localStorage.getItem('display-currency') ?? '{}').state
}

async function renderAt(url: string, data = pricingData) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  queryClient.setQueryData(['status'], {})
  queryClient.setQueryData(['pricing'], data)
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [url] }),
    context: { queryClient },
  })
  await router.load()
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

function currencySwitch(): HTMLElement {
  return screen.getByRole('group', { name: 'Currency' })
}

function resetStores(): void {
  localStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

beforeEach(() => {
  resetStores()
  showSite('CUSTOM')
})

afterEach(() => {
  vi.restoreAllMocks()
  resetStores()
})

describe('pricing page currency switch', () => {
  test.each([
    { preference: 'site' as const, pressed: 'L', other: 'USD' },
    { preference: 'USD' as const, pressed: 'USD', other: 'L' },
  ])(
    'on a custom-currency site sits next to the token unit toggle with the $preference preference pressed',
    async ({ preference, pressed, other }) => {
      preferCurrency(preference)

      await renderAt('/pricing')

      const group = await screen.findByRole('group', { name: 'Currency' })
      expect(group.previousElementSibling).toHaveAccessibleName(
        'Price display mode'
      )
      expect(group.nextElementSibling).toHaveAccessibleName('Token unit')
      expect(screen.getByRole('button', { name: pressed, pressed: true })).toBe(
        group.querySelector('[aria-pressed="true"]')
      )
      expect(
        screen.getByRole('button', { name: other, pressed: false })
      ).toBeVisible()
    }
  )

  test('a click on USD shows prices in $ at rate 1 and leaves the preference as it was', async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'viewer',
      role: 1,
      setting: '{"display_currency":"site"}',
    })
    preferCurrency('site')
    const put = vi.spyOn(api, 'put')
    await renderAt('/pricing')
    expect(await screen.findByText('L 500')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: 'USD' }))

    expect(await screen.findByText('$2')).toBeVisible()
    expect(screen.queryByText('L 500')).not.toBeInTheDocument()
    expect(useDisplayCurrencyStore.getState().displayCurrency).toBe('site')
    expect(storedPreference()).toEqual({ displayCurrency: 'site' })
    expect(put).not.toHaveBeenCalled()
  })

  test.each([
    { link: 'USD', preference: 'site' as const, price: '$2', pressed: 'USD' },
    { link: 'site', preference: 'USD' as const, price: 'L 500', pressed: 'L' },
    { link: 'EUR', preference: 'site' as const, price: 'L 500', pressed: 'L' },
  ])(
    'a link with currency=$link opens with $price for the $preference preference',
    async ({ link, preference, price, pressed }) => {
      preferCurrency(preference)

      await renderAt(`/pricing?currency=${link}`)

      expect(await screen.findByText(price)).toBeVisible()
      expect(screen.getByRole('button', { name: pressed, pressed: true })).toBe(
        currencySwitch().querySelector('[aria-pressed="true"]')
      )
      expect(useDisplayCurrencyStore.getState().displayCurrency).toBe(
        preference
      )
    }
  )

  test('a click writes currency into the address without a new entry and removes it on the preference', async () => {
    preferCurrency('site')
    const router = await renderAt('/pricing?tokenUnit=K')
    const entries = router.history.length

    await userEvent.click(await screen.findByRole('button', { name: 'USD' }))

    expect(router.state.location.search).toEqual({
      tokenUnit: 'K',
      currency: 'USD',
    })
    expect(router.history.length).toBe(entries)

    await userEvent.click(screen.getByRole('button', { name: 'L' }))

    expect(router.state.location.search).toEqual({ tokenUnit: 'K' })
    expect(router.history.length).toBe(entries)
  })

  test('leaving the pricing page gives every other reader the preference again', async () => {
    preferCurrency('site')
    const router = await renderAt('/pricing?currency=USD')
    expect(await screen.findByText('$2')).toBeVisible()

    act(() => router.history.push('/elsewhere'))

    expect(await screen.findByText('Balance L 375')).toBeVisible()
    expect(formatQuotaWithCurrency(750_000)).toBe('L 375')
  })

  test('the model details page shows US dollars from its link and keeps the link on the way back', async () => {
    preferCurrency('site')
    const router = await renderAt('/pricing/example-model?currency=USD')

    expect((await screen.findAllByText('$2')).length).toBeGreaterThan(0)
    expect(screen.queryByText('L 500')).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Back' }))

    expect(router.state.location.pathname).toBe('/pricing')
    expect(router.state.location.search).toEqual({ currency: 'USD' })
    expect(await screen.findByText('$2')).toBeVisible()
  })

  test('on a USD site shows no switch and ignores the currency link', async () => {
    showSite('USD')

    await renderAt('/pricing?currency=USD')

    expect(await screen.findByText('$2')).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Currency' })
    ).not.toBeInTheDocument()
    expect(formatQuotaWithCurrency(750_000)).toBe('$1.5')
  })
})

// The model costs $2 per 1M input tokens; one US dollar is 500,000 quota.
describe('pricing on a site that counts balance in quota', () => {
  beforeEach(() => showSite('TOKENS'))

  test('lists the quota 1M tokens use, with no currency switch and no top-up price view', async () => {
    await renderAt('/pricing?currency=USD&rechargePrice=true')

    expect(await screen.findByText('1,000,000 units')).toBeVisible()
    expect(screen.queryByText('$2')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Currency' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Price display mode' })
    ).not.toBeInTheDocument()
    expect(
      within(screen.getByRole('group', { name: 'Token unit' })).getByRole(
        'button',
        { name: '/1M', pressed: true }
      )
    ).toBeVisible()
    expect(formatQuotaWithCurrency(750_000)).toBe('750,000')
  })

  test('the per 1K tokens view can be chosen and left again, with no tokenUnit in the address', async () => {
    const router = await renderAt('/pricing')
    await screen.findByText('1,000,000 units')

    await userEvent.click(screen.getByRole('button', { name: '/1K' }))

    expect(await screen.findByText('1,000 units')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: '/1M' }))

    expect(await screen.findByText('1,000,000 units')).toBeVisible()
    expect(router.state.location.search).toEqual({})
  })

  test.each([
    { link: 'K', price: '1,000 units', pressed: '/1K' },
    { link: 'M', price: '1,000,000 units', pressed: '/1M' },
  ])(
    'a link with tokenUnit=$link opens the $pressed view',
    async ({ link, price, pressed }) => {
      await renderAt(`/pricing?tokenUnit=${link}`)

      expect(await screen.findByText(price)).toBeVisible()
      expect(
        screen.getByRole('button', { name: pressed, pressed: true })
      ).toBeVisible()
    }
  )

  test.each([
    { search: '', price: '1,000,000 units', other: '1,000 units' },
    { search: '?tokenUnit=K', price: '1,000 units', other: '1,000,000 units' },
    { search: '?tokenUnit=M', price: '1,000,000 units', other: '1,000 units' },
  ])(
    'the model details page opened with "$search" lists $price',
    async ({ search, price, other }) => {
      await renderAt(`/pricing/example-model${search}`)

      expect((await screen.findAllByText(price)).length).toBeGreaterThan(0)
      expect(screen.queryByText(other)).not.toBeInTheDocument()
      expect(screen.queryByText('$2')).not.toBeInTheDocument()
    }
  )

  test.each([
    { by: 'a ratio', pricing: { model_ratio: 0.1169999999 } },
    {
      by: 'a tiered billing expression',
      pricing: {
        billing_mode: 'tiered_expr',
        billing_expr:
          'len <= 200000 ? tier("short", p * 0.2339999998 + c * 0.9359999992) : tier("long", p * 0.4679999996 + c * 1.8719999984)',
      },
    },
  ])(
    'the model details page of a model priced by $by lists 1,000 quota or more as whole numbers in every group',
    async ({ pricing }) => {
      // An administrator also reads the base prices and the tier table.
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'admin', role: 100 })
      await renderAt('/pricing/example-model', {
        ...pricingData,
        data: [{ ...model, ...pricing, enable_groups: ['default', 'half'] }],
        group_ratio: { default: 1, half: 0.5 },
        usable_group: {
          default: { desc: 'Default', ratio: 1 },
          half: { desc: 'Half', ratio: 0.5 },
        },
      })

      expect(
        (await screen.findAllByText('117,000 units')).length
      ).toBeGreaterThan(0)
      expect(screen.getAllByText('468,000 units').length).toBeGreaterThan(0)
      expect(screen.getAllByText('58,500 units').length).toBeGreaterThan(0)
      expect(screen.getAllByText('234,000 units').length).toBeGreaterThan(0)
      expect(document.body).not.toHaveTextContent(/\d,\d{3}\.\d/)
    }
  )
})

describe('pricing on a site that displays a currency', () => {
  test.each([
    { type: 'USD' as const, perMillion: '$2', perThousand: '$0.002' },
    { type: 'CNY' as const, perMillion: '¥14', perThousand: '¥0.014' },
    { type: 'CUSTOM' as const, perMillion: 'L 500', perThousand: 'L 0.5' },
  ])(
    'a $type site opens the list and a model per 1M tokens and keeps the per 1K view',
    async ({ type, perMillion, perThousand }) => {
      showSite(type)
      const router = await renderAt('/pricing')

      expect(await screen.findByText(perMillion)).toBeVisible()
      expect(
        screen.getByRole('button', { name: '/1M', pressed: true })
      ).toBeVisible()

      await userEvent.click(screen.getByRole('button', { name: '/1K' }))
      expect(await screen.findByText(perThousand)).toBeVisible()

      act(() => router.history.push('/pricing/example-model'))
      expect((await screen.findAllByText(perMillion)).length).toBeGreaterThan(0)
      expect(screen.queryByText(perThousand)).not.toBeInTheDocument()
    }
  )
})

// One second costs a price of its own at each of three resolutions.
const videoSchema: BillingUsageSchema = {
  seconds: {
    type: 'number',
    unit: 'second',
    description: { en: 'Video generation unit price' },
  },
  resolution: {
    enum: ['720p', '1080p', '4k'],
    description: { en: 'Output video resolution' },
  },
}

function videoByRatio(low: number, middle: number, high: number): PricingModel {
  return {
    ...model,
    billing_mode: 'tiered_expr',
    billing_expr: `u("resolution") == "4k" ? tier("4k", u("seconds") * ${high}) : u("resolution") == "1080p" ? tier("1080p", u("seconds") * ${middle}) : tier("720p", u("seconds") * ${low})`,
    billing_usage_schema: videoSchema,
  }
}

function videoByGroupPrices(
  low: number,
  middle: number,
  high: number
): PricingModel {
  const tier = (price: number, resolution?: string) => ({
    ...(resolution && {
      conditions: [
        {
          field: 'resolution',
          value: resolution,
          field_label: { en: 'Output video resolution' },
        },
      ],
    }),
    unit_prices: [
      {
        field: 'seconds',
        price,
        unit: 'second' as const,
        label: { en: 'Video generation unit price' },
      },
    ],
  })
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    enable_groups: ['default'],
    headline_group: 'default',
    billing_mode: 'tiered_expr',
    group_prices: {
      default: {
        task_usage: true,
        task_tiers: [tier(high, '4k'), tier(middle, '1080p'), tier(low)],
      },
    },
  } as unknown as PricingModel
}

describe('the price range of a model with three task tiers on its card', () => {
  afterEach(() => applyTextOverrides({ interface_text_overrides: {} }))

  test.each([
    { by: 'ratio', video: videoByRatio },
    { by: 'group prices', video: videoByGroupPrices },
  ])(
    'by $by, in quota with a unit of several words, may break between its two prices and nowhere else',
    async ({ video }) => {
      showSite('TOKENS')
      applyTextOverrides({
        interface_text_overrides: { en: { units: 'sample compute units' } },
      })

      await renderAt('/pricing', {
        ...pricingData,
        data: [video(0.1, 0.24, 0.6)],
      })

      const lowest = await screen.findByText('50,000 sample compute units –')
      const highest = screen.getByText('300,000 sample compute units')
      expect(lowest).toHaveClass('whitespace-nowrap')
      expect(highest).toHaveClass('whitespace-nowrap')
      expect(lowest.nextElementSibling).toBe(highest)
      expect(lowest.parentElement).toHaveClass('flex-wrap')
      // The label stands above a range that leaves it no room beside.
      expect(
        screen.getByText('Video generation unit price').parentElement
      ).toHaveClass('flex-wrap')
    }
  )

  test.each([
    { by: 'ratio', video: videoByRatio },
    { by: 'group prices', video: videoByGroupPrices },
  ])(
    'by $by, in US dollars, stays on one line beside its label while the narrowest card holds it',
    async ({ video }) => {
      showSite('USD')

      await renderAt('/pricing', {
        ...pricingData,
        data: [video(123.4567, 1234.5678, 2469.1358)],
      })

      expect(await screen.findByText('$123.4567 – $2,469.1358')).toHaveClass(
        'whitespace-nowrap'
      )
      expect(
        screen.getByText('Video generation unit price').parentElement
      ).not.toHaveClass('flex-wrap')
    }
  )

  test.each([
    { by: 'ratio', video: videoByRatio },
    { by: 'group prices', video: videoByGroupPrices },
  ])(
    'by $by, in US dollars, may break between its two prices when the narrowest card does not hold it',
    async ({ video }) => {
      showSite('USD')

      await renderAt('/pricing', {
        ...pricingData,
        data: [video(1234.5678, 2469.1358, 12345.6789)],
      })

      const lowest = await screen.findByText('$1,234.5678 –')
      const highest = screen.getByText('$12,345.6789')
      expect(lowest).toHaveClass('whitespace-nowrap')
      expect(highest).toHaveClass('whitespace-nowrap')
      expect(
        screen.getByText('Video generation unit price').parentElement
      ).toHaveClass('flex-wrap')
    }
  )
})

test.each([
  { type: 'TOKENS' as const, price: '1,000,000 units', wraps: true },
  { type: 'USD' as const, price: '$2', wraps: false },
])(
  'a token price on the card of a $type site stands under its label when there is no room beside: $wraps',
  async ({ type, price, wraps }) => {
    showSite(type)

    await renderAt('/pricing')

    expect(await screen.findByText(price)).toHaveClass('whitespace-nowrap')
    const row = screen.getByText('Input').parentElement
    expect(row?.classList.contains('flex-wrap')).toBe(wraps)
  }
)

describe("the tier table on a model's page", () => {
  const wrapsInCells = '[&_td_*]:whitespace-normal'
  // A second usage of the same tiers gives the table a second price column.
  const videoWithAudio: PricingModel = {
    ...model,
    billing_mode: 'tiered_expr',
    billing_expr:
      'u("resolution") == "4k" ? tier("4k", u("seconds") * 0.6 + u("audio_seconds") * 0.1) : tier("720p", u("seconds") * 0.1 + u("audio_seconds") * 0.1)',
    billing_usage_schema: {
      ...videoSchema,
      audio_seconds: {
        type: 'number',
        unit: 'second',
        description: { en: 'Audio unit price' },
      },
    },
  }

  test.each([
    { by: 'ratio', video: videoByRatio },
    { by: 'group prices', video: videoByGroupPrices },
  ])(
    'by $by, in quota with one price column, may break its lines inside a cell',
    async ({ video }) => {
      showSite('TOKENS')

      await renderAt('/pricing/example-model', {
        ...pricingData,
        data: [video(0.1, 0.24, 0.6)],
      })

      const price = await screen.findByRole('cell', { name: '300,000 units' })
      expect(price.closest('table')).toHaveClass(wrapsInCells)
    }
  )

  test('in quota with two price columns, keeps each price on one line and scrolls sideways', async () => {
    showSite('TOKENS')

    await renderAt('/pricing/example-model', {
      ...pricingData,
      data: [videoWithAudio],
    })

    const price = await screen.findByRole('cell', { name: '300,000 units' })
    expect(price.closest('table')).not.toHaveClass(wrapsInCells)
  })

  test('in US dollars stays as it was', async () => {
    showSite('USD')

    await renderAt('/pricing/example-model', {
      ...pricingData,
      data: [videoByRatio(0.1, 0.24, 0.6)],
    })

    const price = await screen.findByRole('cell', { name: '$0.6' })
    expect(price.closest('table')).not.toHaveClass(wrapsInCells)
  })
})

/** A site that counts balance in quota, with the operator's pricing views. */
function offerViews(views: unknown, status: Record<string, unknown> = {}) {
  useSystemConfigStore.getState().setConfig(
    mapStatusDataToConfig({
      quota_display_type: 'TOKENS',
      quota_per_unit: 500000,
      custom_currency_symbol: 'L',
      custom_currency_exchange_rate: 250,
      payment_currency_names: { en: 'Coin' },
      pricing_currency_views: views,
      ...status,
    })
  )
}

function pressedView(): string | null | undefined {
  return currencySwitch().querySelector('[aria-pressed="true"]')?.textContent
}

/** Matches an element whose own text, its children's left out, opens with it. */
function priceText(price: string) {
  return (_content: string, node: Element | null) =>
    [...(node?.childNodes ?? [])]
      .filter((child) => child.nodeType === Node.TEXT_NODE)
      .map((child) => child.textContent)
      .join('')
      .startsWith(price)
}

const tieredModel: PricingModel = {
  ...model,
  billing_mode: 'tiered_expr',
  billing_expr:
    'len <= 200000 ? tier("short", p * 2 + c * 8) : tier("long", p * 4 + c * 16)',
}

function pricedByGroup(
  price: Record<string, unknown>,
  overrides: Record<string, unknown> = {}
): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    enable_groups: ['default'],
    headline_group: 'default',
    group_prices: { default: price },
    ...overrides,
  } as unknown as PricingModel
}

describe("the operator's pricing views on a site that counts balance in quota", () => {
  afterEach(() => applyTextOverrides({ interface_text_overrides: {} }))

  test('a visitor reads the first view and finds the others beside the token unit, in the order set', async () => {
    applyTextOverrides({
      interface_text_overrides: { en: { units: 'sample compute units' } },
    })
    offerViews(['CUSTOM', 'USD', 'site'])

    const router = await renderAt('/pricing')

    expect(await screen.findByText('L 500')).toBeVisible()
    const group = currencySwitch()
    expect(
      within(group)
        .getAllByRole('button')
        .map((button) => button.textContent)
    ).toEqual(['Coin', 'USD', 'sample compute units'])
    expect(pressedView()).toBe('Coin')
    expect(group.nextElementSibling).toHaveAccessibleName('Token unit')
    expect(router.state.location.search).toEqual({})
  })

  test('the custom currency goes by its symbol where payments have no name', async () => {
    offerViews(['site', 'CUSTOM'], { payment_currency_names: {} })

    await renderAt('/pricing')

    expect(await screen.findByText('1,000,000 units')).toBeVisible()
    expect(
      within(currencySwitch())
        .getAllByRole('button')
        .map((button) => button.textContent)
    ).toEqual(['units', 'L'])
  })

  // Each kind of price, by ratio as an administrator receives it and by group
  // prices as everyone else does.
  describe.each([
    {
      kind: 'token',
      rows: [model, pricedByGroup({ input: 2, output: 8 })],
      prices: { CUSTOM: 'L 500', USD: '$2', site: '1,000,000 units' },
    },
    {
      kind: 'per-call',
      rows: [
        { ...model, quota_type: 1, model_price: 0.04 } as PricingModel,
        pricedByGroup({ per_request: 0.04 }, { quota_type: 1 }),
      ],
      prices: { CUSTOM: 'L 10', USD: '$0.04', site: '20,000 units' },
    },
    {
      kind: 'tiered',
      rows: [
        tieredModel,
        pricedByGroup(
          {
            input: 2,
            output: 8,
            tiers: [
              {
                input: 2,
                output: 8,
                condition: 'len <= 200000',
                conditions: [{ var: 'len', op: '<=', value: 200000 }],
              },
              { input: 4, output: 16 },
            ],
          },
          { billing_mode: 'tiered_expr' }
        ),
      ],
      prices: { CUSTOM: 'L 500', USD: '$2', site: '1,000,000 units' },
    },
    {
      kind: 'task-priced',
      rows: [videoByRatio(0.1, 0.24, 0.6), videoByGroupPrices(0.1, 0.24, 0.6)],
      prices: { CUSTOM: 'L 25', USD: '$0.1', site: '50,000 units' },
    },
  ])('a $kind model', ({ rows, prices }) => {
    test.each([
      { by: 'ratio', row: rows[0], view: 'CUSTOM' as const },
      { by: 'ratio', row: rows[0], view: 'USD' as const },
      { by: 'ratio', row: rows[0], view: 'site' as const },
      { by: 'group prices', row: rows[1], view: 'CUSTOM' as const },
      { by: 'group prices', row: rows[1], view: 'USD' as const },
      { by: 'group prices', row: rows[1], view: 'site' as const },
    ])(
      'priced by $by reads in the $view view on its card and its page',
      async ({ by, row, view }) => {
        // The breakdown of a tiered price is part of an administrator's page.
        if (by === 'ratio') {
          useAuthStore
            .getState()
            .auth.setUser({ id: 1, username: 'admin', role: 100 })
        }
        offerViews(['CUSTOM', 'USD', 'site'])
        const data = { ...pricingData, data: [row] }
        const others = Object.values(prices).filter((p) => p !== prices[view])
        const router = await renderAt(`/pricing?currency=${view}`, data)

        expect(
          (await screen.findAllByText(priceText(prices[view]))).length
        ).toBeGreaterThan(0)
        for (const other of others) {
          expect(screen.queryByText(priceText(other))).not.toBeInTheDocument()
        }

        act(() =>
          router.history.push(`/pricing/example-model?currency=${view}`)
        )

        expect(
          await screen.findByRole('button', { name: 'Back' })
        ).toBeVisible()
        expect(
          screen.getAllByText(priceText(prices[view])).length
        ).toBeGreaterThan(0)
        for (const other of others) {
          expect(screen.queryByText(priceText(other))).not.toBeInTheDocument()
        }
      }
    )
  })

  test.each([
    { view: 'CUSTOM', caption: 'L / 1M tokens', price: '500' },
    { view: 'USD', caption: 'USD / 1M tokens', price: '2' },
    { view: 'site', caption: 'units / 1M tokens', price: '1,000,000' },
  ])(
    'the table names the $view view under each price',
    async ({ view, caption, price }) => {
      offerViews(['CUSTOM', 'USD', 'site'])

      await renderAt(`/pricing?view=table&currency=${view}`)

      expect(await screen.findByText(caption)).toBeVisible()
      expect(screen.getByText(price)).toBeVisible()
    }
  )

  test.each([
    { link: 'site', kept: 'USD', pressed: 'units', price: '1,000,000 units' },
    { link: 'USD', kept: 'site', pressed: 'USD', price: '$2' },
    { link: 'EUR', kept: 'USD', pressed: 'USD', price: '$2' },
    { link: undefined, kept: 'USD', pressed: 'USD', price: '$2' },
    { link: undefined, kept: 'EUR', pressed: 'Coin', price: 'L 500' },
    { link: undefined, kept: undefined, pressed: 'Coin', price: 'L 500' },
  ])(
    'with $link in the link and $kept kept by the browser the $pressed view shows',
    async ({ link, kept, pressed, price }) => {
      if (kept) localStorage.setItem('pricing-currency-view', kept)
      offerViews(['CUSTOM', 'USD', 'site'])

      await renderAt(link ? `/pricing?currency=${link}` : '/pricing')

      expect(await screen.findByText(price)).toBeVisible()
      expect(pressedView()).toBe(pressed)
    }
  )

  test('a view the site does not offer is ignored, in the link and in the browser', async () => {
    localStorage.setItem('pricing-currency-view', 'CUSTOM')
    offerViews(['USD', 'site'])

    await renderAt('/pricing?currency=CUSTOM')

    expect(await screen.findByText('$2')).toBeVisible()
    expect(pressedView()).toBe('USD')
  })

  test.each([0, -1])(
    'the custom currency is not offered at a rate of %s',
    async (rate) => {
      offerViews(['CUSTOM', 'USD', 'site'], {
        custom_currency_exchange_rate: rate,
      })

      await renderAt('/pricing?currency=CUSTOM')

      expect(await screen.findByText('$2')).toBeVisible()
      expect(
        within(currencySwitch())
          .getAllByRole('button')
          .map((button) => button.textContent)
      ).toEqual(['USD', 'units'])
    }
  )

  test("a click keeps the view for the pricing pages and writes it in the link, not in the viewer's choice", async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'viewer',
      role: 1,
      setting: '{"display_currency":"site"}',
    })
    const put = vi.spyOn(api, 'put')
    offerViews(['CUSTOM', 'USD', 'site'])
    const router = await renderAt('/pricing')
    const entries = router.history.length

    await userEvent.click(await screen.findByRole('button', { name: 'USD' }))

    expect(await screen.findByText('$2')).toBeVisible()
    expect(router.state.location.search).toEqual({ currency: 'USD' })
    expect(router.history.length).toBe(entries)
    expect(localStorage.getItem('pricing-currency-view')).toBe('USD')

    await userEvent.click(screen.getByRole('button', { name: 'Coin' }))

    expect(await screen.findByText('L 500')).toBeVisible()
    expect(router.state.location.search).toEqual({ currency: 'CUSTOM' })
    expect(localStorage.getItem('pricing-currency-view')).toBe('CUSTOM')
    expect(useDisplayCurrencyStore.getState().displayCurrency).toBe('site')
    expect(put).not.toHaveBeenCalled()
  })

  test.each(['CUSTOM', 'USD'])(
    'leaving the pricing pages from the %s view gives every other page the quota again',
    async (view) => {
      preferCurrency('USD')
      offerViews(['CUSTOM', 'USD', 'site'])
      const router = await renderAt(`/pricing?currency=${view}`)
      await screen.findByRole('group', { name: 'Currency' })
      expect(formatQuotaWithCurrency(750_000)).not.toBe('750,000')

      act(() => router.history.push('/elsewhere'))

      expect(await screen.findByText('Balance 750,000')).toBeVisible()
      expect(formatQuotaWithCurrency(750_000)).toBe('750,000')
    }
  )

  test.each(['/pricing', '/pricing?currency=USD', '/pricing/example-model'])(
    'a viewer who reads usage in US dollars sees %s in quota with no switch, until the operator offers views',
    async (path) => {
      preferCurrency('USD')
      offerViews([], { quota_usd_view: true })
      const router = await renderAt(path)

      expect(
        (await screen.findAllByText(priceText('1,000,000 units'))).length
      ).toBeGreaterThan(0)
      expect(
        screen.queryByRole('group', { name: 'Currency' })
      ).not.toBeInTheDocument()

      act(() => router.history.push('/elsewhere'))
      expect(await screen.findByText('Balance $1.5')).toBeVisible()
    }
  )

  test('a viewer who reads usage in US dollars gets them again after the custom currency', async () => {
    preferCurrency('USD')
    offerViews(['CUSTOM', 'USD', 'site'], { quota_usd_view: true })
    const router = await renderAt('/pricing')
    expect(await screen.findByText('L 500')).toBeVisible()

    act(() => router.history.push('/elsewhere'))

    expect(await screen.findByText('Balance $1.5')).toBeVisible()
  })

  test("a model's page has the switch too, and the list opens in the view picked there", async () => {
    offerViews(['CUSTOM', 'USD', 'site'])
    const router = await renderAt('/pricing/example-model')
    expect((await screen.findAllByText('L 500')).length).toBeGreaterThan(0)
    expect(pressedView()).toBe('Coin')

    await userEvent.click(screen.getByRole('button', { name: 'USD' }))

    expect((await screen.findAllByText('$2')).length).toBeGreaterThan(0)
    expect(screen.queryByText('L 500')).not.toBeInTheDocument()
    expect(router.state.location.search).toEqual({ currency: 'USD' })

    await userEvent.click(screen.getByRole('button', { name: 'Back' }))

    expect(await screen.findByText('$2')).toBeVisible()
    expect(pressedView()).toBe('USD')
  })

  test('no view has a top-up price: a link that asks for one changes no price', async () => {
    offerViews(['CUSTOM', 'USD', 'site'], {})

    await renderAt('/pricing?rechargePrice=true')

    expect(await screen.findByText('L 500')).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Price display mode' })
    ).not.toBeInTheDocument()
  })

  test('the line about prices in the custom currency shows in that view only, where the site words it', async () => {
    applyTextOverrides({
      interface_text_overrides: {
        en: { Pricing_currency_note: 'At the rate of this moment' },
      },
    })
    offerViews(['CUSTOM', 'USD', 'site'])
    await renderAt('/pricing')
    expect(await screen.findByText('At the rate of this moment')).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: 'USD' }))

    expect(await screen.findByText('$2')).toBeVisible()
    expect(
      screen.queryByText('At the rate of this moment')
    ).not.toBeInTheDocument()
  })

  test('the line about prices in the custom currency ships empty', async () => {
    offerViews(['CUSTOM', 'USD', 'site'])

    await renderAt('/pricing')

    expect(await screen.findByText('L 500')).toBeVisible()
    expect(document.body).not.toHaveTextContent('Pricing_currency_note')
  })

  test('with no view set the quota shows alone, whatever the link and the browser say', async () => {
    localStorage.setItem('pricing-currency-view', 'USD')
    offerViews([])

    await renderAt('/pricing?currency=CUSTOM')

    expect(await screen.findByText('1,000,000 units')).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Currency' })
    ).not.toBeInTheDocument()
  })
})

test("on a site of a currency of its own the operator's views take the place of the viewer's choice", async () => {
  preferCurrency('USD')
  offerViews(['site', 'USD'], { quota_display_type: 'CUSTOM' })

  await renderAt('/pricing')

  expect(await screen.findByText('L 500')).toBeVisible()
  expect(pressedView()).toBe('L')
  expect(useDisplayCurrencyStore.getState().displayCurrency).toBe('USD')
})

// standard may use the first model only; the second is in partner alone.
const notedData: PricingData = {
  ...pricingData,
  group_ratio: undefined,
  usable_group: {
    standard: { desc: '', ratio: 1 },
    partner: { desc: '', ratio: 1 },
    basic: { desc: '', ratio: 1 },
  },
  own_groups: ['standard'],
  viewer_group: 'standard',
  group_labels: { partner: { en: 'Partner plan', fr: 'Forfait partenaire' } },
  group_notes: {
    standard: { en: 'These are base prices.', fr: 'Prix de base.' },
    partner: { en: 'These are partner prices.' },
  },
  data: [
    pricedByGroup(
      { input: 2, output: 8 },
      {
        model_name: 'shared-model',
        enable_groups: ['standard', 'partner', 'basic'],
        headline_group: 'standard',
        group_prices: {
          standard: { input: 2, output: 8 },
          partner: { input: 1, output: 4 },
          basic: { input: 3, output: 12 },
        },
      }
    ),
    pricedByGroup(
      {},
      {
        id: 2,
        model_name: 'partner-model',
        enable_groups: ['partner'],
        headline_group: 'partner',
        group_prices: { partner: { input: 1, output: 4 } },
      }
    ),
  ],
}

// The same models as an administrator receives them, priced by ratio.
const notedDataByRatio: PricingData = {
  ...notedData,
  group_ratio: { standard: 1, partner: 0.5, basic: 1.5 },
  data: [
    {
      ...model,
      model_name: 'shared-model',
      enable_groups: ['standard', 'partner', 'basic'],
    },
    {
      ...model,
      id: 2,
      model_name: 'partner-model',
      enable_groups: ['partner'],
    },
  ],
}

describe('the note about whose prices the list shows', () => {
  beforeEach(() => showSite('USD'))

  function pricedForPartner(): HTMLElement[] {
    return screen.queryAllByText('Price for Partner plan')
  }

  test.each([
    { by: 'group prices', view: 'card', data: notedData },
    { by: 'group prices', view: 'table', data: notedData },
    { by: 'ratio', view: 'card', data: notedDataByRatio },
    { by: 'ratio', view: 'table', data: notedDataByRatio },
  ])(
    "in the $view view, priced by $by, a visitor reads the note of the group of new accounts and a tag on the other group's model",
    async ({ view, data }) => {
      await renderAt(`/pricing?view=${view}`, data)

      expect(await screen.findByRole('note')).toHaveTextContent(
        /^These are base prices\.$/
      )
      const [tag, ...others] = pricedForPartner()
      expect(tag).toBeVisible()
      expect(others).toHaveLength(0)
      const model = screen.getByText('partner-model')
      expect(
        model.closest(view === 'table' ? 'tr' : '[data-slot="card"]')
      ).toContainElement(tag)
    }
  )

  test("a member of another group reads that group's note, and no tag on its models", async () => {
    await renderAt('/pricing', {
      ...notedData,
      own_groups: ['partner', 'standard'],
      viewer_group: 'partner',
    })

    expect(await screen.findByRole('note')).toHaveTextContent(
      'These are partner prices.'
    )
    expect(pricedForPartner()).toHaveLength(0)
  })

  test('the group filter decides it, from the link and by a click', async () => {
    await renderAt('/pricing?group=partner', notedData)
    expect(await screen.findByRole('note')).toHaveTextContent(
      'These are partner prices.'
    )
    expect(pricedForPartner()).toHaveLength(0)

    await userEvent.click(screen.getByRole('button', { name: /^standard/ }))

    expect(screen.getByRole('note')).toHaveTextContent('These are base prices.')
  })

  test.each([
    { name: 'without a note', data: { ...notedData, viewer_group: 'basic' } },
    {
      name: 'with a blank note',
      data: { ...notedData, group_notes: { standard: { en: '  ' } } },
    },
    {
      name: 'of a server that sends no notes',
      data: { ...notedData, group_notes: undefined },
    },
    { name: 'that is not listed', data: { ...notedData, viewer_group: '' } },
  ])('a group $name shows no line and no tag', async ({ data }) => {
    await renderAt('/pricing', data)

    expect(await screen.findByText('partner-model')).toBeVisible()
    expect(screen.queryByRole('note')).not.toBeInTheDocument()
    expect(pricedForPartner()).toHaveLength(0)
  })

  test.each([
    { viewer: 'standard', text: 'Prix de base.' },
    { viewer: 'partner', text: 'These are partner prices.' },
  ])(
    'in French the note of $viewer reads "$text", in English where it has no French text',
    async ({ viewer, text }) => {
      await act(() => i18next.changeLanguage('fr'))
      try {
        await renderAt('/pricing', { ...notedData, viewer_group: viewer })

        expect(await screen.findByRole('note')).toHaveTextContent(text)
      } finally {
        await act(() => i18next.changeLanguage('en'))
      }
    }
  )

  test('stands above the line about the custom currency', async () => {
    applyTextOverrides({
      interface_text_overrides: {
        en: { Pricing_currency_note: 'At the rate of this moment' },
      },
    })
    offerViews(['CUSTOM', 'USD'])

    await renderAt('/pricing', notedData)

    await screen.findByText('At the rate of this moment')
    expect(screen.getAllByRole('note').map((note) => note.textContent)).toEqual(
      ['These are base prices.', 'At the rate of this moment']
    )
    applyTextOverrides({ interface_text_overrides: {} })
  })
})
