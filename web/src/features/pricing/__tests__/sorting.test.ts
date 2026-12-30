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
import { useSearch } from '@tanstack/react-router'
import { renderHook } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { SORT_OPTIONS } from '../constants'
import { useFilters } from '../hooks/use-filters'
import {
  compareModelUsage,
  filterAndSortModels,
  sortModels,
} from '../lib/filters'
import type { ModelOrder, PricingModel } from '../types'

vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  useSearch: vi.fn(() => ({})),
}))

afterEach(() => {
  vi.mocked(useSearch).mockReturnValue({})
})

function pricingModel(
  modelName: string,
  overrides: Partial<PricingModel>
): PricingModel {
  return {
    id: 1,
    model_name: modelName,
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['default'],
    ...overrides,
  }
}

const models = [
  pricingModel('legacy-ratio', { model_ratio: 1, completion_ratio: 4 }),
  pricingModel('legacy-per-call', { quota_type: 1, model_price: 0.05 }),
  pricingModel('expr-tokens', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", p * 1 + c * 10)',
  }),
  pricingModel('expr-long-context', {
    billing_mode: 'tiered_expr',
    billing_expr:
      'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)',
  }),
  pricingModel('expr-input-only', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", p * 0.1)',
  }),
  pricingModel('expr-fixed', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("request", fixed(0.02))',
  }),
  pricingModel('expr-task', {
    billing_mode: 'tiered_expr',
    billing_expr: 'tier("base", u("seconds") * 0.1)',
    billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
    billing_usage_examples: [{ label: '5s', facts: { seconds: 5 } }],
  }),
]

