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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import type { UpdateOptionRequest } from '../../types'
import { BasicAuthSection } from '../basic-auth-section'

const defaults = {
  PasswordLoginEnabled: true,
  PasswordRegisterEnabled: true,
  EmailVerificationEnabled: false,
  RegisterEnabled: true,
  InvitationRegisterEnabled: false,
  InvitationValidHours: 72,
  EmailDomainRestrictionEnabled: false,
  EmailAliasRestrictionEnabled: false,
  EmailDomainWhitelist: '',
  RegisterPhoneRequiredEnabled: false,
  PhoneCountryCode: '',
  PhoneTrunkPrefix: '',
  PhoneNationalNumberPattern: '',
  RegisterPhoneHint: '',
  RegisterPhonePlaceholder: '',
  PhoneVerificationEnabled: false,
  PhoneVerificationSendURL: '',
  PhoneVerificationSendSecret: '',
  PhoneVerificationCodeLength: 6,
  PhoneVerificationCodeValidMinutes: 5,
  PhoneVerificationMaxAttempts: 5,
  PhoneVerificationResendSeconds: 60,
  PhoneVerificationNumberDailyLimit: 5,
  PhoneVerificationAddressHourlyLimit: 10,
  PhoneVerificationDailyLimit: 0,
}

function Fixture(props: { secretConfigured?: boolean }) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  )

  return (
    <QueryClientProvider client={client}>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <BasicAuthSection
          defaultValues={defaults}
          phoneSecretConfigured={props.secretConfigured}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

async function renderSettings(secretConfigured = false) {
  const route = createRootRoute({
    component: () => <Fixture secretConfigured={secretConfigured} />,
  })
  const router = createRouter({
    routeTree: route,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
}

function mockSave() {
  return vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, message: '' },
  })
}

beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
})

it('turning the phone requirement on with a format saves each option, trimmed', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  await user.click(
    screen.getByRole('switch', {
      name: 'Require a phone number at registration',
    })
  )
  await user.type(screen.getByLabelText('Country calling code'), ' 44 ')
  await user.type(screen.getByLabelText('Trunk prefix'), '0')
  await user.type(screen.getByLabelText('National number pattern'), '7\\d{{9}')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(4))
  const saved = Object.fromEntries(
    put.mock.calls.map(([, body]) => {
      const request = body as UpdateOptionRequest
      return [request.key, request.value]
    })
  )
  expect(saved).toEqual({
    RegisterPhoneRequiredEnabled: true,
    PhoneCountryCode: '44',
    PhoneTrunkPrefix: '0',
    PhoneNationalNumberPattern: '7\\d{9}',
  })
})

it('a country calling code that starts with 0 is refused on the field before saving', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  const code = screen.getByLabelText('Country calling code')
  await user.type(code, '044')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(code).toHaveAttribute('aria-invalid', 'true'))
  expect(code).toHaveAccessibleDescription(
    expect.stringContaining(
      'The country calling code must be one to three digits that do not start with 0'
    )
  )
  expect(put).not.toHaveBeenCalled()
})

it('the phone requirement says third-party sign-ins cannot create an account while it is on', async () => {
  await renderSettings()

  expect(
    screen.getByRole('switch', {
      name: 'Require a phone number at registration',
    })
  ).toHaveAccessibleDescription(
    expect.stringContaining(
      'While this is on, third-party sign-ins cannot create an account'
    )
  )
})

it('the phone format fields are written left to right', async () => {
  await renderSettings()

  for (const label of [
    'Country calling code',
    'Trunk prefix',
    'National number pattern',
  ]) {
    expect(screen.getByLabelText(label)).toHaveAttribute('dir', 'ltr')
  }
})

it('the administrator hint for the sign-up phone field is saved trimmed', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  await user.type(
    screen.getByLabelText('Phone number hint'),
    '  Mobile numbers only.  '
  )
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({
    key: 'RegisterPhoneHint',
    value: 'Mobile numbers only.',
  })
})

it('the administrator hint field takes at most 200 characters', async () => {
  const user = userEvent.setup()
  await renderSettings()

  const hint = screen.getByLabelText('Phone number hint')
  await user.click(hint)
  await user.paste('x'.repeat(201))

  expect(hint).toHaveAttribute('maxLength', '200')
  expect(hint).toHaveValue('x'.repeat(200))
})

