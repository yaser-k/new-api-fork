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
import { cleanup, render, renderHook, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { MobileDrawer } from '@/components/layout/components/mobile-drawer'
import { ProfileDropdown } from '@/components/profile-dropdown'
import { parseSidebarModulesAdmin } from '@/features/system-settings/maintenance/config'
import { SidebarModulesSection } from '@/features/system-settings/maintenance/sidebar-modules-section'
import { useSidebarData } from '@/hooks/use-sidebar-data'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

const USER = {
  id: 1,
  username: 'alice',
  role: 1,
  permissions: {},
  sidebar_modules: '',
} as unknown as AuthUser

// A deployment's texts: the page keeps its name, the menu item gets another.
beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  // jsdom lacks the Web Animations API the dropdown menu waits on.
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  i18next.addResourceBundle('en', 'translation', {
    Wallet: 'Balance page',
    Wallet_nav: 'Buy a plan',
  })
  useAuthStore.getState().auth.setUser(USER)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  i18next.removeResourceBundle('en', 'translation')
  useAuthStore.getState().auth.reset()
})

function queryClient(): QueryClient {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { SidebarModulesAdmin: '' })
  return client
}

async function renderAtRoot(ui: ReactNode): Promise<void> {
  const router = createRouter({
    routeTree: createRootRoute({ component: () => ui }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={queryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('the menu item that leads to the wallet page', () => {
  it('in the sidebar, takes its own text and not the page name', () => {
    const client = queryClient()
    const sidebar = renderHook(() => useSidebarData(), {
      wrapper: (props: { children: ReactNode }) => (
        <QueryClientProvider client={client}>
          {props.children}
        </QueryClientProvider>
      ),
    })

    const titles = sidebar.result.current.navGroups
      .flatMap((group) => group.items)
      .filter((item) => 'url' in item && item.url === '/billing')
      .map((item) => item.title)
    expect(titles).toEqual(['Buy a plan'])
  })

  it('in the profile menu, takes its own text and not the page name', async () => {
    await renderAtRoot(<ProfileDropdown />)

    await userEvent.click(screen.getByRole('button'))

    expect(
      await screen.findByRole('menuitem', { name: 'Buy a plan' })
    ).toBeVisible()
    expect(
      screen.queryByRole('menuitem', { name: 'Balance page' })
    ).not.toBeInTheDocument()
  })

  it('in the mobile drawer, takes its own text and not the page name', async () => {
    await renderAtRoot(
      <MobileDrawer
        isOpen
        onClose={() => undefined}
        homeUrl='/'
        displayLogo={null}
        displaySiteName='Site'
        loading={false}
        logoLoaded
        mobileLinksList={[]}
        showAuthButtons
        user={USER}
      />
    )

    expect(
      await screen.findByRole('link', { name: 'Buy a plan' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: 'Balance page' })
    ).not.toBeInTheDocument()
  })

  it('in the sidebar settings, is listed under the same text as in the sidebar', () => {
    render(
      <QueryClientProvider client={queryClient()}>
        <SidebarModulesSection
          config={parseSidebarModulesAdmin('')}
          initialSerialized=''
        />
      </QueryClientProvider>
    )

    expect(screen.getByText('Buy a plan')).toBeInTheDocument()
    expect(screen.queryByText('Balance page')).not.toBeInTheDocument()
  })
})

// A deployment that worded the page before the menu item had a key of its
// own keeps that wording in the menu.
describe('the menu item, where only the page has a text', () => {
  beforeEach(() => {
    i18next.removeResourceBundle('en', 'translation')
    i18next.addResourceBundle('en', 'translation', { Wallet: 'Balance page' })
  })

  it('in the sidebar, takes the page name', () => {
    const client = queryClient()
    const sidebar = renderHook(() => useSidebarData(), {
      wrapper: (props: { children: ReactNode }) => (
        <QueryClientProvider client={client}>
          {props.children}
        </QueryClientProvider>
      ),
    })

    const titles = sidebar.result.current.navGroups
      .flatMap((group) => group.items)
      .filter((item) => 'url' in item && item.url === '/billing')
      .map((item) => item.title)
    expect(titles).toEqual(['Balance page'])
  })

  it('in the profile menu, takes the page name', async () => {
    await renderAtRoot(<ProfileDropdown />)

    await userEvent.click(screen.getByRole('button'))

    expect(
      await screen.findByRole('menuitem', { name: 'Balance page' })
    ).toBeVisible()
  })

  it('in the mobile drawer, takes the page name', async () => {
    await renderAtRoot(
      <MobileDrawer
        isOpen
        onClose={() => undefined}
        homeUrl='/'
        displayLogo={null}
        displaySiteName='Site'
        loading={false}
        logoLoaded
        mobileLinksList={[]}
        showAuthButtons
        user={USER}
      />
    )

    expect(
      await screen.findByRole('link', { name: 'Balance page' })
    ).toBeInTheDocument()
  })

  it('in the sidebar settings, is listed under the page name', () => {
    render(
      <QueryClientProvider client={queryClient()}>
        <SidebarModulesSection
          config={parseSidebarModulesAdmin('')}
          initialSerialized=''
        />
      </QueryClientProvider>
    )

    expect(screen.getByText('Balance page')).toBeInTheDocument()
  })
})
