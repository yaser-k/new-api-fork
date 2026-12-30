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
import type { TFunction } from 'i18next'
import { afterEach, describe, expect, test } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyConfig,
} from '@/stores/system-config-store'

import type { ApiKey } from '../../types'
import {
  getApiKeyFormDefaultValues,
  getApiKeyFormSchema,
  transformApiKeyToFormDefaults,
  transformFormDataToPayload,
} from '../api-key-form'

const t = ((key: string) => key) as TFunction

const QUOTA_PER_UNIT = 500_000

// One US dollar is 500,000 units; the two currencies are worth less than it.
const displayTypes: [string, Partial<CurrencyConfig>][] = [
  ['units', { quotaDisplayType: 'TOKENS' }],
  ['US dollars', { quotaDisplayType: 'USD' }],
  ['yuan', { quotaDisplayType: 'CNY', usdExchangeRate: 7 }],
  [
    'a custom currency',
    { quotaDisplayType: 'CUSTOM', customCurrencyExchangeRate: 100 },
  ],
]

function showQuotaIn(currency: Partial<CurrencyConfig>) {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaPerUnit: QUOTA_PER_UNIT,
      ...currency,
    },
  })
}

const limitedKey: ApiKey = {
  id: 1,
  name: 'limited',
  key: 'sk-test',
  status: 1,
  remain_quota: 2 * QUOTA_PER_UNIT,
  used_quota: 0,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  group: 'default',
  auto_groups: null,
  cross_group_retry: false,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  allow_user_quota_query: false,
}

afterEach(() => {
  localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

describe('the limit of a new key', () => {
  test.each(displayTypes)(
    'is asked for, not pre-filled, once the key is no longer unlimited, with quota shown in %s',
    (_name, currency) => {
      showQuotaIn(currency)
      const form = {
        ...getApiKeyFormDefaultValues(false),
        name: 'my key',
        unlimited_quota: false,
      }

      const checked = getApiKeyFormSchema(t).safeParse(form)

      expect(form.remain_quota_dollars).toBeUndefined()
      expect(checked.success).toBe(false)
      expect(checked.error?.issues).toEqual([
        expect.objectContaining({
          path: ['remain_quota_dollars'],
          message: 'Quota must be zero or greater',
        }),
      ])
    }
  )

  test.each([
    ['units', displayTypes[0][1], 250_000, 250_000],
    ['US dollars', displayTypes[1][1], 2, 2 * QUOTA_PER_UNIT],
    ['yuan', displayTypes[2][1], 14, 2 * QUOTA_PER_UNIT],
    ['a custom currency', displayTypes[3][1], 200, 2 * QUOTA_PER_UNIT],
  ])(
    'is sent as typed, with quota shown in %s',
    (_name, currency, typed, units) => {
      showQuotaIn(currency)
      const form = {
        ...getApiKeyFormDefaultValues(false),
        name: 'my key',
        unlimited_quota: false,
        remain_quota_dollars: typed,
      }

      expect(getApiKeyFormSchema(t).safeParse(form).success).toBe(true)
      expect(transformFormDataToPayload(form)).toMatchObject({
        unlimited_quota: false,
        remain_quota: units,
      })
    }
  )

  test('is not sent while the key stays unlimited', () => {
    const form = { ...getApiKeyFormDefaultValues(false), name: 'my key' }

    expect(getApiKeyFormSchema(t).safeParse(form).success).toBe(true)
    expect(transformFormDataToPayload(form)).toMatchObject({
      unlimited_quota: true,
      remain_quota: 0,
    })
  })
})

describe('the limit of an edited key', () => {
  test.each([
    ['units', displayTypes[0][1], 2 * QUOTA_PER_UNIT],
    ['US dollars', displayTypes[1][1], 2],
    ['yuan', displayTypes[2][1], 14],
    ['a custom currency', displayTypes[3][1], 200],
  ])('is the stored one, with quota shown in %s', (_name, currency, shown) => {
    showQuotaIn(currency)

    expect(transformApiKeyToFormDefaults(limitedKey).remain_quota_dollars).toBe(
      shown
    )
  })

  test('is asked for when an unlimited key is given one', () => {
    const form = transformApiKeyToFormDefaults({
      ...limitedKey,
      remain_quota: 0,
      unlimited_quota: true,
    })

    expect(form.remain_quota_dollars).toBeUndefined()
    expect(
      getApiKeyFormSchema(t).safeParse({ ...form, unlimited_quota: false })
        .success
    ).toBe(false)
  })
})
