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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { toast } from 'sonner'
import { afterEach, describe, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fa from '@/i18n/locales/fa.json'
import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { PaymentSettingsSection } from '../payment-settings-section'

function PaymentFixture(props: { planTabs: string }) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <PaymentSettingsSection
        defaultValues={{
          PayAddress: '',
          EpayId: '',
          EpayKey: '',
          EpaySignType: 'MD5',
          EpayMerchantPrivateKey: '',
          EpayPlatformPublicKey: '',
          Price: 7.3,
          MinTopUp: 1,
          CustomCallbackAddress: '',
          PayMethods: '[]',
          AmountOptions: '[]',
          AmountDiscount: '{}',
          SubscriptionPlanTabs: props.planTabs,
          StripeApiSecret: '',
          StripeWebhookSecret: '',
          StripePriceId: '',
          StripeUnitPrice: 8,
          StripeMinTopUp: 1,
          StripePromotionCodesEnabled: false,
          CreemApiKey: '',
          CreemWebhookSecret: '',
          CreemTestMode: false,
          CreemProducts: '[]',
        }}
        waffoDefaultValues={{
          WaffoEnabled: false,
          WaffoApiKey: '',
          WaffoPrivateKey: '',
          WaffoPublicCert: '',
          WaffoSandboxPublicCert: '',
          WaffoSandboxApiKey: '',
          WaffoSandboxPrivateKey: '',
          WaffoSandbox: false,
          WaffoMerchantId: '',
          WaffoCurrency: 'USD',
          WaffoUnitPrice: 1,
          WaffoMinTopUp: 1,
          WaffoNotifyUrl: '',
          WaffoReturnUrl: '',
          WaffoPayMethods: '[]',
        }}
        waffoPancakeDefaultValues={{
          WaffoPancakeMerchantID: '',
          WaffoPancakePrivateKey: '',
          WaffoPancakeReturnURL: '',
        }}
        complianceDefaults={{
          confirmed: true,
          termsVersion: 'v1',
          confirmedAt: 1,
          confirmedBy: 1,
        }}
      />
    </SettingsPageProvider>
  )
}

function openForm(planTabs: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <PaymentFixture planTabs={planTabs} />
    </QueryClientProvider>
  )
  const request = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const info = vi.spyOn(toast, 'info')
  return { request, info, user: userEvent.setup() }
}

function planTabsField() {
  return screen.getByRole('textbox', { name: 'Subscription plan tabs' })
}

const savedTabs = '[{"group":"","label":{"en":"General"}},{"group":"pro"}]'

afterEach(() => vi.restoreAllMocks())

describe('Subscription plan tabs in the payment settings', () => {
  it('shows the saved list as formatted JSON in the general settings', () => {
    openForm(savedTabs)

    expect(planTabsField()).toHaveValue(
      JSON.stringify(JSON.parse(savedTabs), null, 2)
    )
  })

  it('saves a changed list under its own option key, and nothing else', async () => {
    const { request, user } = openForm(savedTabs)
    const next = '[{"group":"pro","tagline":{"en":"For heavy use"}}]'

    fireEvent.input(planTabsField(), { target: { value: next } })
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))

    await waitFor(() => expect(request).toHaveBeenCalledTimes(1))
    expect(request.mock.calls[0][1]).toEqual({
      key: 'payment_setting.subscription_plan_tabs',
      value: next,
    })
  })

  it('saves an emptied field as the empty list', async () => {
    const { request, user } = openForm(savedTabs)

    fireEvent.input(planTabsField(), { target: { value: '  ' } })
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))

    await waitFor(() => expect(request).toHaveBeenCalledTimes(1))
    expect(request.mock.calls[0][1]).toEqual({
      key: 'payment_setting.subscription_plan_tabs',
      value: '[]',
    })
  })

  it.each([
    ['only spaces differ', JSON.stringify(JSON.parse(savedTabs), null, 4)],
    ['nothing was typed', null],
  ])('does not save the list when %s', async (_name, typed) => {
    const { request, info, user } = openForm(savedTabs)

    if (typed !== null) {
      fireEvent.input(planTabsField(), { target: { value: typed } })
    }
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))

    await waitFor(() => expect(info).toHaveBeenCalledWith('No changes to save'))
    expect(request).not.toHaveBeenCalled()
  })

  it('does not save a list that was never set and is left empty', async () => {
    const { request, info, user } = openForm('')

    expect(planTabsField()).toHaveValue('')
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))

    await waitFor(() => expect(info).toHaveBeenCalledWith('No changes to save'))
    expect(request).not.toHaveBeenCalled()
  })

  it.each([
    ['is not JSON', '[{"group":'],
    ['is not a list', '{"group":"pro"}'],
  ])(
    'refuses a value that %s before anything is sent',
    async (_name, typed) => {
      const { request, user } = openForm(savedTabs)

      fireEvent.input(planTabsField(), { target: { value: typed } })
      await user.click(
        screen.getByRole('button', { name: 'Save all settings' })
      )

      await waitFor(() =>
        expect(planTabsField()).toHaveAttribute('aria-invalid', 'true')
      )
      expect(request).not.toHaveBeenCalled()
    }
  )

  it('has its label and its help line in English and in Persian', () => {
    const help =
      'Tabs of the subscription plans on the purchase page, in order (JSON array). Each tab names the upgrade group of its plans, and may carry a label and a tagline by language code. Leave it empty for no tabs.'
    const english: Record<string, string> = en.translation
    const persian: Record<string, string> = fa.translation
    expect(english['Subscription plan tabs']).toBe('Subscription plan tabs')
    expect(english[help]).toBe(help)
    expect(persian['Subscription plan tabs']).toBe('زبانه‌های طرح‌های اشتراک')
    expect(persian[help]).toBeTruthy()
    openForm(savedTabs)
    expect(screen.getByText(help)).toBeVisible()
  })
})
