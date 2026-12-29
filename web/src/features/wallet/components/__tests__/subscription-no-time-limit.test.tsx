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
import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import fa from '@/i18n/locales/fa.json'

import { SubscriptionPlansCard } from '../subscription-plans-card'

const served = vi.hoisted(() => ({ subscriptions: [] as object[] }))

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => ({
    success: true,
    data: [
      {
        plan: {
          id: 1,
          title: 'Units',
          price_amount: 10,
          duration_unit: 'none',
          duration_value: 1,
          quota_reset_period: 'never',
          total_amount: 5_000_000,
          enabled: true,
        },
      },
    ],
  }),
  getSelfSubscriptionFull: async () => ({
    success: true,
    data: {
      billing_preference: 'subscription_first',
      subscriptions: served.subscriptions,
      all_subscriptions: served.subscriptions,
    },
  }),
  updateBillingPreference: async () => ({ success: true }),
}))

// Local-time dates keep the expected YYYY-MM-DD HH:mm:ss text independent of
// the machine's time zone.
function subscription(values: object): object {
  return {
    subscription: {
      id: 7,
      plan_id: 1,
      start_time: new Date(2026, 9, 1, 9, 30).getTime() / 1000,
      amount_total: 5_000_000,
      amount_used: 1_000_000,
      ...values,
    },
  }
}

const active = subscription({ status: 'active', end_time: 0 })
const usedUp = subscription({
  status: 'exhausted',
  end_time: new Date(2026, 9, 2, 8, 0).getTime() / 1000,
  amount_used: 5_000_000,
})
const monthly = subscription({
  status: 'active',
  end_time: new Date(2026, 10, 1, 9, 30).getTime() / 1000,
})

async function renderCard(rows: object[], language = 'en'): Promise<void> {
  served.subscriptions = rows
  const i18n = createInstance()
  await i18n.init({
    lng: language,
    fallbackLng: 'en',
    resources: { en: { translation: {} }, fa },
    nsSeparator: false,
    interpolation: { escapeValue: false },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <SubscriptionPlansCard topupInfo={null} />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 9, 3, 12, 0, 0))
})

afterEach(() => {
  vi.useRealTimers()
})

describe('wallet subscription with no end date', () => {
  it.each([
    { language: 'en', text: 'No time limit', status: 'Active' },
    { language: 'fa', text: 'بدون محدودیت زمانی', status: 'فعال' },
  ])(
    'in $language, is active and shows "$text" where the end date would be',
    async ({ language, text, status }) => {
      await renderCard([active], language)

      expect(await screen.findByText(text)).toBeVisible()
      expect(screen.getByText(status)).toBeVisible()
    }
  )

  it('shows neither a date, nor days remaining, nor an expiry', async () => {
    await renderCard([active])

    await screen.findByText('No time limit')
    expect(screen.queryByText(/days remaining/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Until/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Expired/)).not.toBeInTheDocument()
    expect(screen.queryByText(/\d{4}-\d{2}-\d{2}/)).not.toBeInTheDocument()
  })

  it.each([
    { language: 'en', status: 'Exhausted', label: 'Quota used up at' },
    { language: 'fa', status: 'تمام‌شده', label: 'اتمام سهمیه در' },
  ])(
    'in $language, says its quota was used up once that ended it',
    async ({ language, status, label }) => {
      await renderCard([usedUp], language)

      expect(await screen.findByText(status)).toBeVisible()
      expect(screen.getByText(label, { exact: false })).toBeVisible()
    }
  )

  it('shows the moment its quota was used up, not an expiry', async () => {
    await renderCard([usedUp])

    expect(
      await screen.findByText('Quota used up at 2026-10-02 08:00:00')
    ).toBeVisible()
    expect(screen.queryByText(/Expired/)).not.toBeInTheDocument()
    expect(screen.queryByText('No time limit')).not.toBeInTheDocument()
  })

  it('still shows the end date and the days left of a monthly subscription', async () => {
    await renderCard([monthly])

    expect(await screen.findByText('Until 2026-11-01 09:30:00')).toBeVisible()
    expect(screen.getByText('29 days remaining')).toBeVisible()
    expect(screen.queryByText('No time limit')).not.toBeInTheDocument()
  })
})

describe('wallet plan card of a plan with no time limit', () => {
  it.each([
    { language: 'en', text: 'Validity Period: No time limit' },
    { language: 'fa', text: 'مدت اعتبار: بدون محدودیت زمانی' },
  ])('in $language, reads "$text"', async ({ language, text }) => {
    await renderCard([], language)

    expect(await screen.findByText(text)).toBeVisible()
  })
})
