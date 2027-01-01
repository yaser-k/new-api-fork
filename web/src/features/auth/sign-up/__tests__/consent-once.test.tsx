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
import { render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route as SignUpRoute } from '@/routes/(auth)/sign-up'

import { SignUp } from '..'

const token = 'q3Jv0Xb8T1mN5yZ2kL7pC4sW9dF6gH0aE3rU8iO1xVw'
const footerText = /By creating an account, you agree to our/
const clients: QueryClient[] = []

const bothDocuments = {
  user_agreement_enabled: true,
  privacy_policy_enabled: true,
}

function mockStatus(status: Record<string, unknown>, invitationIsValid = true) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/status') {
      return { data: { success: true, data: status } }
    }
    if (url === '/api/invitation/check') {
      return {
        data: invitationIsValid
          ? {
              success: true,
              data: { email: 'invitee@example.com', expired_time: 1 },
            }
          : {
              success: false,
              message: 'This invitation is invalid or has expired',
            },
      }
    }
    return { data: { success: true, data: null } }
  })
}

async function renderSignUp(initialEntry: string) {
  const root = createRootRoute({ component: Outlet })
  const auth = createRoute({ getParentRoute: () => root, id: '(auth)' })
  const signUp = createRoute({
    getParentRoute: () => auth,
    path: 'sign-up',
    validateSearch: SignUpRoute.options.validateSearch,
    component: SignUp,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([signUp])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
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

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  sessionStorage.clear()
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  localStorage.clear()
  sessionStorage.clear()
})

it('with both legal documents set and no invitation, the page holds the consent tick and no second consent line under the form', async () => {
  mockStatus(bothDocuments)
  await renderSignUp('/sign-up')

  expect(await screen.findByRole('checkbox')).toBeInTheDocument()
  expect(screen.getByText(/I have read and agree to the/)).toBeInTheDocument()
  expect(screen.queryByText(footerText)).toBeNull()
})

it('with both legal documents set and a valid invitation, the page holds the consent tick and no second consent line under the form', async () => {
  mockStatus({ ...bothDocuments, invitation_register_enabled: true })
  await renderSignUp(`/sign-up?invite=${token}`)

  expect(await screen.findByLabelText('Email')).toHaveValue(
    'invitee@example.com'
  )
  expect(await screen.findByRole('checkbox')).toBeInTheDocument()
  expect(screen.getByText(/I have read and agree to the/)).toBeInTheDocument()
  expect(screen.queryByText(footerText)).toBeNull()
})

it('with both legal documents set and an invalid invitation, the page holds neither the consent tick nor the consent line', async () => {
  mockStatus({ ...bothDocuments, invitation_register_enabled: true }, false)
  await renderSignUp(`/sign-up?invite=${token}`)

  expect(
    await screen.findByText('This invitation is invalid or has expired')
  ).toBeInTheDocument()
  expect(screen.queryByRole('checkbox')).toBeNull()
  expect(screen.queryByText(footerText)).toBeNull()
})

it('with no legal document set, the page holds neither the consent tick nor the consent line', async () => {
  mockStatus({})
  await renderSignUp('/sign-up')

  expect(
    await screen.findByRole('button', { name: 'Create account' })
  ).toBeInTheDocument()
  expect(screen.queryByRole('checkbox')).toBeNull()
  expect(screen.queryByText(footerText)).toBeNull()
})
