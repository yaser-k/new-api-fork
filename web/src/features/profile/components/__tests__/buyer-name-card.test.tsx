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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import type { UserProfile } from '../../types'
import { BuyerNameCard } from '../buyer-name-card'

function renderCard(options: {
  required: boolean
  setting?: string
  onProfileUpdate?: () => void
}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    buyer_name_required: options.required,
  })
  const profile = {
    id: 1,
    username: 'viewer',
    setting: options.setting,
  } as unknown as UserProfile
  render(
    <QueryClientProvider client={client}>
      <BuyerNameCard
        profile={profile}
        onProfileUpdate={options.onProfileUpdate ?? (() => undefined)}
      />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'viewer', role: 1, setting: '{}' })
})

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
})

describe('buyer name in the profile', () => {
  test('is not shown on a site that does not ask for it', () => {
    renderCard({ required: false })

    expect(
      screen.queryByRole('textbox', { name: 'First name' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('textbox', { name: 'Last name' })
    ).not.toBeInTheDocument()
  })

  test('shows the names the account holds', () => {
    renderCard({
      required: true,
      setting: '{"first_name":"Ada","last_name":"Lovelace"}',
    })

    expect(screen.getByRole('textbox', { name: 'First name' })).toHaveValue(
      'Ada'
    )
    expect(screen.getByRole('textbox', { name: 'Last name' })).toHaveValue(
      'Lovelace'
    )
  })

  test('saves a changed name and reads the profile again', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const onProfileUpdate = vi.fn()
    renderCard({
      required: true,
      setting: '{"first_name":"Ada","last_name":"Lovelace"}',
      onProfileUpdate,
    })

    const lastName = screen.getByRole('textbox', { name: 'Last name' })
    await userEvent.clear(lastName)
    await userEvent.type(lastName, 'King')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(onProfileUpdate).toHaveBeenCalledTimes(1))
    expect(put).toHaveBeenCalledWith('/api/user/self', {
      first_name: 'Ada',
      last_name: 'King',
    })
  })
})
