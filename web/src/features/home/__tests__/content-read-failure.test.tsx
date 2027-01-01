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
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { getHomePageContent } from '../api'
import { Home } from '../index'

vi.mock('../api', () => ({ getHomePageContent: vi.fn() }))

vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: React.ReactNode }) => (
    <div>{props.children}</div>
  ),
}))

vi.mock('@/components/layout/components/footer', () => ({
  Footer: () => null,
}))

vi.mock('@/context/theme-provider', () => ({
  useTheme: () => ({ resolvedTheme: 'light' }),
}))

const STORAGE_KEY = 'home_page_content'
const builtInHeadline = 'Unified API Gateway for'
const failureSentence = 'The home page could not be loaded.'

async function renderHome() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {})
  const router = createRouter({
    routeTree: createRootRoute({ component: Home }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  localStorage.clear()
  vi.mocked(getHomePageContent).mockReset()
  vi.spyOn(toast, 'error').mockImplementation(() => '')
})

afterEach(() => {
  localStorage.clear()
})

it('when the read fails and nothing is kept, the page shows the failure with a retry and not the built-in landing', async () => {
  vi.mocked(getHomePageContent).mockRejectedValue(new Error('Network Error'))

  const view = await renderHome()

  const sentence = await screen.findByText(failureSentence)
  expect(sentence).toBeVisible()
  expect(
    view.container.querySelector('[data-home-content-state="failed"]')
  ).toContainElement(sentence)
  expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  expect(screen.queryByText(builtInHeadline)).not.toBeInTheDocument()
  expect(toast.error).toHaveBeenCalledTimes(1)
})

it('when the retry is pressed and the read now answers, the page shows the content in place of the failure', async () => {
  const user = userEvent.setup()
  vi.mocked(getHomePageContent)
    .mockRejectedValueOnce(new Error('Network Error'))
    .mockResolvedValue({ success: true, data: 'The home page of this site' })
  const view = await renderHome()

  await user.click(await screen.findByRole('button', { name: 'Retry' }))

  expect(await screen.findByText('The home page of this site')).toBeVisible()
  expect(screen.queryByText(failureSentence)).not.toBeInTheDocument()
  expect(
    view.container.querySelector('[data-home-content-state="failed"]')
  ).toBeNull()
  expect(getHomePageContent).toHaveBeenCalledTimes(2)
})

it('when the read fails and a copy is kept, the page shows the kept copy', async () => {
  localStorage.setItem(STORAGE_KEY, 'The kept home page')
  vi.mocked(getHomePageContent).mockRejectedValue(new Error('Network Error'))

  await renderHome()

  expect(await screen.findByText('The kept home page')).toBeVisible()
  expect(screen.queryByText(failureSentence)).not.toBeInTheDocument()
  expect(screen.queryByText(builtInHeadline)).not.toBeInTheDocument()
  expect(toast.error).toHaveBeenCalledTimes(1)
})

it('when the answer is not a success and a copy is kept, the page shows the kept copy and keeps it', async () => {
  localStorage.setItem(STORAGE_KEY, 'The kept home page')
  vi.mocked(getHomePageContent).mockResolvedValue({
    success: false,
    message: 'Too many requests',
  })

  await renderHome()

  expect(await screen.findByText('The kept home page')).toBeVisible()
  await waitFor(() => expect(toast.error).toHaveBeenCalledTimes(1))
  expect(localStorage.getItem(STORAGE_KEY)).toBe('The kept home page')
  expect(screen.getByText('The kept home page')).toBeVisible()
  expect(screen.queryByText(failureSentence)).not.toBeInTheDocument()
  expect(screen.queryByText(builtInHeadline)).not.toBeInTheDocument()
})

it('when the answer is not a success and nothing is kept, the page shows the failure and not the built-in landing', async () => {
  vi.mocked(getHomePageContent).mockResolvedValue({
    success: false,
    message: 'Too many requests',
  })

  const view = await renderHome()

  const sentence = await screen.findByText(failureSentence)
  expect(
    view.container.querySelector('[data-home-content-state="failed"]')
  ).toContainElement(sentence)
  expect(screen.queryByText(builtInHeadline)).not.toBeInTheDocument()
})

it('when the read answers a success with no content over a kept copy, the page drops the copy and draws the built-in landing as before', async () => {
  localStorage.setItem(STORAGE_KEY, 'The kept home page')
  vi.mocked(getHomePageContent).mockResolvedValue({ success: true, data: '' })

  await renderHome()

  expect(await screen.findByText(builtInHeadline)).toBeInTheDocument()
  expect(localStorage.getItem(STORAGE_KEY)).toBeNull()
  expect(screen.queryByText('The kept home page')).not.toBeInTheDocument()
  expect(screen.queryByText(failureSentence)).not.toBeInTheDocument()
})

it('when the read answers with no content, the page draws the built-in landing as before', async () => {
  vi.mocked(getHomePageContent).mockResolvedValue({ success: true, data: '' })

  await renderHome()

  expect(await screen.findByText(builtInHeadline)).toBeInTheDocument()
  expect(screen.queryByText(failureSentence)).not.toBeInTheDocument()
  expect(toast.error).not.toHaveBeenCalled()
})
