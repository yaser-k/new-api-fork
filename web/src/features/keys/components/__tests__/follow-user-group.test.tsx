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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import type { ApiKey } from '../../types'

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { useAuthStore } = await import('@/stores/auth-store')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

const FOLLOW = 'Follow user group'
const FOLLOW_HELP =
  "The key uses your account's group, and moves with it when that group changes."

const userGroups = {
  auto: { desc: 'Automatic routing', ratio: 'auto' },
  default: { desc: 'Standard access', ratio: 1 },
  vip: { desc: 'Priority access', ratio: 2 },
}

const storedKey: ApiKey = {
  id: 7,
  name: 'pinned',
  key: '',
  status: 1,
  remain_quota: 0,
  used_quota: 0,
  unlimited_quota: true,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  group: 'vip',
  auto_groups: [],
  cross_group_retry: false,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  allow_user_quota_query: true,
}

let queryClient: InstanceType<typeof QueryClient> | null = null

function mockApi(defaultUseAutoGroup: boolean) {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    switch (url) {
      case '/api/status':
        return {
          data: { data: { default_use_auto_group: defaultUseAutoGroup } },
        }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return { data: { success: true, data: userGroups } }
      case '/api/token/auto-groups':
        return {
          data: { success: true, data: { groups: ['vip'], max_count: 3 } },
        }
      case `/api/token/${storedKey.id}`:
        return { data: { success: true, data: storedKey } }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  })
  return {
    post: vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: {} } }),
    put: vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } }),
  }
}

async function renderDrawer(currentRow?: ApiKey): Promise<HTMLButtonElement> {
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer
            open
            currentRow={currentRow}
            onOpenChange={() => undefined}
          />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
  )
  await waitFor(() => expect(document.querySelector('form[inert]')).toBeNull())
  return groupTrigger()
}

function groupTrigger(): HTMLButtonElement {
  const label = screen.getByText('Group', { selector: 'label' })
  const trigger = label
    .closest('[data-slot="form-item"]')
    ?.querySelector<HTMLButtonElement>('button[role="combobox"]')
  if (!trigger) throw new Error('Expected the group field')
  return trigger
}

function groupChoices(): HTMLElement[] {
  return [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ]
}

function save(): void {
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
}

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  localStorage.clear()
  queryClient?.clear()
  queryClient = null
})

describe('Follow user group in the API key form', () => {
  test('shows it as the chosen group of a new key whose default group is empty, and creates the key with the empty group', async () => {
    const requests = mockApi(false)
    const trigger = await renderDrawer()

    expect(within(trigger).getByText(FOLLOW)).toBeInTheDocument()
    expect(within(trigger).getByText(FOLLOW_HELP)).toBeInTheDocument()
    expect(within(trigger).queryByText('Select a group')).toBeNull()

    fireEvent.input(screen.getByPlaceholderText('Enter a name'), {
      target: { value: 'following' },
    })
    save()
    await waitFor(() => expect(requests.post).toHaveBeenCalledTimes(1))
    expect(requests.post.mock.calls[0][1]).toMatchObject({
      name: 'following',
      group: '',
      auto_groups: [],
      cross_group_retry: false,
    })
  })

  test('lists it first, described by its help line, above the groups the account may use', async () => {
    mockApi(false)
    const trigger = await renderDrawer()

    fireEvent.click(trigger)
    const choices = groupChoices()
    expect(within(choices[0]).getByText(FOLLOW)).toBeInTheDocument()
    expect(within(choices[0]).getByText(FOLLOW_HELP)).toBeInTheDocument()
    expect(choices.slice(1).map((choice) => choice.textContent)).toEqual([
      expect.stringContaining('auto'),
      expect.stringContaining('default'),
      expect.stringContaining('vip'),
    ])
  })

  test("shows the ratio of the account's own group beside it and no other figure", async () => {
    mockApi(false)
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'alice', role: 1, group: 'vip' })
    const trigger = await renderDrawer()

    expect(within(trigger).getByText('2x')).toBeInTheDocument()
    fireEvent.click(trigger)
    expect(within(groupChoices()[0]).getByText('2x')).toBeInTheDocument()
  })

  test("shows no ratio beside it when the account's group is not known", async () => {
    mockApi(false)
    const trigger = await renderDrawer()

    expect(within(trigger).getByText(FOLLOW)).toBeInTheDocument()
    expect(within(trigger).queryByText(/x$/)).toBeNull()
  })

  test('sets a key that names a group back to it and updates the key with the empty group', async () => {
    const requests = mockApi(false)
    const trigger = await renderDrawer(storedKey)
    expect(within(trigger).getByText('vip')).toBeInTheDocument()

    fireEvent.click(trigger)
    const choice = groupChoices().find((item) =>
      item.textContent?.includes(FOLLOW)
    )
    if (!choice) throw new Error(`Expected the choice "${FOLLOW}"`)
    fireEvent.click(choice)

    expect(within(groupTrigger()).getByText(FOLLOW)).toBeInTheDocument()
    expect(within(groupTrigger()).queryByText('vip')).toBeNull()
    save()
    await waitFor(() => expect(requests.put).toHaveBeenCalledTimes(1))
    expect(requests.put.mock.calls[0][1]).toMatchObject({
      id: storedKey.id,
      group: '',
      auto_groups: [],
      cross_group_retry: false,
    })
  })

  test('keeps a group the key names as its chosen group when the form opens', async () => {
    const requests = mockApi(false)
    const trigger = await renderDrawer(storedKey)

    expect(within(trigger).getByText('vip')).toBeInTheDocument()
    expect(within(trigger).queryByText(FOLLOW)).toBeNull()
    save()
    await waitFor(() => expect(requests.put).toHaveBeenCalledTimes(1))
    expect(requests.put.mock.calls[0][1]).toMatchObject({ group: 'vip' })
  })

  test('still starts a new key on auto when the site defaults new keys to the Auto group', async () => {
    const requests = mockApi(true)
    const trigger = await renderDrawer()

    expect(within(trigger).getByText('auto')).toBeInTheDocument()
    expect(within(trigger).queryByText(FOLLOW)).toBeNull()
    expect(screen.getByText('Auto group order')).toBeInTheDocument()

    fireEvent.input(screen.getByPlaceholderText('Enter a name'), {
      target: { value: 'automatic' },
    })
    save()
    await waitFor(() => expect(requests.post).toHaveBeenCalledTimes(1))
    expect(requests.post.mock.calls[0][1]).toMatchObject({
      group: 'auto',
      cross_group_retry: true,
    })
  })
})