it('turning phone verification on saves the switch, the send address and the secret, trimmed', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  await user.click(
    screen.getByRole('switch', { name: 'Verify phone numbers with a code' })
  )
  await user.type(
    screen.getByLabelText('Code send address'),
    ' http://127.0.0.1:9000/send '
  )
  await user.type(screen.getByLabelText('Signing secret'), ' shared-secret ')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(3))
  const saved = Object.fromEntries(
    put.mock.calls.map(([, body]) => {
      const request = body as UpdateOptionRequest
      return [request.key, request.value]
    })
  )
  expect(saved).toEqual({
    PhoneVerificationEnabled: true,
    PhoneVerificationSendURL: 'http://127.0.0.1:9000/send',
    PhoneVerificationSendSecret: 'shared-secret',
  })
  // The server turns the switch on only once the address and secret are set.
  expect(put.mock.calls.at(-1)?.[1]).toEqual({
    key: 'PhoneVerificationEnabled',
    value: true,
  })
  await waitFor(() =>
    expect(screen.getByLabelText('Signing secret')).toHaveValue('')
  )
})

it('the signing secret is write-only: the field starts empty and says only whether one is set', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings(true)

  const secret = screen.getByLabelText('Signing secret')
  expect(secret).toHaveValue('')
  expect(secret).toHaveAccessibleDescription(
    'A secret is set. Leave blank to keep it.'
  )
  await user.click(
    screen.getByRole('switch', { name: 'Verify phone numbers with a code' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({
    key: 'PhoneVerificationEnabled',
    value: true,
  })
})

it('without a secret set, the secret field says that codes are not sent', async () => {
  await renderSettings()

  expect(screen.getByLabelText('Signing secret')).toHaveAccessibleDescription(
    'No secret is set. Codes are not sent without one.'
  )
  expect(screen.getByLabelText('Code send address')).toHaveAttribute(
    'dir',
    'ltr'
  )
})

it('a code length outside its range is refused on the field before saving', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  const length = screen.getByLabelText('Code length')
  await user.clear(length)
  await user.type(length, '3')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(length).toHaveAttribute('aria-invalid', 'true'))
  expect(length).toHaveAccessibleDescription(
    expect.stringContaining('Enter a whole number in the range shown below.')
  )
  expect(put).not.toHaveBeenCalled()
})

it('a send address that is not an http or https URL is refused on the field', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  const address = screen.getByLabelText('Code send address')
  await user.type(address, 'ftp://127.0.0.1/send')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(address).toHaveAttribute('aria-invalid', 'true'))
  expect(put).not.toHaveBeenCalled()
})

it('turning phone verification off with its address cleared saves the switch first', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  const route = createRootRoute({
    component: () => <EnabledFixture />,
  })
  const router = createRouter({
    routeTree: route,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)

  await user.click(
    screen.getByRole('switch', { name: 'Verify phone numbers with a code' })
  )
  await user.clear(screen.getByLabelText('Code send address'))
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls.map(([, body]) => body)).toEqual([
    { key: 'PhoneVerificationEnabled', value: false },
    { key: 'PhoneVerificationSendURL', value: '' },
  ])
})

function EnabledFixture() {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  )
  return (
    <QueryClientProvider client={client}>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <BasicAuthSection
          defaultValues={{
            ...defaults,
            PhoneVerificationEnabled: true,
            PhoneVerificationSendURL: 'http://127.0.0.1:9000/send',
          }}
          phoneSecretConfigured
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

it('the example for the sign-up phone field is saved trimmed and says where it shows', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  const placeholder = screen.getByLabelText('Phone number placeholder')
  expect(placeholder).toHaveAccessibleDescription(
    'The example shown inside the number field on the sign-up page. Leave empty to show none.'
  )
  await user.type(placeholder, '  07911 123456  ')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({
    key: 'RegisterPhonePlaceholder',
    value: '07911 123456',
  })
})

it('an example longer than 50 characters is refused on the field before saving', async () => {
  const put = mockSave()
  const user = userEvent.setup()
  await renderSettings()

  const placeholder = screen.getByLabelText('Phone number placeholder')
  await user.click(placeholder)
  await user.paste('x'.repeat(51))
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() =>
    expect(placeholder).toHaveAttribute('aria-invalid', 'true')
  )
  expect(placeholder).toHaveAccessibleDescription(
    expect.stringContaining(
      'The phone number placeholder must be at most 50 characters'
    )
  )
  expect(put).not.toHaveBeenCalled()
})
