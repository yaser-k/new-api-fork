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
import { DirectionProvider } from '@base-ui/react/direction-provider'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fa from '@/i18n/locales/fa.json'
import { mapStatusDataToConfig } from '@/lib/status-query'
import { Route as BillingRoute } from '@/routes/_authenticated/billing/index'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { SubscriptionPlansCard } from '../subscription-plans-card'

const GROUP_INCLUDED = "Your current group already includes this plan's group."
const PLAN_GRID = [
  'grid',
  'grid-cols-1',
  '@2xl:grid-cols-2',
  '@4xl:grid-cols-3',
]

interface PlanFixture {
  title: string
  group?: string
  unit?: string
  value?: number
  seconds?: number
  labels?: Record<string, string>
  included?: boolean
}

const server = vi.hoisted(() => ({
  plans: [] as object[],
  planRequests: 0,
  selfRequests: 0,
}))

vi.mock('@/features/subscriptions/api', () => ({
  getPublicPlans: async () => {
    server.planRequests += 1
    return { success: true, data: server.plans }
  },
  getSelfSubscriptionFull: async () => {
    server.selfRequests += 1
    return {
      success: true,
      data: { billing_preference: 'subscription_first', subscriptions: [] },
    }
  },
  updateBillingPreference: async () => ({ success: true }),
}))

// The server lists the plans in this order.
function listPlans(plans: PlanFixture[]): void {
  server.plans = plans.map((plan, index) => ({
    plan: {
      id: index + 1,
      title: plan.title,
      price_amount: 50,
      duration_unit: plan.unit ?? 'month',
      duration_value: plan.value ?? 1,
      custom_seconds: plan.seconds,
      enabled: true,
      upgrade_group: plan.group ?? '',
    },
    upgrade_group_labels: plan.labels,
    included_in_user_group: plan.included,
  }))
}

// What /api/status answers for the plan tabs reaches the page as it does in
// the app.
function setPlanTabs(tabs: unknown): void {
  useSystemConfigStore
    .getState()
    .setConfig(mapStatusDataToConfig({ subscription_plan_tabs: tabs }))
}

async function renderPage(
  address = '/billing',
  direction: 'ltr' | 'rtl' = 'ltr'
) {
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const billing = createRoute({
    getParentRoute: () => auth,
    path: 'billing/',
    validateSearch: BillingRoute.options.validateSearch,
    component: () => <SubscriptionPlansCard topupInfo={null} />,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([billing])]),
    history: createMemoryHistory({ initialEntries: [address] }),
  })
  render(
    <DirectionProvider direction={direction}>
      <QueryClientProvider client={new QueryClient()}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </DirectionProvider>
  )
  await screen.findAllByRole('button', { name: 'Subscribe Now' })
  return router
}

// The name each tab shows, in document order.
function tabNames(): string[] {
  return screen
    .getAllByRole('tab')
    .map((tab) => tab.firstElementChild?.textContent ?? '')
}

// The titles of the plan cards that are drawn, in document order.
function planTitles(container: HTMLElement = document.body): string[] {
  return within(container)
    .getAllByRole('heading', { level: 4 })
    .map((title) => title.textContent ?? '')
}

function rowHeadings(): string[] {
  return screen
    .getAllByRole('heading', { level: 3 })
    .map((heading) => heading.textContent ?? '')
}

const THREE_GROUPS: PlanFixture[] = [
  { title: 'Pro monthly', group: 'pro' },
  { title: 'Plain monthly' },
  { title: 'Eco monthly', group: 'eco' },
  { title: 'Plain yearly', unit: 'year' },
]

const THREE_TABS = [
  { group: '', label: { en: 'Everyone' } },
  { group: 'eco', label: { en: 'Saver' } },
  { group: 'pro', label: { en: 'Expert' } },
]

