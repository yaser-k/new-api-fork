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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { WalletPage } from './wallet-page'

// The site counts balance in quota, 500,000 to one US dollar of balance, and
// charges 1,250 for it. The operator's minimum top-up is 5 US dollars of it.
const QUOTA_PER_UNIT = 500_000
const PRICE = 1_250

let amountOptions: number[] = []
let holdAmountRequests = false
let heldAmountRequests: Array<() => void> = []

function releaseAmountRequests(): void {
  holdAmountRequests = false
  for (const release of heldAmountRequests) release()
  heldAmountRequests = []
}

function resetStores(): void {
  localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

function renderWallet(): void {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  queryClient.setQueryData(STATUS_QUERY_KEY, { price: PRICE })
  render(
    <QueryClientProvider client={queryClient}>
      <WalletPage />
    </QueryClientProvider>
  )
}

function paymentRequests(): unknown[] {
  return vi
    .mocked(api.post)
    .mock.calls.filter(([url]) => url === '/api/user/pay')
}

beforeEach(() => {
  resetStores()
  amountOptions = []
  holdAmountRequests = false
  heldAmountRequests = []
  useSystemConfigStore.getState().setConfig({
    siteCurrency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: QUOTA_PER_UNIT,
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/user/topup/info') {
      return {
        data: {
          success: true,
          data: {
            enable_online_topup: true,
            pay_methods: [{ name: 'Example Pay', type: 'example' }],
            min_topup: 5,
            amount_options: amountOptions,
            discount: {},
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url: string, body) => {
    if (url === '/api/user/pay') {
      return { data: { message: 'error', data: 'not sent in this test' } }
    }
    if (url !== '/api/user/amount') throw new Error(`Unexpected POST ${url}`)
    if (holdAmountRequests) {
      await new Promise<void>((resolve) => {
        heldAmountRequests.push(resolve)
      })
    }
    const amount = (body as { amount: number }).amount
    return {
      data: { success: true, data: String((amount / QUOTA_PER_UNIT) * PRICE) },
    }
  })
})

afterEach(async () => {
  releaseAmountRequests()
  vi.restoreAllMocks()
  resetStores()
  await i18next.changeLanguage('en')
})

describe('wallet top-up on a site that counts balance in quota', () => {
  test('opens on the minimum top-up counted in quota, ready to pay', async () => {
    renderWallet()

    const amount = await screen.findByLabelText('Custom Amount')
    await waitFor(() => expect(amount).toHaveValue(2_500_000))
    expect(amount).toHaveAttribute('min', '2500000')
    expect(amount).toHaveAttribute('step', '500000')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Example Pay/ })).toBeEnabled()
    expect(api.post).toHaveBeenCalledWith(
      '/api/user/amount',
      { amount: 2_500_000 },
      expect.anything()
    )
  })

  test('offers default packs that are multiples of the minimum in quota', async () => {
    renderWallet()

    expect(
      await screen.findByRole('button', { name: /^2,500,000/ })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: /^12,500,000/ })).toBeVisible()
  })

  test('an amount moved off the step while the payment is prepared cannot be confirmed', async () => {
    amountOptions = [2_500_000]
    renderWallet()
    const amount = await screen.findByLabelText('Custom Amount')
    await waitFor(() => expect(amount).toHaveValue(2_500_000))

    holdAmountRequests = true
    await userEvent.click(screen.getByRole('button', { name: /Example Pay/ }))
    fireEvent.change(amount, { target: { value: '2700000' } })
    releaseAmountRequests()

    const confirm = await screen.findByRole('button', {
      name: 'Confirm Payment',
    })
    expect(confirm).toBeDisabled()
    expect(
      screen.getAllByText('Amount must be a multiple of 500,000').length
    ).toBeGreaterThan(0)
    await userEvent.click(confirm, { pointerEventsCheck: 0 })
    expect(paymentRequests()).toEqual([])
  })

  test('an amount on the step is confirmed and sent', async () => {
    amountOptions = [2_500_000]
    renderWallet()
    const amount = await screen.findByLabelText('Custom Amount')
    await waitFor(() => expect(amount).toHaveValue(2_500_000))

    await userEvent.click(screen.getByRole('button', { name: /Example Pay/ }))
    await userEvent.click(
      await screen.findByRole('button', { name: 'Confirm Payment' })
    )

    await waitFor(() =>
      expect(paymentRequests()).toEqual([
        [
          '/api/user/pay',
          { amount: 2_500_000, payment_method: 'example' },
          expect.anything(),
        ],
      ])
    )
  })
})

describe('the unit word beside the number of a pack', () => {
  const FSI = '⁨'
  const PDI = '⁩'

  function setPackUnit(text: string | undefined): void {
    i18next.removeResourceBundle('en', 'translation')
    i18next.addResourceBundle(
      'en',
      'translation',
      text === undefined ? {} : { Pack_unit: text }
    )
  }

  afterEach(() => setPackUnit(undefined))

  test('on a site that counts quota, follows the number when the site names it', async () => {
    setPackUnit('credits')
    amountOptions = [2_500_000, 50_000_000]
    renderWallet()

    const button = await screen.findByRole('button', { name: /^2,500,000/ })
    expect(button.querySelector('[data-slot=pack-amount]')).toHaveTextContent(
      '2,500,000 credits'
    )
    expect(
      screen.getByRole('button', { name: /^50,000,000 credits/ })
    ).toBeVisible()
  })

  test('is isolated from the number in a right-to-left script', async () => {
    setPackUnit('واحد')
    amountOptions = [2_500_000]
    renderWallet()

    const button = await screen.findByRole('button', { name: /^2,500,000/ })
    expect(button.querySelector('[data-slot=pack-amount]')).toHaveTextContent(
      `2,500,000 ${FSI}واحد${PDI}`
    )
  })

  test('is not shown while the site gives it no text', async () => {
    amountOptions = [2_500_000]
    renderWallet()

    const button = await screen.findByRole('button', { name: /^2,500,000/ })
    expect(button.querySelector('[data-slot=pack-amount]')?.textContent).toBe(
      '2,500,000'
    )
  })

  test('is not shown on a site that counts balance in money', async () => {
    setPackUnit('credits')
    useSystemConfigStore.getState().setConfig({
      siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
      currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
    })
    amountOptions = [10]
    renderWallet()

    expect((await screen.findAllByText(/^Pay /)).length).toBeGreaterThan(0)
    expect(document.querySelector('[data-slot=pack-amount]')).not.toBeNull()
    expect(document.body).not.toHaveTextContent('credits')
  })
})
