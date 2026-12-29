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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { BuyerNameDialog } from '../buyer-name-dialog'

const REFUSED = 'First and last name must each be 1 to 50 characters'

function renderDialog(onSaved = vi.fn()) {
  render(
    <BuyerNameDialog open onOpenChange={() => undefined} onSaved={onSaved} />
  )
  return onSaved
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'viewer',
    role: 1,
    setting: '{"language":"en"}',
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
})

describe('buyer name dialog', () => {
  test('asks for the first and the last name in two fields', () => {
    renderDialog()

    expect(screen.getByRole('textbox', { name: 'First name' })).toHaveValue('')
    expect(screen.getByRole('textbox', { name: 'Last name' })).toHaveValue('')
  })

  test('saves both names without the space around them and then goes on', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const onSaved = renderDialog()

    await userEvent.type(
      screen.getByRole('textbox', { name: 'First name' }),
      '  Ada '
    )
    await userEvent.type(
      screen.getByRole('textbox', { name: 'Last name' }),
      'Lovelace '
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Save and continue' })
    )

    await waitFor(() => expect(onSaved).toHaveBeenCalledTimes(1))
    expect(put).toHaveBeenCalledWith('/api/user/self', {
      first_name: 'Ada',
      last_name: 'Lovelace',
    })
    expect(
      JSON.parse(useAuthStore.getState().auth.user?.setting as string)
    ).toEqual({ language: 'en', first_name: 'Ada', last_name: 'Lovelace' })
  })

  test.each([
    ['the last name is missing', 'Ada', ''],
    ['the first name is only spaces', '   ', 'Lovelace'],
    ['the first name is an invisible character', '\u200b', 'Lovelace'],
    ['the last name has no letter', 'Ada', '--'],
    ['the last name is over fifty characters', 'Ada', 'a'.repeat(51)],
  ])('sends nothing while %s', async (_case, first, last) => {
    const put = vi.spyOn(api, 'put')
    const onSaved = renderDialog()

    if (first) {
      await userEvent.type(
        screen.getByRole('textbox', { name: 'First name' }),
        first
      )
    }
    if (last) {
      await userEvent.type(
        screen.getByRole('textbox', { name: 'Last name' }),
        last
      )
    }
    await userEvent.click(
      screen.getByRole('button', { name: 'Save and continue' })
    )

    // Said at the field that is wrong, which is marked as such.
    const wrong = screen.getByRole('textbox', {
      name: first.trim() && first !== '\u200b' ? 'Last name' : 'First name',
    })
    await waitFor(() => expect(wrong).toBeInvalid())
    expect(wrong).toHaveAccessibleDescription(REFUSED)
    expect(put).not.toHaveBeenCalled()
    expect(onSaved).not.toHaveBeenCalled()
  })

  test('does not go on when the account refuses the names', async () => {
    vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: false, message: REFUSED, message_key: REFUSED },
    })
    const onSaved = renderDialog()

    await userEvent.type(
      screen.getByRole('textbox', { name: 'First name' }),
      'Ada'
    )
    await userEvent.type(
      screen.getByRole('textbox', { name: 'Last name' }),
      'Lovelace'
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Save and continue' })
    )

    expect(await screen.findByRole('alert')).toHaveTextContent(REFUSED)
    expect(
      screen.getByRole('button', { name: 'Save and continue' })
    ).toBeEnabled()
    expect(onSaved).not.toHaveBeenCalled()
  })
})
