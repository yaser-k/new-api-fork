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
import {
  formatBillingCurrencyFromUSD,
  getCurrencyDisplay,
  type CurrencyFormatOptions,
} from '@/lib/currency'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { QUOTA_TYPE_VALUES, TOKEN_UNIT_DIVISORS } from '../constants'
import type { PricingModel, TokenUnit, PriceType } from '../types'
import {
  getSummaryGroupPrice,
  groupRequestPrice,
  groupTokenPrice,
  hasGroupPrices,
} from './group-prices'
import { getConfiguredGroupRatio, getDisplayGroupRatio } from './model-helpers'

// ----------------------------------------------------------------------------
// Price Calculation Utilities
// ----------------------------------------------------------------------------

/**
 * Calculate token price in USD.
 *
 * Returns NaN when the required ratio field is missing/null so callers can
 * skip rendering that price type.
 */
export function calculateTokenPrice(
  model: PricingModel,
  type: PriceType,
  ratio: number
): number {
  const base = (model.model_ratio ?? Number.NaN) * 2 * ratio

  switch (type) {
    case 'input':
      return base
    case 'output':
      return base * (model.completion_ratio ?? Number.NaN)
    case 'cache':
      return hasRatio(model.cache_ratio)
        ? base * Number(model.cache_ratio)
        : Number.NaN
    case 'create_cache':
      return hasRatio(model.create_cache_ratio)
        ? base * Number(model.create_cache_ratio)
        : Number.NaN
    case 'image':
      return hasRatio(model.image_ratio)
        ? base * Number(model.image_ratio)
        : Number.NaN
    case 'audio_input':
      return hasRatio(model.audio_ratio)
        ? base * Number(model.audio_ratio)
        : Number.NaN
    case 'audio_output':
      return hasRatio(model.audio_ratio) &&
        hasRatio(model.audio_completion_ratio)
        ? base *
            Number(model.audio_ratio) *
            Number(model.audio_completion_ratio)
        : Number.NaN
  }
}

function hasRatio(value: number | null | undefined): boolean {
  return value !== undefined && value !== null && Number.isFinite(Number(value))
}

/**
 * Apply recharge rate to price
 *
 * priceRate represents how much users need to recharge (in the display currency)
 * to get 1 USD credit. usdExchangeRate is the real exchange rate.
 *
 * The returned value will be formatted by formatBillingCurrencyFromUSD, which will
 * multiply by the display currency's exchange rate.
 *
 * Examples:
 *
 * 1. Display currency = USD:
 *    - Model: 1 USD
 *    - priceRate = 0.5 (recharge $0.5 to get $1 credit)
 *    - usdExchangeRate = 1
 *    - Return: 1 × 0.5 / 1 = 0.5
 *    - formatBillingCurrencyFromUSD(0.5) → $0.5 ✓
 *
 * 2. Display currency = CNY:
 *    - Model: 1 USD
 *    - priceRate = 4 (recharge ¥4 to get $1 credit)
 *    - usdExchangeRate = 7 (real rate: 1 USD = ¥7)
 *    - Return: 1 × 4 / 7 = 0.571
 *    - formatBillingCurrencyFromUSD(0.571) → 0.571 × 7 = ¥4 ✓
 *    - Normal price: ¥7, Recharge price: ¥4 (cheaper!)
 */
export function applyRechargeRate(
  price: number,
  showWithRecharge: boolean,
  priceRate: number,
  usdExchangeRate: number
): number {
  // Quota use does not depend on what a top-up costs, also where a page shows
  // it in a currency.
  const { siteCurrency } = useSystemConfigStore.getState().config
  if (!showWithRecharge || siteCurrency.quotaDisplayType === 'TOKENS') {
    return price
  }
  return (price * priceRate) / usdExchangeRate
}

/**
 * Fraction digits of a listed price of 1 or more whose fraction is too small to
 * matter, or undefined where the digits asked for stay.
 */
function getListedPriceDigits(priceInUSD: number): number | undefined {
  const { meta } = getCurrencyDisplay()
  if (meta.kind === 'tokens') {
    return priceInUSD * meta.quotaPerUnit >= 1000 ? 0 : undefined
  }
  // A custom currency of which a dollar buys thousands.
  if (meta.kind === 'custom' && meta.exchangeRate >= 1000) {
    return priceInUSD * meta.exchangeRate >= 100 ? 0 : 2
  }
  return undefined
}

/**
 * Format a price the pricing pages list. It is read for its size, so digits
 * that say nothing about it are left out: on a site that counts balance in
 * quota, a price of 1,000 quota or more is a whole number; in a custom currency
 * of 1,000 or more to the US dollar, a price of 100 or more is a whole number
 * and one from 1 to 100 has two digits. Every other price and, with
 * `exactQuota`, every price keep the digits asked for.
 */
