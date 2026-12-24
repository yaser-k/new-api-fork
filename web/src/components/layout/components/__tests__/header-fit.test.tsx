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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { SidebarProvider } from '@/components/ui/sidebar'
import { DirectionProvider } from '@/context/direction-provider'
import { SearchProvider } from '@/context/search-provider'
import type { HeaderFit } from '@/hooks/use-header-fit'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { AppHeader } from '../app-header'
import { TopNav } from '../top-nav'

// jsdom lays nothing out, so the bar is told whether its links fit. The
// reading of the widths has its own tests beside the hook.
const measured = vi.hoisted(() => ({
  fit: { collapsed: false, brandWidth: 96, barWidth: 940 },
}))

vi.mock('@/hooks/use-header-fit', () => ({
  useHeaderFit: () => ({
    fit: measured.fit,
    brandRef: () => undefined,
    groupRef: () => undefined,
    linksRef: () => undefined,
    placeRef: () => undefined,
  }),
}))

const MENU = 'Toggle navigation menu'
const TWO_LINKS = [
  { title: 'Home', href: '/' },
  { title: 'Docs', href: '/docs' },
]

beforeEach(() => {
  setFit({ collapsed: false })
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: '' },
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function setFit(fit: Partial<HeaderFit>) {
  measured.fit = { collapsed: false, brandWidth: 96, barWidth: 940, ...fit }
}

/** Renders `ui` at `/` with the default top links. */
async function renderBar(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { system_name: 'Site' })
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <DirectionProvider>
          <SearchProvider>
            <SidebarProvider>{ui}</SidebarProvider>
          </SearchProvider>
        </DirectionProvider>
      ),
    }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

const appHeader = (
  <AppHeader
    showNotifications={false}
    showConfigDrawer={false}
    showProfileDropdown={false}
  />
)

/** The bar's own row of links: the one that holds its first Home link. */
function linkRow(): HTMLElement {
  const row = screen.getAllByRole('link', { name: 'Home' })[0].parentElement
  if (!row) throw new Error('the Home link has no parent')
  return row
}

describe('console link row', () => {
  test('collapsed, the menu button is offered at every width and the row is out of reach', async () => {
    await renderBar(<TopNav links={TWO_LINKS} collapsed />)

    const button = await screen.findByRole('button', { name: MENU })
    expect(button.parentElement).not.toHaveClass('lg:hidden')
    expect(linkRow()).toHaveAttribute('inert')
    expect(linkRow()).toHaveClass('invisible', 'fixed')
  })

  test('not collapsed, the named menu button is kept to narrow screens and the row is in reach', async () => {
    await renderBar(<TopNav links={TWO_LINKS} />)

    const button = await screen.findByRole('button', { name: MENU })
    expect(button.parentElement).toHaveClass('lg:hidden')
    expect(linkRow()).not.toHaveAttribute('inert')
    expect(linkRow()).not.toHaveClass('invisible')
  })

  test('collapsed, the menu lists every link', async () => {
    await renderBar(<TopNav links={TWO_LINKS} collapsed />)

    await userEvent.click(await screen.findByRole('button', { name: MENU }))
    const menu = await screen.findByRole('menu')

    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent)
    ).toEqual(['Home', 'Docs'])
  })
})

describe('console bar', () => {
  test('a bar that cannot hold its links hands them to the menu button', async () => {
    setFit({ collapsed: true })
    await renderBar(appHeader)

    const button = await screen.findByRole('button', { name: MENU })
    expect(button.parentElement).not.toHaveClass('lg:hidden')
    expect(linkRow()).toHaveAttribute('inert')
  })

  test('on a wide screen the brand is not squeezed and its box takes the measured least width', async () => {
    await renderBar(appHeader)

    const brand = await screen.findByRole('link', { name: 'Go to home' })
    expect(brand).toHaveClass('lg:shrink-0')
    expect(brand.parentElement).toHaveClass('lg:min-w-[var(--header-brand)]')
    expect(brand.parentElement?.style.getPropertyValue('--header-brand')).toBe(
      '96px'
    )
  })

  test('on a wide screen the search box gives room first: it may shrink to its icon, and the links and controls with it', async () => {
    await renderBar(appHeader)

    const search = await screen.findByRole('button', { name: 'Search' })
    expect(search).toHaveClass('lg:shrink', 'lg:min-w-8', 'lg:overflow-hidden')
    expect(search.parentElement).toHaveClass('lg:shrink', 'lg:min-w-0')
    expect(linkRow().parentElement).toHaveClass('shrink-0')
  })
})
