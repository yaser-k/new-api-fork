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
import { fireEvent, render, screen, within } from '@testing-library/react'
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
import { PublicHeader } from '../public-header'
import { TopNav } from '../top-nav'

// jsdom lays nothing out, so the bars are told whether their links fit. The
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
  Reflect.deleteProperty(window, 'scrollY')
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

const publicHeader = (
  <PublicHeader
    showThemeSwitch={false}
    showLanguageSwitcher={false}
    showNotifications={false}
    showAuthButtons={false}
  />
)

const appHeader = (
  <AppHeader
    showNotifications={false}
    showConfigDrawer={false}
    showProfileDropdown={false}
  />
)

/** The public bar's brand: the first link of the banner. */
async function publicBrand(): Promise<HTMLElement> {
  return within(await screen.findByRole('banner')).getAllByRole('link')[0]
}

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

  test('the brand box takes the room left over only while the links are in a row', async () => {
    const view = await renderBar(appHeader)
    const brand = await screen.findByRole('link', { name: 'Go to home' })
    expect(brand.parentElement).toHaveClass('flex-1')
    expect(brand.parentElement).not.toHaveClass('lg:flex-none')

    view.unmount()
    setFit({ collapsed: true })
    await renderBar(appHeader)

    const collapsed = await screen.findByRole('link', { name: 'Go to home' })
    expect(collapsed.parentElement).toHaveClass('lg:flex-none')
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

describe('public bar', () => {
  test('a bar that cannot hold its links offers the menu button beside the controls and opens the full-screen menu from it', async () => {
    setFit({ collapsed: true })
    await renderBar(publicHeader)

    const toggles = await screen.findAllByRole('button', { name: MENU })
    expect(toggles).toHaveLength(2)
    expect(linkRow()).toHaveAttribute('inert')
    expect(linkRow()).toHaveClass('invisible', 'fixed')

    await userEvent.click(toggles[0])

    for (const toggle of toggles) {
      expect(toggle).toHaveAttribute('aria-expanded', 'true')
    }
    const menuLinks = screen.getAllByRole('link', { name: 'Docs' })
    const overlay = menuLinks.at(-1)?.closest('div.fixed')
    expect(overlay).toHaveClass('pointer-events-auto')
    expect(overlay).not.toHaveClass('lg:hidden')
  })

  test('a bar that holds its links keeps one closed menu button, for narrow screens, and the row in reach', async () => {
    await renderBar(publicHeader)

    const toggle = await screen.findByRole('button', { name: MENU })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(linkRow()).not.toHaveAttribute('inert')
    const menuLinks = screen.getAllByRole('link', { name: 'Docs' })
    expect(menuLinks.at(-1)?.closest('div.fixed')).toHaveClass('lg:hidden')
  })

  test('on a wide screen neither the brand nor a link is squeezed, and the brand box takes the measured least width', async () => {
    await renderBar(publicHeader)

    const brand = await publicBrand()
    expect(brand).toHaveClass('lg:shrink-0')
    expect(brand.parentElement).toHaveClass('lg:min-w-[var(--header-brand)]')
    expect(brand.parentElement).not.toHaveClass('lg:min-w-36')
    expect(linkRow()).toHaveClass('shrink-0')
    expect(
      brand
        .closest('nav')
        ?.parentElement?.style.getPropertyValue('--header-brand')
    ).toBe('96px')
  })

  test('the brand box takes the room left over only while the links are in a row', async () => {
    const view = await renderBar(publicHeader)
    expect((await publicBrand()).parentElement).not.toHaveClass('lg:flex-none')

    view.unmount()
    setFit({ collapsed: true })
    await renderBar(publicHeader)

    expect((await publicBrand()).parentElement).toHaveClass('lg:flex-none')
  })

  test('between 1024 and 1279 px every link of the row carries the tighter side padding', async () => {
    await renderBar(publicHeader)
    await publicBrand()

    for (const link of within(linkRow()).getAllByRole('link')) {
      expect(link).toHaveClass('px-3', 'lg:max-xl:px-2')
    }
  })

  test('scrolled, the bar draws in to what its row needs, and to its usual width once the links are in the menu', async () => {
    const view = await renderBar(publicHeader)
    const brand = await publicBrand()
    const bar = brand.closest('nav')?.parentElement
    const fitted = 'lg:max-w-[max(52rem,calc(var(--header-bar)+4.125rem))]'
    expect(bar).not.toHaveClass(fitted)

    Object.defineProperty(window, 'scrollY', { configurable: true, value: 30 })
    fireEvent.scroll(window)

    expect(bar).toHaveClass('max-w-[52rem]', fitted)
    expect(bar?.style.getPropertyValue('--header-bar')).toBe('940px')

    view.unmount()
    setFit({ collapsed: true })
    await renderBar(publicHeader)
    fireEvent.scroll(window)

    const collapsedBar = (await publicBrand()).closest('nav')?.parentElement
    expect(collapsedBar).toHaveClass('max-w-[52rem]')
    expect(collapsedBar).not.toHaveClass(fitted)
  })
})
