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
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState, type ComponentProps, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { ApiKeysMutateDrawer } from '@/features/keys/components/api-keys-mutate-drawer'
import { ApiKeysProvider } from '@/features/keys/components/api-keys-provider'
import type { ApiKey } from '@/features/keys/types'
import { NotificationTab } from '@/features/profile/components/tabs/notification-tab'
import { RedemptionsMutateDrawer } from '@/features/redemption-codes/components/redemptions-mutate-drawer'
import { RedemptionsProvider } from '@/features/redemption-codes/components/redemptions-provider'
import { SubscriptionsMutateDrawer } from '@/features/subscriptions/components/subscriptions-mutate-drawer'
import { SubscriptionsProvider } from '@/features/subscriptions/components/subscriptions-provider'
import type { PlanRecord } from '@/features/subscriptions/types'
import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import { QuotaSettingsSection } from '@/features/system-settings/general/quota-settings-section'
import { EmailSettingsSection } from '@/features/system-settings/integrations/email-settings-section'
import { UserQuotaDialog } from '@/features/users/components/user-quota-dialog'
import { TransferDialog } from '@/features/wallet/components/dialogs/transfer-dialog'
import { api } from '@/lib/api'
import {
  useDisplayCurrencyStore,
  type DisplayCurrency,
} from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

// On a site that counts balance in quota and lets a viewer read it in US
// dollars, every field that takes an amount is labelled, filled and read in one
// currency: 500,000 quota are 1 US dollar in either view.
type View = {
  choice: DisplayCurrency
  unit: string
  /** 750,000 quota as typed */
  typed: string
}
const VIEWS: View[] = [
  { choice: 'site', unit: 'units', typed: '750000' },
  { choice: 'USD', unit: 'USD', typed: '1.5' },
]
const QUOTA = 750_000
// 1.234568 US dollars: not a round amount in either view
const ODD_QUOTA = 617_284

const clients: QueryClient[] = []

function resetStores(): void {
  localStorage.clear()
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

function readIn(choice: DisplayCurrency): void {
  useDisplayCurrencyStore.getState().setDisplayCurrency(choice)
}

function renderWithClient(children: ReactNode): void {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(<QueryClientProvider client={client}>{children}</QueryClientProvider>)
}

function mockRequests(answers: Record<string, unknown> = {}) {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => ({
    data: { success: true, data: answers[url] ?? [] },
  }))
  return {
    post: vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: [] } }),
    put: vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } }),
  }
}

async function replaceAmount(input: HTMLElement, value: string) {
  await userEvent.clear(input)
  await userEvent.type(input, value)
}

async function saveChanges() {
  const button = await screen.findByRole('button', { name: 'Save changes' })
  await waitFor(() => expect(button).toBeEnabled())
  await userEvent.click(button)
}

/** What the first call sent in `field`. */
function sent(
  request: { mock: { calls: unknown[][] } },
  field: string
): unknown {
  return (request.mock.calls[0][1] as Record<string, unknown>)[field]
}

beforeEach(() => {
  resetStores()
  useSystemConfigStore.getState().setConfig({
    siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'TOKENS' },
    quotaUsdView: true,
  })
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  resetStores()
})

