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
import { cleanup, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import {
  DEFAULT_PAYMENT_DISPLAY_CONFIG,
  useSystemConfigStore,
  type PaymentDisplayConfig,
} from '@/stores/system-config-store'

import { Wallet } from '../index'

const PLAN = {
  plan: {
    id: 1,
    title: 'Monthly',
    price_amount: 50,
    duration_unit: 'month',
    duration_value: 1,
    enabled: true,
  },
}

function renderPage(plans: unknown[]): void {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/info') {
      return {
        data: {
          success: true,
          data: {
            enable_online_topup: true,
            pay_methods: [{ name: 'Example Pay', type: 'example' }],
            min_topup: 10,
            amount_options: [10, 20],
            discount: {},
          },
        },
      }
    }
    if (url === '/api/subscription/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url === '/api/subscription/self') {
      return {
        data: {
          success: true,
          data: { billing_preference: 'subscription_first', subscriptions: [] },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: '10' },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(STATUS_QUERY_KEY, { price: 1 })
  render(
    <QueryClientProvider client={client}>
      <Wallet />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  i18next.removeResourceBundle('en', 'translation')
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

function setPayment(payment: Partial<PaymentDisplayConfig>): void {
  useSystemConfigStore.getState().setConfig({
    payment: { ...DEFAULT_PAYMENT_DISPLAY_CONFIG, ...payment },
  })
}

const NOTICE = 'What you buy cannot be paid out or passed on.'

function follows(first: Element, second: Element): boolean {
  return Boolean(
    first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING
  )
}

describe('purchase page notice line', () => {
  it('is not shown on a site that gives it no text', async () => {
    setPayment({ noticeLink: '/user-agreement' })
    renderPage([PLAN])

    await screen.findByText('Subscription Plans')
    expect(screen.queryByRole('note')).not.toBeInTheDocument()
    expect(screen.queryByText('Purchase_notice')).not.toBeInTheDocument()
  })

  it("shows the site's text between the summary and the plans", async () => {
    i18next.addResourceBundle('en', 'translation', { Purchase_notice: NOTICE })
    renderPage([PLAN])

    const plans = await screen.findByText('Subscription Plans')
    const notice = screen.getByRole('note')
    expect(notice).toHaveTextContent(NOTICE)
    expect(notice.querySelector('a')).toBeNull()
    expect(follows(screen.getByText('Current Balance'), notice)).toBe(true)
    expect(follows(notice, plans)).toBe(true)
  })

  it("leads to the site's address when it has one", async () => {
    i18next.addResourceBundle('en', 'translation', { Purchase_notice: NOTICE })
    setPayment({ noticeLink: '/user-agreement' })
    renderPage([])

    await screen.findByText('Add Funds')
    const link = screen.getByRole('link', { name: NOTICE })
    expect(screen.getByRole('note')).toContainElement(link)
    expect(link).toHaveAttribute('href', '/user-agreement')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  })
})

describe('purchase page closing block', () => {
  it('is not shown on a site that has none', async () => {
    renderPage([])

    await screen.findByText('Add Funds')
    expect(
      document.querySelector('[data-slot=purchase-footer]')
    ).not.toBeInTheDocument()
  })

  it("shows the site's HTML after the top-up form, without anything that runs", async () => {
    setPayment({
      footerHtml:
        '<p>Example Ltd, 1 Example Street</p><script>window.ran = true</script><a href="tel:+10000000">Call</a>',
    })
    renderPage([])

    const topUp = await screen.findByText('Add Funds')
    const block = document.querySelector('[data-slot=purchase-footer]')
    expect(block).toHaveTextContent('Example Ltd, 1 Example Street')
    expect(block?.querySelector('script')).toBeNull()
    expect(block?.querySelector('a')).toHaveAttribute('href', 'tel:+10000000')
    expect(follows(topUp, block as Element)).toBe(true)
  })
})
