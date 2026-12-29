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
import { describe, expect, it } from 'vitest'

import {
  getPlanFormSchema,
  PLAN_FORM_DEFAULTS,
  planToFormValues,
  formValuesToPlanPayload,
  type PlanFormValues,
} from '../plan-form'

const NEEDS_QUOTA =
  'A plan with no time limit needs a total quota above 0: it ends when that quota is used up'
const NO_RESET =
  'A plan with no time limit cannot reset its quota: it ends when that quota is used up'

const t = ((key: string) => key) as Parameters<typeof getPlanFormSchema>[0]

function refusals(values: Partial<PlanFormValues>): Record<string, string> {
  const result = getPlanFormSchema(t).safeParse({
    ...PLAN_FORM_DEFAULTS,
    title: 'Units',
    ...values,
  })
  if (result.success) return {}
  return Object.fromEntries(
    result.error.issues.map((issue) => [issue.path.join('.'), issue.message])
  )
}

describe('plan form for a plan with no time limit', () => {
  it('refuses the plan without a total quota, on the quota field', () => {
    expect(refusals({ duration_unit: 'none', total_amount: 0 })).toEqual({
      total_amount: NEEDS_QUOTA,
    })
  })

  it.each(['daily', 'weekly', 'monthly', 'custom'] as const)(
    'refuses the plan with a %s quota reset, on the reset field',
    (period) => {
      expect(
        refusals({
          duration_unit: 'none',
          total_amount: 10,
          quota_reset_period: period,
        })
      ).toEqual({ quota_reset_period: NO_RESET })
    }
  )

  it('names both reasons when the plan has neither', () => {
    expect(
      refusals({
        duration_unit: 'none',
        total_amount: 0,
        quota_reset_period: 'daily',
      })
    ).toEqual({ total_amount: NEEDS_QUOTA, quota_reset_period: NO_RESET })
  })

  it('accepts the plan with a total quota and no quota reset', () => {
    expect(
      refusals({
        duration_unit: 'none',
        total_amount: 10,
        quota_reset_period: 'never',
      })
    ).toEqual({})
  })

  it('still accepts a monthly plan without a quota and with a quota reset', () => {
    expect(
      refusals({
        duration_unit: 'month',
        total_amount: 0,
        quota_reset_period: 'daily',
      })
    ).toEqual({})
  })

  it('reads a saved plan into the form and sends its unit back unchanged', () => {
    const values = planToFormValues({
      id: 3,
      title: 'Units',
      price_amount: 10,
      currency: 'USD',
      duration_unit: 'none',
      duration_value: 1,
      quota_reset_period: 'never',
      enabled: true,
      sort_order: 0,
      allow_balance_pay: true,
      allow_wallet_overflow: true,
      max_purchase_per_user: 0,
      total_amount: 5_000_000,
    })

    expect(values.duration_unit).toBe('none')
    expect(formValuesToPlanPayload(values).plan.duration_unit).toBe('none')
  })
})