export function formatListedPrice(
  priceInUSD: number,
  options: CurrencyFormatOptions & { exactQuota?: boolean }
): string {
  const digitsLarge = options.exactQuota
    ? undefined
    : getListedPriceDigits(priceInUSD)
  return formatBillingCurrencyFromUSD(
    priceInUSD,
    digitsLarge === undefined ? options : { ...options, digitsLarge }
  )
}

/**
 * Format token-based price for display
 */
export function formatPrice(
  model: PricingModel,
  type: PriceType,
  tokenUnit: TokenUnit,
  showWithRecharge = false,
  priceRate = 1,
  usdExchangeRate = 1,
  selectedGroup?: string,
  showCurrencySymbol = true
): string {
  if (model.quota_type === QUOTA_TYPE_VALUES.REQUEST) {
    return '-'
  }

  let priceInUSD = hasGroupPrices(model)
    ? groupTokenPrice(getSummaryGroupPrice(model, selectedGroup), type)
    : calculateTokenPrice(
        model,
        type,
        getDisplayGroupRatio(model, selectedGroup)
      )
  priceInUSD = applyRechargeRate(
    priceInUSD,
    showWithRecharge,
    priceRate,
    usdExchangeRate
  )

  const price = priceInUSD / TOKEN_UNIT_DIVISORS[tokenUnit]
  return formatListedPrice(price, {
    showSymbol: showCurrencySymbol,
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

/**
 * Format price for a specific group (token-based)
 */
export function formatGroupPrice(
  model: PricingModel,
  group: string,
  type: PriceType,
  tokenUnit: TokenUnit,
  showWithRecharge = false,
  priceRate = 1,
  usdExchangeRate = 1,
  groupRatio: Record<string, number>
): string {
  if (model.quota_type === QUOTA_TYPE_VALUES.REQUEST) {
    return '-'
  }

  let priceInUSD = hasGroupPrices(model)
    ? groupTokenPrice(model.group_prices?.[group], type)
    : calculateTokenPrice(
        model,
        type,
        getConfiguredGroupRatio(groupRatio, group)
      )

  priceInUSD = applyRechargeRate(
    priceInUSD,
    showWithRecharge,
    priceRate,
    usdExchangeRate
  )

  const price = priceInUSD / TOKEN_UNIT_DIVISORS[tokenUnit]
  return formatListedPrice(price, {
    digitsLarge: 4,
    digitsSmall: 6,
    abbreviate: false,
  })
}

/**
 * Format fixed price for pay-per-request models (with specific group)
 */
export function formatFixedPrice(
  model: PricingModel,
  group: string,
  showWithRecharge = false,
  priceRate = 1,
  usdExchangeRate = 1,
  groupRatio: Record<string, number>
): string {
  if (model.quota_type !== QUOTA_TYPE_VALUES.REQUEST) {
    return '-'
  }

  let priceInUSD = hasGroupPrices(model)
    ? groupRequestPrice(model.group_prices?.[group])
    : (model.model_price || 0) * getConfiguredGroupRatio(groupRatio, group)

  priceInUSD = applyRechargeRate(
    priceInUSD,
    showWithRecharge,
    priceRate,
    usdExchangeRate
  )

  return formatListedPrice(priceInUSD, {
    digitsLarge: 4,
    digitsSmall: 4,
    abbreviate: false,
  })
}

/**
 * Format a price the server lists for a group in USD, its group ratio already
 * applied, such as a keyed price per image.
 */
export function formatListedGroupPrice(
  priceInUSD: number,
  showWithRecharge = false,
  priceRate = 1,
  usdExchangeRate = 1
): string {
  return formatListedPrice(
    applyRechargeRate(priceInUSD, showWithRecharge, priceRate, usdExchangeRate),
    { digitsLarge: 4, digitsSmall: 4, abbreviate: false }
  )
}

/**
 * Format fixed price for pay-per-request models (minimum price from all groups)
 */
export function formatRequestPrice(
  model: PricingModel,
  showWithRecharge = false,
  priceRate = 1,
  usdExchangeRate = 1,
  selectedGroup?: string,
  showCurrencySymbol = true
): string {
  if (model.quota_type !== QUOTA_TYPE_VALUES.REQUEST) {
    return '-'
  }

  let priceInUSD = hasGroupPrices(model)
    ? groupRequestPrice(getSummaryGroupPrice(model, selectedGroup))
    : (model.model_price || 0) * getDisplayGroupRatio(model, selectedGroup)

  priceInUSD = applyRechargeRate(
    priceInUSD,
    showWithRecharge,
    priceRate,
    usdExchangeRate
  )

  return formatListedPrice(priceInUSD, {
    showSymbol: showCurrencySymbol,
    digitsLarge: 4,
    digitsSmall: 4,
    abbreviate: false,
  })
}