beforeEach(() => {
  localStorage.clear()
  server.plans = []
  server.planRequests = 0
  server.selfRequests = 0
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(async () => {
  cleanup()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  await i18next.changeLanguage('en')
})

describe('purchase page plans without plan tabs', () => {
  it.each([
    ['is not a list', { group: 'pro' }],
    ['is a text', '[{"group":"pro"}]'],
    ['lists a group name instead of a tab', ['pro']],
    ['lists a null', [null]],
    ['has a tab without a group', [{ label: { en: 'Pro' } }]],
    ['has a group that is not a text', [{ group: 1 }]],
    ['names a group twice', [{ group: 'pro' }, { group: 'pro' }]],
    ['has a label that is one text', [{ group: 'pro', label: 'Pro' }]],
    ['has a label text that is a number', [{ group: 'pro', label: { en: 1 } }]],
    ['has a tagline that is a list', [{ group: 'pro', tagline: ['Fast'] }]],
  ])(
    'draws the page as without tabs when the stored value %s',
    async (_, stored) => {
      listPlans(THREE_GROUPS)
      setPlanTabs(stored)
      await renderPage()

      expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
      expect(
        screen.queryByRole('heading', { level: 3 })
      ).not.toBeInTheDocument()
      expect(planTitles()).toEqual([
        'Pro monthly',
        'Plain monthly',
        'Eco monthly',
        'Plain yearly',
      ])
    }
  )

  it('with no tabs saved keeps every card in one grid, in the order of the server, with no tab and no row heading', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs([])
    await renderPage('/billing?plan_tab=pro')

    const grid = screen.getByText('Pro monthly').closest('.grid')
    expect(grid).toHaveClass(...PLAN_GRID)
    expect(planTitles(grid as HTMLElement)).toEqual([
      'Pro monthly',
      'Plain monthly',
      'Eco monthly',
      'Plain yearly',
    ])
    expect(grid?.children).toHaveLength(4)
    expect(grid?.closest('.\\@container')).not.toBeNull()
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 3 })).not.toBeInTheDocument()
    expect(screen.queryByText('General_plans')).not.toBeInTheDocument()
    expect(screen.queryByText('Monthly_plans')).not.toBeInTheDocument()
  })
})

