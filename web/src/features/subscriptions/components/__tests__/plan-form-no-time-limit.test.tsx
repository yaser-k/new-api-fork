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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, it, vi } from 'vitest'

import fa from '@/i18n/locales/fa.json'
import { api } from '@/lib/api'

import type { PlanRecord } from '../../types'
import { SubscriptionsMutateDrawer } from '../subscriptions-mutate-drawer'

const NEEDS_QUOTA =
  'A plan with no time limit needs a total quota above 0: it ends when that quota is used up'
const NO_RESET =
  'A plan with no time limit cannot reset its quota: it ends when that quota is used up'

vi.mock('../subscriptions-provider', () => ({
  useSubscriptions: () => ({ triggerRefresh: () => undefined }),
}))

// 500000 quota units are $1 with the default currency settings.
function planRecord(plan: object): PlanRecord {
  return {
    plan: {
      id: 3,
      title: 'Units',
      price_amount: 10,
      duration_unit: 'none',
      duration_value: 1,
      quota_reset_period: 'never',
      enabled: true,
      sort_order: 0,
      max_purchase_per_user: 0,
      total_amount: 5_000_000,
      ...plan,
    },
  } as unknown as PlanRecord
}

async function renderDrawer(currentRow: PlanRecord, language = 'en') {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const i18n = createInstance()
  await i18n.init({
    lng: language,
    fallbackLng: 'en',
    resources: { en: { translation: {} }, fa },
    nsSeparator: false,
    interpolation: { escapeValue: false },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <SubscriptionsMutateDrawer
        open
        onOpenChange={() => undefined}
        currentRow={currentRow}
      />
    </I18nextProvider>
  )
  return { put, user: userEvent.setup() }
}

describe('plan form for a plan with no time limit', () => {
  it('refuses to save the plan without a total quota and says why', async () => {
    const { put, user } = await renderDrawer(planRecord({ total_amount: 0 }))

    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    expect(await screen.findByText(NEEDS_QUOTA)).toBeVisible()
    expect(put).not.toHaveBeenCalled()
  })

  it('refuses to save the plan with a quota reset and says why', async () => {
    const { put, user } = await renderDrawer(
      planRecord({ quota_reset_period: 'daily' })
    )

    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    expect(await screen.findByText(NO_RESET)).toBeVisible()
    expect(put).not.toHaveBeenCalled()
  })

  it('in Persian, gives the two reasons in Persian', async () => {
    const { user } = await renderDrawer(
      planRecord({ total_amount: 0, quota_reset_period: 'daily' }),
      'fa'
    )

    await user.click(
      screen.getByRole('button', { name: fa.translation['Save changes'] })
    )

    expect(await screen.findByText(fa.translation[NEEDS_QUOTA])).toBeVisible()
    expect(screen.getByText(fa.translation[NO_RESET])).toBeVisible()
  })

  it('saves the plan with a total quota and no quota reset under its unit', async () => {
    const { put, user } = await renderDrawer(planRecord({}))

    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await vi.waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][0]).toBe('/api/subscription/admin/plans/3')
    expect(put.mock.calls[0][1]).toMatchObject({
      plan: {
        duration_unit: 'none',
        quota_reset_period: 'never',
        total_amount: 5_000_000,
      },
    })
  })

  it('asks for no duration value', async () => {
    await renderDrawer(planRecord({}))

    expect(await screen.findByText('Duration Unit')).toBeVisible()
    expect(screen.getByText('Duration Value')).not.toBeVisible()
  })

  it('still asks a monthly plan for its duration value', async () => {
    await renderDrawer(planRecord({ duration_unit: 'month' }))

    expect(await screen.findByLabelText('Duration Value')).toBeVisible()
  })

  it.each([
    { language: 'en', text: 'No time limit' },
    { language: 'fa', text: 'بدون محدودیت زمانی' },
  ])(
    'in $language, offers "$text" among the duration units',
    async ({ language, text }) => {
      const { user } = await renderDrawer(
        planRecord({ duration_unit: 'month' }),
        language
      )

      const label =
        language === 'fa' ? fa.translation['Duration Unit'] : 'Duration Unit'
      await user.click(screen.getByRole('combobox', { name: label }))

      expect(await screen.findByRole('option', { name: text })).toBeVisible()
    }
  )
})
