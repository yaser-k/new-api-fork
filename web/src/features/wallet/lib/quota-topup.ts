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
import type { CurrencyConfig } from '@/stores/system-config-store'

import { PAYMENT_TYPES } from '../constants'
import type { TopupInfo } from '../types'

/**
 * On a site that counts balance in quota a top-up is a count of quota, and
 * the server credits it in whole US dollars of quota: this is the quota of
 * one US dollar, the step a top-up amount goes by. Undefined on a site that
 * shows balance as money, where a top-up is an amount of that money.
 */
export function getTopupQuotaStep(
  siteCurrency: CurrencyConfig
): number | undefined {
  if (siteCurrency.quotaDisplayType !== 'TOKENS') return undefined
  return siteCurrency.quotaPerUnit > 0 ? siteCurrency.quotaPerUnit : undefined
}

/**
 * Whether the server credits a top-up amount in full. An amount between two
 * steps is charged in full and credited rounded down to the step below.
 */
export function isTopupAmountOnStep(
  amount: number,
  step: number | undefined
): boolean {
  return step === undefined || amount % step === 0
}

/**
 * The top-up settings with the minimums counted the way amounts are. The
 * server answers the general and the Stripe minimum in US dollars of balance
 * and, on a site that counts balance in quota, enforces them times the step.
 */
export function scaleTopupMinimums(
  info: TopupInfo,
  step: number | undefined
): TopupInfo {
  if (step === undefined) return info
  return {
    ...info,
    min_topup: info.min_topup * step,
    stripe_min_topup: info.stripe_min_topup * step,
    pay_methods: info.pay_methods.map((method) =>
      method.type === PAYMENT_TYPES.STRIPE && method.min_topup
        ? { ...method, min_topup: method.min_topup * step }
        : method
    ),
  }
}
