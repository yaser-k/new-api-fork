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
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, it, vi } from 'vitest'

import fa from '@/i18n/locales/fa.json'
import { api } from '@/lib/api'

import { UserSubscriptionsDialog } from '../dialogs/user-subscriptions-dialog'

const START = new Date(2026, 9, 1, 9, 30).getTime() / 1000

function subscription(values: object): object {
  return {
    subscription: {
      id: 1,
      plan_id: 7,
      source: 'order',
      start_time: START,
      amount_total: 5_000_000,
      amount_used: 1_000_000,
      ...values,
    },
  }
}

async function renderDialog(row: object, language = 'en'): Promise<void> {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    let data: unknown[] = []
    if (url.endsWith('/subscriptions')) data = [row]
    if (url.endsWith('/admin/plans')) {
      data = [{ plan: { id: 7, title: 'Units', price_amount: 10 } }]
    }
    return { data: { success: true, data } }
  })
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
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 2, username: 'member' }}
      />
    </I18nextProvider>
  )
}

describe("a user's subscription with no end date, as an administrator sees it", () => {
  it.each([
    { language: 'en', end: 'End: No time limit', status: 'Active' },
    { language: 'fa', end: 'پایان: بدون محدودیت زمانی', status: 'فعال' },
  ])(
    'in $language, shows "$end" while it is active',
    async ({ language, end, status }) => {
      await renderDialog(
        subscription({ status: 'active', end_time: 0 }),
        language
      )

      expect(await screen.findByText(end)).toBeVisible()
      expect(screen.getByText(status)).toBeVisible()
    }
  )

  it('leaves no placeholder where the end date would be', async () => {
    await renderDialog(subscription({ status: 'active', end_time: 0 }))

    const end = await screen.findByText('End: No time limit')
    expect(end).not.toHaveTextContent('-')
    expect(end).not.toHaveAttribute('title')
  })

  it.each([
    { language: 'en', status: 'Exhausted' },
    { language: 'fa', status: 'تمام‌شده' },
  ])(
    'in $language, shows the status "$status" once its quota was used up',
    async ({ language, status }) => {
      await renderDialog(
        subscription({
          status: 'exhausted',
          end_time: new Date(2026, 9, 2, 8, 0).getTime() / 1000,
          amount_used: 5_000_000,
        }),
        language
      )

      expect(await screen.findByText(status)).toBeVisible()
    }
  )

  it('shows the moment its quota was used up as its end', async () => {
    await renderDialog(
      subscription({
        status: 'exhausted',
        end_time: new Date(2026, 9, 2, 8, 0).getTime() / 1000,
        amount_used: 5_000_000,
      })
    )

    expect(await screen.findByText('End: 2026-10-02 08:00:00')).toBeVisible()
    expect(screen.queryByText('Expired')).not.toBeInTheDocument()
  })

  it('still shows the end date of a subscription that has one', async () => {
    await renderDialog(
      subscription({
        status: 'active',
        end_time: new Date(2099, 0, 1, 9, 30).getTime() / 1000,
      })
    )

    expect(await screen.findByText('End: 2099-01-01 09:30:00')).toBeVisible()
    expect(screen.getByText('Active')).toBeVisible()
  })
})