describe("an API key's limit", () => {
  const apiKey: ApiKey = {
    id: 1,
    name: 'example',
    key: 'example',
    status: 1,
    remain_quota: ODD_QUOTA,
    used_quota: 0,
    unlimited_quota: false,
    expired_time: -1,
    created_time: 1,
    accessed_time: 0,
    group: 'default',
    auto_groups: [],
    cross_group_retry: false,
    model_limits_enabled: false,
    model_limits: '',
    allow_ips: '',
    allow_user_quota_query: true,
  }

  async function renderKey(currentRow?: ApiKey) {
    const requests = mockRequests({
      '/api/status': {
        quota_display_type: 'TOKENS',
        quota_per_unit: 500_000,
        quota_usd_view: true,
      },
      '/api/token/1': apiKey,
      '/api/user/self/groups': { default: { desc: 'Default', ratio: 1 } },
      '/api/token/auto-groups': { groups: ['default'], max_count: 1 },
    })
    renderWithClient(
      <ApiKeysProvider>
        <ApiKeysMutateDrawer
          open
          currentRow={currentRow}
          onOpenChange={() => undefined}
        />
      </ApiKeysProvider>
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    )
    await waitFor(() =>
      expect(document.querySelector('form[inert]')).toBeNull()
    )
    return requests
  }

  test.each(VIEWS)(
    'typed for a new key by a viewer who reads $unit',
    async (view) => {
      readIn(view.choice)
      const { post } = await renderKey()
      await userEvent.type(
        screen.getByPlaceholderText('Enter a name'),
        'example'
      )
      await userEvent.click(
        screen.getByRole('switch', { name: 'Unlimited Quota' })
      )

      await replaceAmount(
        await screen.findByLabelText(`Quota (${view.unit})`),
        view.typed
      )
      await saveChanges()

      await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
      expect(sent(post, 'remain_quota')).toBe(QUOTA)
    }
  )

  test.each([
    { ...VIEWS[0], filled: 617_284 },
    { ...VIEWS[1], filled: 1.234568 },
  ])(
    'left as it is by a viewer who reads $unit and renames the key',
    async (view) => {
      readIn(view.choice)
      const { put } = await renderKey(apiKey)
      expect(
        await screen.findByLabelText(`Quota (${view.unit})`)
      ).toHaveDisplayValue(String(view.filled))

      await userEvent.type(screen.getByPlaceholderText('Enter a name'), '-2')
      await saveChanges()

      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      expect(sent(put, 'name')).toBe('example-2')
      expect(sent(put, 'remain_quota')).toBe(ODD_QUOTA)
    }
  )
})

describe("an administrator's change of a user's quota", () => {
  test.each(
    VIEWS.flatMap((view) =>
      [
        {
          mode: 'add',
          button: 'Add',
          preview:
            view.choice === 'USD'
              ? '$2 +$1.5 = $3.5'
              : '1,000,000 +750,000 = 1,750,000',
        },
        {
          mode: 'subtract',
          button: 'Subtract',
          preview:
            view.choice === 'USD'
              ? '$2 -$1.5 = $0.5'
              : '1,000,000 -750,000 = 250,000',
        },
        {
          mode: 'override',
          button: 'Override',
          preview: view.choice === 'USD' ? '$2 → $1.5' : '1,000,000 → 750,000',
        },
      ].map((change) => ({ ...view, ...change }))
    )
  )('$mode, typed by one who reads $unit', async (row) => {
    readIn(row.choice)
    const { post } = mockRequests()
    render(
      <UserQuotaDialog
        open
        onOpenChange={() => undefined}
        userId={7}
        currentQuota={1_000_000}
        onSuccess={() => undefined}
      />
    )
    expect(screen.getByText(`Amount (${row.unit})`)).toBeVisible()

    await userEvent.click(screen.getByRole('button', { name: row.button }))
    await userEvent.type(screen.getByRole('spinbutton'), row.typed)
    expect(screen.getByText(`Current quota: ${row.preview}`)).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))

    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    expect(post.mock.calls[0][1]).toEqual({
      id: 7,
      action: 'add_quota',
      mode: row.mode,
      value: QUOTA,
    })
  })
})

describe("a redemption code's quota", () => {
  function renderCode(currentRow?: { id: number }) {
    const requests = mockRequests({
      '/api/redemption/3': {
        id: 3,
        name: 'example',
        key: 'example',
        status: 1,
        quota: ODD_QUOTA,
        expired_time: 0,
      },
    })
    render(
      <RedemptionsProvider>
        <RedemptionsMutateDrawer
          open
          currentRow={
            currentRow as ComponentProps<
              typeof RedemptionsMutateDrawer
            >['currentRow']
          }
          onOpenChange={() => undefined}
        />
      </RedemptionsProvider>
    )
    return requests
  }

  test.each(VIEWS)(
    'typed for a new code by one who reads $unit',
    async (view) => {
      readIn(view.choice)
      const { post } = renderCode()
      await userEvent.type(await screen.findByLabelText('Name'), 'example')

      await replaceAmount(
        screen.getByLabelText(`Quota (${view.unit})`),
        view.typed
      )
      await saveChanges()

      await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
      expect(sent(post, 'quota')).toBe(QUOTA)
    }
  )

  test.each(VIEWS)(
    'left as it is by one who reads $unit and renames the code',
    async (view) => {
      readIn(view.choice)
      const { put } = renderCode({ id: 3 })
      const name = await screen.findByLabelText('Name')
      await waitFor(() => expect(name).toHaveDisplayValue('example'))

      await userEvent.type(name, '-2')
      await saveChanges()

      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      expect(sent(put, 'name')).toBe('example-2')
      expect(sent(put, 'quota')).toBe(ODD_QUOTA)
    }
  )
})

