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
import { act, cleanup, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, describe, expect, it } from 'vitest'

import type { UserProfile } from '../../types'
import { ProfileHeader } from '../profile-header'

const profile = {
  id: 47,
  username: 'reviewer',
  display_name: 'Review Account',
  role: 1,
  group: 'pro',
  email: 'reviewer@example.com',
  quota: 0,
  used_quota: 0,
  request_count: 0,
  status: 1,
} as UserProfile

/** The value the header shows beside a label. */
function valueOf(label: string): HTMLElement {
  const term = screen
    .getAllByRole('term')
    .find((element) => element.textContent === label)
  if (!term) throw new Error(`no label ${label}`)
  const value = term.nextElementSibling
  if (!(value instanceof HTMLElement)) throw new Error(`no value for ${label}`)
  return value
}

afterEach(async () => {
  cleanup()
  await i18next.changeLanguage('en')
})

describe('ProfileHeader account details', () => {
  it('shows each detail beside its label', () => {
    render(<ProfileHeader profile={profile} loading={false} />)

    expect(valueOf('Username')).toHaveTextContent('reviewer')
    expect(valueOf('Group')).toHaveTextContent('pro')
    expect(valueOf('Role')).toHaveTextContent('User')
    expect(valueOf('Email')).toHaveTextContent('reviewer@example.com')
  })

  it('names the group by the display name the operator gave it, in the interface language', async () => {
    const named = {
      ...profile,
      group_labels: { en: 'Professional', fr: 'Professionnel' },
    }
    render(<ProfileHeader profile={named} loading={false} />)
    expect(valueOf('Group')).toHaveTextContent('Professional')

    await act(async () => {
      await i18next.changeLanguage('fr')
    })
    expect(valueOf('Group')).toHaveTextContent('Professionnel')
  })

  it('falls back to the English name when the interface language has none', async () => {
    await i18next.changeLanguage('ja')
    render(
      <ProfileHeader
        profile={{ ...profile, group_labels: { en: 'Professional' } }}
        loading={false}
      />
    )
    expect(valueOf('Group')).toHaveTextContent('Professional')
  })

  it('does not show a user their numeric user ID', () => {
    render(<ProfileHeader profile={profile} loading={false} />)

    expect(screen.queryByText(/User ID/)).not.toBeInTheDocument()
    expect(screen.queryByText(/47/)).not.toBeInTheDocument()
  })

  it('still shows an administrator the user ID', () => {
    render(<ProfileHeader profile={{ ...profile, role: 10 }} loading={false} />)

    expect(screen.getByText('User ID 47')).toBeInTheDocument()
  })
})
