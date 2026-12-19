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
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { UserAuthForm } from '../components/user-auth-form'

const consentRefusal = 'Please agree to the legal terms first'
const legalDocuments = {
  user_agreement_enabled: true,
  privacy_policy_enabled: true,
}

const clients: QueryClient[] = []

function mockNetwork(status: Record<string, unknown>) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/status') return { data: { success: true, data: status } }
    return { data: { success: true, data: null } }
  })
  return vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Username or password is incorrect' },
  })
}

async function renderSignIn() {
  const root = createRootRoute({ component: Outlet })
  const router = createRouter({
    routeTree: root.addChildren([
      createRoute({
        getParentRoute: () => root,
        path: '/sign-in',
        component: UserAuthForm,
      }),
    ]),
    history: createMemoryHistory({ initialEntries: ['/sign-in'] }),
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
  return userEvent.setup()
}

async function submitPassword(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByLabelText('Username or Email'), 'returning-user')
  await user.type(screen.getByLabelText('Password'), 'returning-password')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
}

function expectPasswordSignInSent(post: ReturnType<typeof mockNetwork>) {
  expect(post).toHaveBeenCalledWith(
    '/api/user/login?turnstile=',
    { username: 'returning-user', password: 'returning-password' },
    { skipAuthRefresh: true }
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  sessionStorage.clear()
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  localStorage.clear()
  sessionStorage.clear()
})

describe('sign-in consent with a legal document set', () => {
  it.each([
    ['password sign-in only', {}],
    ['passkey sign-in', { passkey_login: true }],
    [
      'GitHub and WeChat sign-in while registration is closed',
      { github_oauth: true, wechat_login: true, register_enabled: false },
    ],
  ])(
    'with %s, the form holds no consent tick and sends the password sign-in without the consent toast',
    async (_, ways) => {
      const error = vi.spyOn(toast, 'error')
      const post = mockNetwork({ ...legalDocuments, ...ways })
      const user = await renderSignIn()

      const submit = await screen.findByRole('button', { name: 'Sign in' })
      expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
      expect(submit).toBeEnabled()

      await submitPassword(user)

      await waitFor(() => expectPasswordSignInSent(post))
      expect(error).not.toHaveBeenCalledWith(consentRefusal)
    }
  )

  it('with Telegram sign-in while registration is closed, the Telegram button is enabled without a tick', async () => {
    mockNetwork({
      ...legalDocuments,
      telegram_oauth: true,
      register_enabled: false,
    })
    await renderSignIn()

    expect(
      await screen.findByRole('button', { name: /Continue with Telegram/ })
    ).toBeEnabled()
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  })

  it('with passkey sign-in on a supporting browser, the passkey button is enabled without a tick', async () => {
    vi.stubGlobal('PublicKeyCredential', class {})
    mockNetwork({ ...legalDocuments, passkey_login: true })
    await renderSignIn()

    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Sign in with Passkey' })
      ).toBeEnabled()
    )
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  })

  it.each([
    ['GitHub', { github_oauth: true }],
    ['Discord', { discord_oauth: true }],
    ['OIDC', { oidc_enabled: true }],
    ['LinuxDO', { linuxdo_oauth: true }],
    [
      'Acme',
      {
        custom_oauth_providers: [
          {
            id: 1,
            name: 'Acme',
            slug: 'acme',
            icon: '',
            client_id: 'acme-client',
            authorization_endpoint: 'https://sso.example.com/authorize',
            scopes: 'openid',
          },
        ],
      },
    ],
    ['WeChat', { wechat_login: true }],
    ['Telegram', { telegram_oauth: true }],
  ])(
    'with %s sign-in, its button stays disabled and the password sign-in is refused until the tick',
    async (provider, ways) => {
      const error = vi.spyOn(toast, 'error')
      const post = mockNetwork({ ...legalDocuments, ...ways })
      const user = await renderSignIn()

      const providerButton = await screen.findByRole('button', {
        name: new RegExp(`Continue with ${provider}`),
      })
      const consent = screen.getByRole('checkbox')
      expect(consent).not.toBeChecked()
      expect(providerButton).toBeDisabled()

      await submitPassword(user)

      await waitFor(() => expect(error).toHaveBeenCalledWith(consentRefusal))
      expect(post).not.toHaveBeenCalled()

      await user.click(consent)

      expect(providerButton).toBeEnabled()
      await user.click(screen.getByRole('button', { name: 'Sign in' }))
      await waitFor(() => expectPasswordSignInSent(post))
    }
  )
})

describe('sign-in consent with no legal document set', () => {
  it.each([
    ['no third-party sign-in', {}, null],
    ['GitHub sign-in', { github_oauth: true }, /Continue with GitHub/],
    ['WeChat sign-in', { wechat_login: true }, /Continue with WeChat/],
  ])(
    'with %s, the form holds no consent tick and leaves every way enabled',
    async (_, ways, providerButtonName) => {
      mockNetwork(ways)
      await renderSignIn()

      expect(
        await screen.findByRole('button', { name: 'Sign in' })
      ).toBeEnabled()
      if (providerButtonName) {
        expect(
          await screen.findByRole('button', { name: providerButtonName })
        ).toBeEnabled()
      }
      expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    }
  )
})
