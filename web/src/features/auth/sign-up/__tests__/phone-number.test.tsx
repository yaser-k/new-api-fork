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
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SignUpForm } from '../components/sign-up-form'

const clients: QueryClient[] = []

function mockApi(status: Record<string, unknown>) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/status') return { data: { success: true, data: status } }
    return { data: { success: true, data: null } }
  })
  return vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, message: '' },
  })
}

async function renderSignUpForm() {
  const root = createRootRoute({ component: Outlet })
  const signUp = createRoute({
    getParentRoute: () => root,
    path: '/sign-up',
    component: () => <SignUpForm />,
  })
  const signIn = createRoute({
    getParentRoute: () => root,
    path: '/sign-in',
    component: () => <div>Sign-in page</div>,
  })
  const router = createRouter({
    routeTree: root.addChildren([signUp, signIn]),
    history: createMemoryHistory({ initialEntries: ['/sign-up'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

async function fillAccount(user: ReturnType<typeof userEvent.setup>) {
  await user.type(await screen.findByLabelText('Username'), 'phone-user')
  await user.type(screen.getByLabelText('Password'), 'phone-password')
  await user.type(screen.getByLabelText('Confirm password'), 'phone-password')
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  localStorage.clear()
})

it('with the phone number required, the form posts the number as typed, Persian digits included', async () => {
  const user = userEvent.setup()
  const post = mockApi({ register_phone_required: true })
  await renderSignUpForm()

  const phone = await screen.findByLabelText('Mobile number')
  expect(phone).toHaveAttribute('type', 'tel')
  expect(phone).toHaveAttribute('dir', 'ltr')
  await fillAccount(user)
  await user.type(phone, '۰۷۹۱۱ ۱۲۳۴۵۶')
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  const [url, payload] = post.mock.calls[0]
  expect(url).toBe('/api/user/register')
  expect(payload).toMatchObject({
    username: 'phone-user',
    phone: '۰۷۹۱۱ ۱۲۳۴۵۶',
  })
})

it('with the phone number required, an empty field stops the sign-up with a field error', async () => {
  const user = userEvent.setup()
  const post = mockApi({ register_phone_required: true })
  await renderSignUpForm()

  await fillAccount(user)
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  const phone = screen.getByLabelText('Mobile number')
  await waitFor(() => expect(phone).toHaveAttribute('aria-invalid', 'true'))
  expect(phone).toHaveAccessibleDescription(
    expect.stringContaining('Phone number is required')
  )
  expect(post).not.toHaveBeenCalled()
})

it('without an administrator hint, nothing is shown under the phone field', async () => {
  mockApi({ register_phone_required: true })
  await renderSignUpForm()

  expect(
    await screen.findByLabelText('Mobile number')
  ).toHaveAccessibleDescription('')
  expect(
    screen.queryByText('You can use spaces, hyphens, dots and brackets.')
  ).toBeNull()
})

it('the administrator hint alone shows under the phone field, as plain text', async () => {
  mockApi({
    register_phone_required: true,
    register_phone_hint: '<b>Mobile numbers only</b>',
  })
  await renderSignUpForm()

  const phone = await screen.findByLabelText('Mobile number')
  expect(phone).toHaveAccessibleDescription('<b>Mobile numbers only</b>')
  expect(screen.getByText('<b>Mobile numbers only</b>')).toBeInTheDocument()
  expect(document.querySelector('b')).toBeNull()
})

it('the administrator placeholder is the example inside the phone field', async () => {
  mockApi({
    register_phone_required: true,
    register_phone_placeholder: '07911 123456',
  })
  await renderSignUpForm()

  expect(await screen.findByLabelText('Mobile number')).toHaveAttribute(
    'placeholder',
    '07911 123456'
  )
})

it('without an administrator placeholder, the phone field shows none', async () => {
  mockApi({ register_phone_required: true })
  await renderSignUpForm()

  expect(await screen.findByLabelText('Mobile number')).not.toHaveAttribute(
    'placeholder'
  )
})

it('with email verification on, the email field is labelled Email and its code field names the email code', async () => {
  mockApi({ email_verification: true })
  await renderSignUpForm()

  expect(await screen.findByLabelText('Email')).toHaveAttribute('type', 'email')
  expect(screen.queryByText('Email (required for verification)')).toBeNull()
  expect(
    screen.getByPlaceholderText('Email verification code')
  ).toBeInTheDocument()
})

it('the password field states its length rule once: in the placeholder, then as a count while typing', async () => {
  const user = userEvent.setup()
  mockApi({})
  await renderSignUpForm()

  const password = await screen.findByLabelText('Password')
  expect(password).toHaveAttribute(
    'placeholder',
    'Enter password (8–128 characters)'
  )
  expect(screen.queryByText('8–128 characters')).toBeNull()
  expect(screen.queryByText('Password requirement')).toBeNull()

  await user.type(password, 'Ab1!')
  expect(screen.getAllByText('Characters needed: 4')).toHaveLength(1)
})

it('without the requirement, the form shows no phone field and posts no number', async () => {
  const user = userEvent.setup()
  const post = mockApi({ register_phone_required: false })
  await renderSignUpForm()

  await fillAccount(user)
  expect(screen.queryByLabelText('Mobile number')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][1]).not.toHaveProperty('phone', expect.anything())
})

it('with the phone number required, the sign-up page shows no third-party sign-up buttons', async () => {
  mockApi({
    register_phone_required: true,
    github_oauth: true,
    wechat_login: true,
  })
  await renderSignUpForm()

  expect(await screen.findByLabelText('Mobile number')).toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Continue with GitHub/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Continue with WeChat/ })
  ).not.toBeInTheDocument()
})

it('without the phone number required, the sign-up page keeps its third-party sign-up buttons', async () => {
  mockApi({
    register_phone_required: false,
    github_oauth: true,
    wechat_login: true,
  })
  await renderSignUpForm()

  expect(
    await screen.findByRole('button', { name: /Continue with GitHub/ })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: /Continue with WeChat/ })
  ).toBeInTheDocument()
  expect(screen.queryByLabelText('Mobile number')).not.toBeInTheDocument()
})