describe("a plan's quota", () => {
  function renderPlan() {
    const requests = mockRequests()
    renderWithClient(
      <SubscriptionsProvider>
        <SubscriptionsMutateDrawer
          open
          onOpenChange={() => undefined}
          currentRow={
            {
              plan: {
                id: 3,
                title: 'Example',
                price_amount: 10,
                duration_unit: 'month',
                duration_value: 1,
                quota_reset_period: 'never',
                enabled: true,
                sort_order: 0,
                max_purchase_per_user: 0,
                total_amount: ODD_QUOTA,
              },
            } as unknown as PlanRecord
          }
        />
      </SubscriptionsProvider>
    )
    return requests
  }

  function sentQuota(put: { mock: { calls: unknown[][] } }): unknown {
    return (sent(put, 'plan') as { total_amount: number }).total_amount
  }

  test.each(VIEWS)('typed by one who reads $unit', async (view) => {
    readIn(view.choice)
    const { put } = renderPlan()

    await replaceAmount(
      await screen.findByLabelText(`Quota (${view.unit})`),
      view.typed
    )
    await saveChanges()

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(sentQuota(put)).toBe(QUOTA)
  })

  test.each(VIEWS)(
    'left as it is by one who reads $unit and renames the plan',
    async (view) => {
      readIn(view.choice)
      const { put } = renderPlan()

      await userEvent.type(await screen.findByDisplayValue('Example'), '-2')
      await saveChanges()

      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      expect(sentQuota(put)).toBe(ODD_QUOTA)
    }
  )
})

describe("a user's reminder threshold", () => {
  const profile = {
    id: 1,
    username: 'example',
    role: 1,
    setting: JSON.stringify({
      notify_type: 'email',
      quota_warning_threshold: ODD_QUOTA,
    }),
  } as unknown as ComponentProps<typeof NotificationTab>['profile']

  function renderThreshold() {
    const requests = mockRequests({ '/api/user/self': profile })
    render(
      <NotificationTab
        profile={profile}
        onUpdate={() => undefined}
        quotaRemindEnabled
        quotaRemindThreshold={250_000}
      />
    )
    return requests
  }

  function threshold(unit: string): HTMLElement {
    return screen.getByRole('spinbutton', {
      name: `Reminder threshold (${unit})`,
    })
  }

  test.each([
    { ...VIEWS[0], site: '250,000' },
    { ...VIEWS[1], site: '$0.5' },
  ])('typed by one who reads $unit', async (view) => {
    readIn(view.choice)
    const { put } = renderThreshold()
    expect(
      screen.getByText(`Leave empty to use the site default (${view.site})`)
    ).toBeVisible()

    await replaceAmount(threshold(view.unit), view.typed)
    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(sent(put, 'quota_warning_threshold')).toBe(QUOTA)
  })

  // The choice is made on the same page as this field.
  test('is written anew when the choice changes under it, and keeps what was typed', async () => {
    const { put } = renderThreshold()
    expect(threshold('units')).toHaveDisplayValue('617284')
    await replaceAmount(threshold('units'), '750000')

    act(() => readIn('USD'))
    expect(threshold('USD')).toHaveDisplayValue('1.5')
    await userEvent.type(threshold('USD'), '5')

    act(() => readIn('site'))
    expect(threshold('units')).toHaveDisplayValue('775000')
    await userEvent.click(screen.getByRole('button', { name: 'Save Settings' }))

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(sent(put, 'quota_warning_threshold')).toBe(775_000)
  })
})