describe('purchase page plan tabs', () => {
  it.each(['ltr', 'rtl'] as const)(
    'lists the tabs in the order they were saved, whatever the order of the plans, in a %s page',
    async (direction) => {
      listPlans(THREE_GROUPS)
      setPlanTabs(THREE_TABS)
      await renderPage('/billing', direction)

      expect(screen.getByRole('tablist')).toBeVisible()
      expect(tabNames()).toEqual(['Everyone', 'Saver', 'Expert'])
      // The list follows the direction of the page: nothing turns it round.
      const list = screen.getByRole('tablist')
      expect(list).not.toHaveAttribute('dir')
      expect(list.className).not.toMatch(/flex-row-reverse|\[direction:/)
    }
  )

  it('moves along the tabs with the arrow key that points to the next tab, right in a left-to-right page and left in a right-to-left one', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    await renderPage('/billing', 'ltr')
    let tabs = screen.getAllByRole('tab')
    tabs[0].focus()
    await userEvent.keyboard('{ArrowRight}')
    expect(tabs[1]).toHaveFocus()
    await userEvent.keyboard('{ArrowLeft}')
    expect(tabs[0]).toHaveFocus()

    cleanup()
    await renderPage('/billing', 'rtl')
    tabs = screen.getAllByRole('tab')
    tabs[0].focus()
    await userEvent.keyboard('{ArrowLeft}')
    expect(tabs[1]).toHaveFocus()
    await userEvent.keyboard('{ArrowRight}')
    expect(tabs[0]).toHaveFocus()
  })

  it('leaves out a tab none of whose plans is listed, and shows no tab for other plans when every plan has its tab', async () => {
    listPlans([
      { title: 'Pro monthly', group: 'pro' },
      { title: 'Plain monthly' },
    ])
    setPlanTabs(THREE_TABS)
    await renderPage()

    expect(tabNames()).toEqual(['Everyone', 'Expert'])
    expect(screen.queryByText('Other_plans')).not.toBeInTheDocument()
  })

  it('puts the plans of a group that no tab names under one last tab for other plans', async () => {
    listPlans([
      { title: 'Partner monthly', group: 'partner' },
      { title: 'Pro monthly', group: 'pro' },
      { title: 'Team monthly', group: 'team' },
    ])
    setPlanTabs([{ group: 'pro', label: { en: 'Expert' } }])
    await renderPage()

    expect(tabNames()).toEqual(['Expert', 'Other_plans'])
    await userEvent.click(screen.getByRole('tab', { name: 'Other_plans' }))
    expect(planTitles()).toEqual(['Partner monthly', 'Team monthly'])
  })

  it('with one tab to show heads the plans with its name and tagline and offers nothing to switch', async () => {
    listPlans([{ title: 'Pro monthly', group: 'pro' }])
    setPlanTabs([
      { group: 'eco', label: { en: 'Saver' } },
      {
        group: 'pro',
        label: { en: 'Expert' },
        tagline: { en: 'For heavy use' },
      },
    ])
    await renderPage()

    expect(screen.queryByRole('tablist')).not.toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
    const name = screen.getByText('Expert')
    const tagline = screen.getByText('For heavy use')
    const card = screen.getByText('Pro monthly')
    expect(name).toBeVisible()
    expect(tagline).toBeVisible()
    expect(
      name.compareDocumentPosition(tagline) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    expect(
      tagline.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    expect(rowHeadings()).toEqual(['Monthly_plans'])
  })
})

describe('purchase page plan tab name and tagline', () => {
  const NAMED = { fr: 'Partenaire', en: 'Partner' }

  it.each([
    [
      'its label in the language of the viewer',
      { fr: 'Experts', en: 'Experts (en)' },
      NAMED,
      'Experts',
    ],
    [
      'its English label when it has none in that language',
      { en: 'Experts (en)', ja: 'x' },
      NAMED,
      'Experts (en)',
    ],
    [
      'the name the plan card gives the group when it has no label',
      undefined,
      NAMED,
      'Partenaire',
    ],
    [
      'the English name of the group when the group has none in that language',
      { fr: ' ' },
      { en: 'Partner' },
      'Partner',
    ],
    [
      'the key of the group when nothing names it',
      undefined,
      undefined,
      'partner',
    ],
  ])('names a tab by %s', async (_, label, groupLabels, expected) => {
    await i18next.changeLanguage('fr')
    listPlans([
      { title: 'Partner monthly', group: 'partner', labels: groupLabels },
      { title: 'Plain monthly' },
    ])
    setPlanTabs([{ group: 'partner', label }, { group: '' }])
    await renderPage()

    expect(tabNames()[0]).toBe(expected)
  })

  it('names the tab of the plans that change no group by its own text when it has no label, and by its label when it has one', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs([{ group: '' }, { group: 'pro' }])
    await renderPage()
    expect(tabNames()).toEqual(['General_plans', 'pro', 'Other_plans'])

    cleanup()
    setPlanTabs([{ group: '', label: { en: 'Everyone' } }, { group: 'pro' }])
    await renderPage()
    expect(tabNames()[0]).toBe('Everyone')
  })

  it.each([
    [
      'in the language of the viewer',
      { fr: 'Pour un usage intensif', en: 'For heavy use' },
      'Pour un usage intensif',
    ],
    [
      'in English when it has none in that language',
      { en: 'For heavy use', ja: 'x' },
      'For heavy use',
    ],
  ])(
    'shows the tagline of a tab %s, inside the tab, under its name',
    async (_, tagline, expected) => {
      await i18next.changeLanguage('fr')
      listPlans(THREE_GROUPS)
      setPlanTabs([
        { group: 'pro', label: { en: 'Expert' }, tagline },
        { group: '' },
      ])
      await renderPage()

      const tab = screen.getByRole('tab', { name: 'Expert' })
      expect(tab).toHaveAccessibleDescription(expected)
      const line = within(tab).getByText(expected)
      expect(line).toBeVisible()
      expect(
        within(tab).getByText('Expert').compareDocumentPosition(line) &
          Node.DOCUMENT_POSITION_FOLLOWING
      ).toBeTruthy()
      expect(tab).not.toHaveAttribute('title')
    }
  )

  it('draws no line under the name of a tab whose tagline is in neither language', async () => {
    await i18next.changeLanguage('fr')
    listPlans(THREE_GROUPS)
    setPlanTabs([
      { group: 'pro', label: { en: 'Expert' }, tagline: { ja: 'x', en: ' ' } },
      {
        group: '',
        label: { en: 'Everyone' },
        tagline: { en: 'For everyday use' },
      },
    ])
    await renderPage()

    const tab = screen.getByRole('tab', { name: 'Expert' })
    expect(tab).not.toHaveAccessibleDescription()
    expect(tab.children).toHaveLength(1)
    expect(tab).toHaveTextContent(/^Expert$/)
    expect(screen.getByRole('tab', { name: 'Everyone' }).children).toHaveLength(
      2
    )
  })
})

describe('purchase page plan tab in the address', () => {
  it('opens on the first tab that is shown', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    const router = await renderPage()

    expect(screen.getByRole('tab', { name: 'Everyone' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(planTitles()).toEqual(['Plain monthly', 'Plain yearly'])
    expect(router.state.location.search).not.toHaveProperty('plan_tab')
  })

  it.each([
    ['a named group', '/billing?plan_tab=pro', 'Expert', ['Pro monthly']],
    [
      'the plans that change no group',
      '/billing?plan_tab=_general',
      'Everyone',
      ['Plain monthly', 'Plain yearly'],
    ],
    [
      'the other plans',
      '/billing?plan_tab=_other',
      'Other_plans',
      ['Eco monthly'],
    ],
  ])(
    'opens on the tab of %s that the address names',
    async (_, address, name, titles) => {
      listPlans(THREE_GROUPS)
      setPlanTabs([
        { group: 'pro', label: { en: 'Expert' } },
        { group: '', label: { en: 'Everyone' } },
      ])
      await renderPage(address)

      expect(screen.getByRole('tab', { name })).toHaveAttribute(
        'aria-selected',
        'true'
      )
      expect(planTitles()).toEqual(titles)
    }
  )

  it.each([
    ['a group no tab is shown for', '/billing?plan_tab=team'],
    ['a tab without a listed plan', '/billing?plan_tab=empty'],
    ['a number', '/billing?plan_tab=7'],
  ])('opens on the first tab when the address names %s', async (_, address) => {
    listPlans(THREE_GROUPS)
    setPlanTabs([...THREE_TABS, { group: 'empty' }])
    await renderPage(address)

    expect(screen.getByRole('tab', { name: 'Everyone' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(planTitles()).toEqual(['Plain monthly', 'Plain yearly'])
  })

  it('opens a tab of a group whose key reads as a number', async () => {
    listPlans([
      { title: 'Plain monthly' },
      { title: 'Seven monthly', group: '7' },
    ])
    setPlanTabs([{ group: '' }, { group: '7' }])
    await renderPage('/billing?plan_tab=7')

    expect(planTitles()).toEqual(['Seven monthly'])
  })

  it('writes the tab that is opened to the address, keeps the rest of the address, and asks the server for nothing again', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    const router = await renderPage('/billing?show_history=false')
    expect(server.planRequests).toBe(1)
    expect(server.selfRequests).toBe(1)

    await userEvent.click(screen.getByRole('tab', { name: 'Expert' }))

    await waitFor(() =>
      expect(router.state.location.search).toEqual({
        show_history: false,
        plan_tab: 'pro',
      })
    )
    expect(router.state.location.pathname).toBe('/billing')
    expect(screen.getByRole('tab', { name: 'Expert' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(planTitles()).toEqual(['Pro monthly'])

    await userEvent.click(screen.getByRole('tab', { name: 'Everyone' }))
    await waitFor(() =>
      expect(router.state.location.search).toMatchObject({
        plan_tab: '_general',
      })
    )
    expect(planTitles()).toEqual(['Plain monthly', 'Plain yearly'])
    expect(server.planRequests).toBe(1)
    expect(server.selfRequests).toBe(1)
  })
})

describe('purchase page plan rows by period', () => {
  it('lays the plans of a tab out in one row for each period, the shortest first, and heads each row', async () => {
    listPlans([
      { title: 'Year', group: 'pro', unit: 'year' },
      { title: 'Quarter', group: 'pro', unit: 'month', value: 3 },
      { title: 'Month B', group: 'pro' },
      { title: 'Day', group: 'pro', unit: 'day' },
      { title: 'Hour', group: 'pro', unit: 'hour' },
      { title: 'Month A', group: 'pro' },
      { title: 'Two days', group: 'pro', unit: 'custom', seconds: 172800 },
    ])
    setPlanTabs([{ group: 'pro' }])
    await renderPage()

    expect(rowHeadings()).toEqual([
      'Hourly_plans',
      'Daily_plans',
      '2 days',
      'Monthly_plans',
      '3 months',
      'Yearly_plans',
    ])
    expect(planTitles()).toEqual([
      'Hour',
      'Day',
      'Two days',
      'Month B',
      'Month A',
      'Quarter',
      'Year',
    ])
  })

  it('draws each row as the grid the plans had, named by its heading, and keeps the order of the server inside it', async () => {
    listPlans([
      { title: 'Month B', group: 'pro' },
      { title: 'Year', group: 'pro', unit: 'year' },
      { title: 'Month A', group: 'pro' },
    ])
    setPlanTabs([{ group: 'pro' }, { group: '' }])
    await renderPage()

    const monthly = screen.getByRole('region', { name: 'Monthly_plans' })
    expect(planTitles(monthly)).toEqual(['Month B', 'Month A'])
    const grid = within(monthly).getByText('Month B').closest('.grid')
    expect(grid).toHaveClass(...PLAN_GRID)
    expect(grid?.children).toHaveLength(2)
    expect(monthly).toContainElement(grid as HTMLElement)
    expect(
      planTitles(screen.getByRole('region', { name: 'Yearly_plans' }))
    ).toEqual(['Year'])
  })

  it('still heads the only row of a tab', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    await renderPage('/billing?plan_tab=eco')

    expect(rowHeadings()).toEqual(['Monthly_plans'])
  })

  it('puts a plan whose period has no length after every other, under the duration text of its card', async () => {
    listPlans([
      { title: 'Open', group: 'pro', unit: 'open', value: 0 },
      { title: 'Year', group: 'pro', unit: 'year' },
      { title: 'Open too', group: 'pro', unit: 'open', value: 5 },
    ])
    setPlanTabs([{ group: 'pro' }])
    await renderPage()

    expect(rowHeadings()).toEqual(['Yearly_plans', '1 open'])
    expect(planTitles()).toEqual(['Year', 'Open', 'Open too'])
  })

  it('puts the plans with no end date in one last row, headed by the text their card shows for the period', async () => {
    listPlans([
      { title: 'No end B', group: 'pro', unit: 'none' },
      { title: 'Year', group: 'pro', unit: 'year' },
      { title: 'No end A', group: 'pro', unit: 'none', value: 0 },
      { title: 'Month', group: 'pro' },
    ])
    setPlanTabs([{ group: 'pro' }])
    await renderPage()

    expect(rowHeadings()).toEqual([
      'Monthly_plans',
      'Yearly_plans',
      'No time limit',
    ])
    expect(planTitles()).toEqual(['Month', 'Year', 'No end B', 'No end A'])
    expect(
      planTitles(screen.getByRole('region', { name: 'No time limit' }))
    ).toEqual(['No end B', 'No end A'])
  })
})

describe('purchase page plan card inside a tab', () => {
  it('keeps the disabled buy button and the note of a plan the group of the buyer already includes', async () => {
    listPlans([
      { title: 'Pro monthly', group: 'pro' },
      { title: 'Eco monthly', group: 'eco', included: true },
    ])
    setPlanTabs([{ group: 'eco' }, { group: 'pro' }])
    await renderPage()

    const button = screen.getByRole('button', {
      name: 'Subscribe Now',
      description: GROUP_INCLUDED,
    })
    expect(button).toBeDisabled()
    expect(screen.getByText(GROUP_INCLUDED)).toBeVisible()
  })

  it('opens the purchase dialog of the plan whose buy button is pressed', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    await renderPage('/billing?plan_tab=pro')

    await userEvent.click(screen.getByRole('button', { name: 'Subscribe Now' }))

    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('Pro monthly')
    expect(dialog).not.toHaveTextContent('Plain monthly')
  })

  it('marks as recommended the plan the server lists first, in whichever tab it is', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs(THREE_TABS)
    await renderPage()
    expect(screen.queryByText('Recommended')).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('tab', { name: 'Expert' }))
    expect(await screen.findByText('Recommended')).toBeVisible()
  })
})

describe('purchase page plan tabs in a narrow page', () => {
  // jsdom lays nothing out, so this holds the classes that bound the width:
  // the list fills its card and wraps, a tab may shrink below its text, and
  // the texts break inside the tab.
  it('wraps the tab list inside its card and lets a long name and tagline break, so that the page does not scroll sideways', async () => {
    listPlans(THREE_GROUPS)
    setPlanTabs([
      {
        group: '',
        label: { en: 'Everyone' },
        tagline: { en: 'For everyday use' },
      },
      { group: 'pro', label: { en: 'Expert' } },
    ])
    await renderPage()

    const list = screen.getByRole('tablist')
    expect(list).toHaveClass('flex', 'w-full', 'flex-wrap')
    expect(list).not.toHaveClass('w-fit', 'inline-flex')
    for (const tab of screen.getAllByRole('tab')) {
      expect(tab).toHaveClass('min-w-0', 'whitespace-normal')
      expect(tab).not.toHaveClass('whitespace-nowrap')
      for (const text of tab.children) {
        expect(text).toHaveClass('max-w-full', '[overflow-wrap:anywhere]')
      }
    }
  })

  it('lets the name and tagline that head a single tab break too', async () => {
    listPlans([{ title: 'Pro monthly', group: 'pro' }])
    setPlanTabs([
      {
        group: 'pro',
        label: { en: 'Expert' },
        tagline: { en: 'For heavy use' },
      },
    ])
    await renderPage()

    expect(screen.getByText('Expert')).toHaveClass('[overflow-wrap:anywhere]')
    expect(screen.getByText('For heavy use')).toHaveClass(
      '[overflow-wrap:anywhere]'
    )
  })
})

describe('purchase page plan tab texts', () => {
  it.each([
    ['General_plans', 'General', 'عمومی'],
    ['Other_plans', 'Other', 'سایر'],
    ['Monthly_plans', 'Monthly', 'ماهانه'],
    ['Yearly_plans', 'Yearly', 'سالانه'],
    ['Daily_plans', 'Daily', 'روزانه'],
    ['Hourly_plans', 'Hourly', 'ساعتی'],
  ] as const)(
    'ships %s as "%s" in English and «%s» in Persian',
    (key, english, persian) => {
      expect((en.translation as Record<string, string>)[key]).toBe(english)
      expect((fa.translation as Record<string, string>)[key]).toBe(persian)
    }
  )
})