describe('price sorting', () => {
  test.each([
    [
      SORT_OPTIONS.INPUT_PRICE_LOW,
      [
        'expr-input-only',
        'expr-tokens',
        'legacy-ratio',
        'expr-long-context',
        'legacy-per-call',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.INPUT_PRICE_HIGH,
      [
        'expr-long-context',
        'legacy-ratio',
        'expr-tokens',
        'expr-input-only',
        'legacy-per-call',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.OUTPUT_PRICE_LOW,
      [
        'legacy-ratio',
        'expr-tokens',
        'expr-long-context',
        'legacy-per-call',
        'expr-input-only',
        'expr-fixed',
        'expr-task',
      ],
    ],
    [
      SORT_OPTIONS.REQUEST_PRICE_HIGH,
      [
        'expr-task',
        'legacy-per-call',
        'expr-fixed',
        'legacy-ratio',
        'expr-tokens',
        'expr-long-context',
        'expr-input-only',
      ],
    ],
  ])(
    '%s compares base prices across legacy and expression billing and keeps unpriced models last',
    (sortBy, expected) => {
      expect(sortModels(models, sortBy).map((m) => m.model_name)).toEqual(
        expected
      )
    }
  )
})

describe('price sorting with a group chosen', () => {
  // A row as a customer receives it: prices per group and no ratio.
  function groupPriced(
    modelName: string,
    overrides: Partial<PricingModel>
  ): PricingModel {
    return {
      id: 1,
      model_name: modelName,
      quota_type: 0,
      enable_groups: [],
      ...overrides,
    }
  }

  // Sold in two groups, the dearer one being the headline, beside models sold
  // in the cheaper group only.
  const groupModels = [
    groupPriced('both-groups', {
      enable_groups: ['default', 'vip'],
      headline_group: 'default',
      group_prices: {
        default: { input: 1, output: 2 },
        vip: { input: 0.5, output: 1 },
      },
    }),
    groupPriced('vip-only', {
      enable_groups: ['vip'],
      headline_group: 'vip',
      group_prices: { vip: { input: 0.9, output: 1.8 } },
    }),
    groupPriced('both-groups-per-call', {
      quota_type: 1,
      enable_groups: ['default', 'vip'],
      headline_group: 'default',
      group_prices: {
        default: { per_request: 0.04 },
        vip: { per_request: 0.01 },
      },
    }),
    groupPriced('vip-only-per-call', {
      quota_type: 1,
      enable_groups: ['vip'],
      headline_group: 'vip',
      group_prices: { vip: { per_request: 0.03 } },
    }),
  ]

  function sortedNames(group: string, sortBy: string): string[] {
    return filterAndSortModels(groupModels, {
      search: '',
      vendor: 'all',
      group,
      quotaType: 'all',
      endpointType: 'all',
      tag: 'all',
      sortBy,
    }).map((m) => m.model_name)
  }

  test.each([
    [SORT_OPTIONS.INPUT_PRICE_LOW, ['both-groups', 'vip-only']],
    [SORT_OPTIONS.OUTPUT_PRICE_HIGH, ['vip-only', 'both-groups']],
    [
      SORT_OPTIONS.REQUEST_PRICE_LOW,
      ['both-groups-per-call', 'vip-only-per-call'],
    ],
  ])('%s follows the prices of the chosen group', (sortBy, expected) => {
    expect(sortedNames('vip', sortBy).slice(0, 2)).toEqual(expected)
  })

  test.each([
    [SORT_OPTIONS.INPUT_PRICE_LOW, ['vip-only', 'both-groups']],
    [
      SORT_OPTIONS.REQUEST_PRICE_LOW,
      ['vip-only-per-call', 'both-groups-per-call'],
    ],
  ])(
    '%s keeps the headline prices with no group chosen',
    (sortBy, expected) => {
      expect(sortedNames('all', sortBy).slice(0, 2)).toEqual(expected)
    }
  )
})

test('sorts a plugin model by the token price its ordinary requests pay', () => {
  // Ratio 0.25 is $0.5 / 1M input tokens; the plugin has no price.
  const dualUse = pricingModel('dual-use', {
    model_ratio: 0.25,
    completion_ratio: 4,
    billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
    ordinary_pricing: true,
    billing_plugin_variants: [
      {
        plugin_key: 'alpha',
        plugin_name: 'Alpha',
        billing_mode: 'tiered_expr',
        billing_expr: '',
        billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
      },
    ],
  })
  expect(
    sortModels([...models, dualUse], SORT_OPTIONS.INPUT_PRICE_LOW).map(
      (m) => m.model_name
    )
  ).toEqual([
    'expr-input-only',
    'dual-use',
    'expr-tokens',
    'legacy-ratio',
    'expr-long-context',
    'legacy-per-call',
    'expr-fixed',
    'expr-task',
  ])
})

describe('model order sorting', () => {
  const squareModels = ['beta', 'Alpha', 'delta', 'gamma'].map((name) =>
    pricingModel(name, {})
  )
  const order: ModelOrder = {
    recommended: ['retired', 'gamma', 'beta'],
    requests: ['delta', 'gamma'],
    tokens: [],
  }
  const nameOrder = ['Alpha', 'beta', 'delta', 'gamma']

  test.each([
    [SORT_OPTIONS.RECOMMENDED, order, ['gamma', 'beta', 'Alpha', 'delta']],
    [SORT_OPTIONS.MOST_REQUESTS, order, ['delta', 'gamma', 'Alpha', 'beta']],
    [SORT_OPTIONS.MOST_TOKENS, order, nameOrder],
    [SORT_OPTIONS.RECOMMENDED, undefined, nameOrder],
  ])(
    '%s puts listed models first and the rest by name',
    (sortBy, modelOrder, expected) => {
      expect(
        sortModels(squareModels, sortBy, modelOrder).map((m) => m.model_name)
      ).toEqual(expected)
    }
  )

  test('defaults to the recommended order without a sort in the link', () => {
    const { result } = renderHook(() => useFilters(squareModels, order))

    expect(result.current.sortBy).toBe(SORT_OPTIONS.RECOMMENDED)
    expect(result.current.filteredModels.map((m) => m.model_name)).toEqual([
      'gamma',
      'beta',
      'Alpha',
      'delta',
    ])
  })

  test('keeps name order for old links with sort=name', () => {
    vi.mocked(useSearch).mockReturnValue({ sort: 'name' })

    const { result } = renderHook(() => useFilters(squareModels, order))

    expect(result.current.filteredModels.map((m) => m.model_name)).toEqual(
      nameOrder
    )
  })

  test('breaks usage ties like the server and lists unused models by name', () => {
    const rows = [
      { name: 'gamma', usage: 5 },
      { name: 'Zeta', usage: 0 },
      { name: 'Kappa', usage: 5 },
      { name: 'beta', usage: 0 },
      { name: 'delta', usage: 9 },
    ]

    // The server lists Kappa before gamma (byte order); unused models
    // follow the name sort, which puts beta before Zeta.
    expect(rows.sort(compareModelUsage).map((row) => row.name)).toEqual([
      'delta',
      'Kappa',
      'gamma',
      'beta',
      'Zeta',
    ])
  })
})
