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
import { describe, expect, test } from 'vitest'

import { withPaymentCurrencyName } from '../currency'
import { mapStatusDataToConfig } from '../status-query'

const FSI = '\u2068'
const PDI = '\u2069'
const RLM = '\u200F'

describe('payment display settings from /api/status', () => {
  test('a status without them is the unset setting', () => {
    expect(mapStatusDataToConfig({}).payment).toEqual({
      currencyNames: {},
      planPriceByTopupPrice: false,
      topupPrice: 1,
      taxPercent: 0,
      helpLink: '',
      noticeLink: '',
      planTabs: [],
      epaySameWindow: false,
    })
  })

  test('keeps the names of shipped languages, trimmed, and the plan price switch', () => {
    const config = mapStatusDataToConfig({
      payment_currency_names: {
        en: ' Coin ',
        fr: 'Pièce',
        xx: 'X',
        ja: '',
        vi: 7,
      },
      plan_price_by_topup_price: true,
      price: 1250,
      payment_tax_percent: 10,
    })

    expect(config.payment).toEqual({
      currencyNames: { en: 'Coin', fr: 'Pièce' },
      planPriceByTopupPrice: true,
      topupPrice: 1250,
      taxPercent: 10,
      helpLink: '',
      noticeLink: '',
      planTabs: [],
      epaySameWindow: false,
    })
  })

  test('an Epay payment stays in the window only when the site says so with true', () => {
    expect(
      mapStatusDataToConfig({ epay_same_window: true }).payment?.epaySameWindow
    ).toBe(true)
    for (const value of [false, 'true', 1, null]) {
      expect(
        mapStatusDataToConfig({ epay_same_window: value }).payment
          ?.epaySameWindow
      ).toBe(false)
    }
  })

  test('a malformed setting is the unset setting', () => {
    const config = mapStatusDataToConfig({
      payment_currency_names: ['Coin'],
      plan_price_by_topup_price: 'true',
      price: 'free',
      payment_tax_percent: 'ten',
    })

    expect(config.payment).toEqual({
      currencyNames: {},
      planPriceByTopupPrice: false,
      topupPrice: 1,
      taxPercent: 0,
      helpLink: '',
      noticeLink: '',
      planTabs: [],
      epaySameWindow: false,
    })
  })
  test.each([
    'https://docs.example.com/buying',
    'http://docs.example.com/buying?lang=xx#units',
    '/docs/buying',
  ])('keeps the purchase help link %s', (link) => {
    const config = mapStatusDataToConfig({ purchase_help_link: ` ${link} ` })

    expect(config.payment?.helpLink).toBe(link)
  })

  test.each([
    'javascript:alert(1)',
    '//other.example.com/buying',
    '/\\\\other.example.com',
    'docs/buying',
    'ftp://docs.example.com/buying',
    7,
    null,
  ])('a purchase help link of %s is no link', (link) => {
    const config = mapStatusDataToConfig({ purchase_help_link: link })

    expect(config.payment?.helpLink).toBe('')
  })

  test('keeps the notice link of the purchase page', () => {
    const config = mapStatusDataToConfig({
      purchase_notice_link: ' /user-agreement ',
    })

    expect(config.payment?.noticeLink).toBe('/user-agreement')
  })

  test('a notice link that is not a web address is none', () => {
    const config = mapStatusDataToConfig({
      purchase_notice_link: 'javascript:alert(1)',
    })

    expect(config.payment?.noticeLink).toBe('')
  })

  test('keeps the plan tabs in their order, with their texts', () => {
    const config = mapStatusDataToConfig({
      subscription_plan_tabs: [
        { group: ' pro ', label: { en: 'Pro' }, tagline: { en: 'Heavy use' } },
        { group: '' },
      ],
    })

    expect(config.payment?.planTabs).toEqual([
      { group: 'pro', label: { en: 'Pro' }, tagline: { en: 'Heavy use' } },
      { group: '' },
    ])
  })

  test.each([
    ['is not a list', { group: 'pro' }],
    ['holds a tab without a group', [{ label: { en: 'Pro' } }]],
    ['names a group twice', [{ group: 'pro' }, { group: 'pro ' }]],
    ['has a label that is one text', [{ group: 'pro', label: 'Pro' }]],
    [
      'has a tagline text that is no text',
      [{ group: 'pro', tagline: { en: 7 } }],
    ],
  ])('a plan tabs value that %s is no tabs', (_name, tabs) => {
    const config = mapStatusDataToConfig({ subscription_plan_tabs: tabs })

    expect(config.payment?.planTabs).toEqual([])
  })

  test.each([-5, Number.POSITIVE_INFINITY])(
    'a tax percent of %s is no tax',
    (percent) => {
      const config = mapStatusDataToConfig({ payment_tax_percent: percent })

      expect(config.payment?.taxPercent).toBe(0)
    }
  )
})

describe('pricing views from /api/status', () => {
  test('keeps the known views in their order', () => {
    const config = mapStatusDataToConfig({
      pricing_currency_views: ['site', 'CUSTOM', 'USD'],
    })

    expect(config.pricingCurrencyViews).toEqual(['site', 'CUSTOM', 'USD'])
  })

  test.each([
    ['is missing', undefined],
    ['is not a list', 'USD'],
    ['is empty', []],
    ['holds no known view', ['EUR', 7, null]],
  ])('a value that %s offers no view', (_name, views) => {
    const config = mapStatusDataToConfig({ pricing_currency_views: views })

    expect(config.pricingCurrencyViews).toEqual([])
  })
})

describe('withPaymentCurrencyName', () => {
  test('follows the amount with the name', () => {
    expect(withPaymentCurrencyName('6,250', 'Coin')).toBe('6,250 Coin')
  })

  test('without a name the amount stands alone', () => {
    expect(withPaymentCurrencyName('6,250', '')).toBe('6,250')
  })

  test('isolates a name in a right-to-left script from the digits around it', () => {
    expect(withPaymentCurrencyName('6,250', 'ש"ח')).toContain(
      `6,250 ${FSI}ש"ח${PDI}`
    )
  })

  // A translation may wrap the amount in a first-strong isolate. Digits and
  // a nested isolate are not strong, so without a strong character of its own
  // the amount would run left to right there, the name before the number.
  test('an amount with a right-to-left name opens with a right-to-left mark', () => {
    expect(withPaymentCurrencyName('6,250', 'ש"ח')).toBe(
      `${RLM}6,250 ${FSI}ש"ח${PDI}`
    )
  })

  test('an amount with a left-to-right name carries no mark', () => {
    expect(withPaymentCurrencyName('6,250', 'Coin')).not.toContain(RLM)
  })
})