describe('a transfer of referral quota', () => {
  test.each([
    { ...VIEWS[0], typed: '1000000', least: '500,000', all: '1,500,000' },
    { ...VIEWS[1], typed: '2', least: '$1', all: '$3' },
  ])('typed by a viewer who reads $unit', async (view) => {
    readIn(view.choice)
    const onConfirm = vi.fn().mockResolvedValue(true)
    render(
      <TransferDialog
        open
        onOpenChange={() => undefined}
        onConfirm={onConfirm}
        availableQuota={1_500_000}
        transferring={false}
      />
    )
    expect(screen.getByText(view.all)).toBeVisible()
    expect(screen.getByText(view.least)).toBeVisible()

    await replaceAmount(screen.getByLabelText('Transfer Amount'), view.typed)
    await userEvent.click(screen.getByRole('button', { name: 'Transfer' }))

    expect(onConfirm).toHaveBeenCalledWith(1_000_000)
  })
})

describe("the site's own amounts", () => {
  function renderSection(section: ReactNode) {
    function Page() {
      const [actions, setActions] = useState<HTMLDivElement | null>(null)
      return (
        <>
          <div ref={setActions} />
          <SettingsPageProvider actionsContainer={actions}>
            {section}
          </SettingsPageProvider>
        </>
      )
    }
    const router = createRouter({
      routeTree: createRootRoute({ component: Page }),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
    renderWithClient(<RouterProvider router={router} />)
  }

  test.each(VIEWS)(
    'the default reminder threshold, typed by one who reads $unit',
    async (view) => {
      readIn(view.choice)
      const { put } = mockRequests()
      renderSection(
        <EmailSettingsSection
          defaultValues={{
            EmailProvider: 'smtp',
            ResendApiKey: '',
            ResendKeyConfigured: false,
            ResendFrom: '',
            SMTPServer: 'smtp.example.com',
            SMTPPort: '587',
            SMTPAccount: 'noreply@example.com',
            SMTPFrom: '',
            SMTPToken: '',
            SMTPSSLEnabled: false,
            SMTPStartTLSEnabled: true,
            SMTPInsecureSkipVerify: false,
            SMTPForceAuthLogin: false,
            QuotaRemindEnabled: true,
            QuotaRemindThreshold: '1000',
          }}
        />
      )

      await replaceAmount(
        await screen.findByRole('spinbutton', {
          name: `Default reminder threshold (${view.unit})`,
        }),
        view.typed
      )
      await userEvent.click(
        screen.getByRole('button', { name: 'Save Changes' })
      )

      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      expect(put).toHaveBeenCalledWith('/api/option/', {
        key: 'QuotaRemindThreshold',
        value: '750000',
      })
    }
  )

  // Typed as raw quota on every site; the help text says what it comes to.
  test.each([
    { ...VIEWS[0], comesTo: '750,000' },
    { ...VIEWS[1], comesTo: '$1.5' },
  ])(
    'the quota of a new user, typed by one who reads $unit',
    async ({ choice, comesTo }) => {
      readIn(choice)
      const { put } = mockRequests()
      renderSection(
        <QuotaSettingsSection
          defaultValues={{
            QuotaForNewUser: 0,
            QuotaForInviter: 0,
            QuotaForInvitee: 0,
            TopUpLink: '',
            TopUpDisabledMessage: '',
            quota_setting: {
              enable_free_model_pre_consume: true,
              trust_quota_usd: 10,
              pre_consume_multiplier: 1,
            },
          }}
        />
      )

      await replaceAmount(
        await screen.findByRole('spinbutton', { name: 'New User Quota' }),
        '750000'
      )
      expect(
        screen.getByText(`Initial quota given to new users (${comesTo})`)
      ).toBeVisible()
      await userEvent.click(
        screen.getByRole('button', { name: 'Save Changes' })
      )

      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      expect(put).toHaveBeenCalledWith('/api/option/', {
        key: 'QuotaForNewUser',
        value: 750_000,
      })
    }
  )
})