function mockPhoneCodeApi() {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/status') {
      return {
        data: {
          success: true,
          data: {
            register_phone_required: true,
            phone_verification: true,
            register_phone_verification: true,
            phone_code_length: 6,
            phone_code_resend_seconds: 60,
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  return vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verification/phone') {
      return {
        data: { success: true, data: { resend_after: 45, code_length: 6 } },
      }
    }
    return { data: { success: true, message: '' } }
  })
}

it('with phone verification on, the send button beside the number requests a code and shows the wait the server states', async () => {
  const user = userEvent.setup()
  const post = mockPhoneCodeApi()
  await renderSignUpForm()

  const send = await screen.findByRole('button', { name: 'Send code' })
  expect(send).toBeDisabled()
  await user.type(screen.getByLabelText('Mobile number'), '07911 123456')
  await user.click(send)

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/verification/phone',
      expect.objectContaining({ phone: '07911 123456', language: 'en' }),
      expect.objectContaining({ params: { turnstile: '' } })
    )
  )
  const resend = await screen.findByRole('button', { name: 'Resend (45s)' })
  expect(resend).toBeDisabled()
})

it('with phone verification on, the code field is written left to right and suggests one-time-code autofill', async () => {
  mockPhoneCodeApi()
  await renderSignUpForm()

  const code = await screen.findByRole('textbox', {
    name: 'Mobile number verification code',
  })
  expect(code).toHaveAttribute('id', 'sign-up-phone-code')
  expect(code).toHaveAttribute('name', 'sign-up-phone-code')
  expect(code).toHaveAttribute('dir', 'ltr')
  expect(code).toHaveAttribute('inputmode', 'numeric')
  expect(code).toHaveAttribute('autocomplete', 'one-time-code')
})

it('with phone verification on, the code field has no visible label and names itself in its placeholder', async () => {
  mockPhoneCodeApi()
  await renderSignUpForm()

  const code = await screen.findByRole('textbox', {
    name: 'Mobile number verification code',
  })
  expect(code).toHaveAttribute('placeholder', 'Mobile number verification code')
  expect(code).toHaveAttribute('aria-label', 'Mobile number verification code')
  expect((code as HTMLInputElement).labels).toHaveLength(0)
  expect(screen.queryByText('Code sent to your phone number')).toBeNull()
})

it('with phone verification on, the sign-up posts the code in ASCII digits whatever script it was typed in', async () => {
  const user = userEvent.setup()
  const post = mockPhoneCodeApi()
  await renderSignUpForm()

  await fillAccount(user)
  await user.type(screen.getByLabelText('Mobile number'), '07911 123456')
  await user.type(
    screen.getByRole('textbox', { name: 'Mobile number verification code' }),
    '۰۴۸ ۲۱۳'
  )
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/register',
      expect.objectContaining({
        phone: '07911 123456',
        phone_verification_code: '048213',
      }),
      expect.anything()
    )
  )
})

it('with phone verification on, a sign-up without the code is not sent', async () => {
  const user = userEvent.setup()
  const post = mockPhoneCodeApi()
  await renderSignUpForm()

  await fillAccount(user)
  await user.type(screen.getByLabelText('Mobile number'), '07911 123456')
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  await waitFor(() =>
    expect(screen.getByLabelText('Mobile number')).toHaveValue('07911 123456')
  )
  expect(post).not.toHaveBeenCalled()
})

it('with the phone number required but verification off, the form shows no code field and posts no code', async () => {
  const user = userEvent.setup()
  const post = mockApi({ register_phone_required: true })
  await renderSignUpForm()

  await fillAccount(user)
  await user.type(screen.getByLabelText('Mobile number'), '07911 123456')
  expect(
    screen.queryByRole('textbox', { name: 'Mobile number verification code' })
  ).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send code' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Create account' }))

  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][1]).not.toHaveProperty(
    'phone_verification_code',
    expect.anything()
  )
})
