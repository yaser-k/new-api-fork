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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatQuota } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'
import { useDisplayCurrencyStore } from '@/stores/display-currency-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
  type CurrencyDisplayType,
} from '@/stores/system-config-store'

import { QuotaViewSwitch } from '../quota-view-switch'

function resetStores(): void {
  localStorage.clear()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useDisplayCurrencyStore.setState(
    useDisplayCurrencyStore.getInitialState(),
    true
  )
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
}

function showSite(quotaDisplayType: CurrencyDisplayType, quotaUsdView = true) {
  useSystemConfigStore.getState().setConfig({
    siteCurrency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType },
    quotaUsdView,
  })
}

function Console() {
  useSystemConfigStore((state) => state.config.currency)
  return (
    <>
      <QuotaViewSwitch />
      <p>{formatQuota(750_000, 'en')}</p>
    </>
  )
}

function view(name: string): HTMLElement {
  return screen.getByRole('button', { name })
}

beforeEach(() => {
  resetStores()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'viewer', role: 1, setting: '{}' })
})

afterEach(() => {
  vi.restoreAllMocks()
  resetStores()
})

describe('the switch between units and US dollars', () => {
  test.each([
    { type: 'TOKENS' as const, quotaUsdView: false },
    { type: 'USD' as const, quotaUsdView: true },
    { type: 'CNY' as const, quotaUsdView: true },
    { type: 'CUSTOM' as const, quotaUsdView: true },
  ])(
    'is not shown on a $type site with quota_usd_view $quotaUsdView',
    ({ type, quotaUsdView }) => {
      showSite(type, quotaUsdView)

      render(<QuotaViewSwitch />)

      expect(document.body).toHaveTextContent(/^$/)
    }
  )

  test('changes every figure with one click and keeps the choice in the account', async () => {
    showSite('TOKENS')
    let answer: (value: unknown) => void = () => undefined
    const put = vi
      .spyOn(api, 'put')
      .mockReturnValue(new Promise((resolve) => (answer = resolve)))
    render(<Console />)
    expect(screen.getByRole('group', { name: 'Currency' })).toBeVisible()
    expect(view('units')).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('750,000')).toBeVisible()

    await userEvent.click(view('USD'))

    expect(view('USD')).toHaveAttribute('aria-pressed', 'true')
    expect(view('units')).toHaveAttribute('aria-pressed', 'false')
    expect(screen.getByText('$1.5')).toBeVisible()
    expect(put).toHaveBeenCalledWith('/api/user/self', {
      display_currency: 'USD',
    })

    answer({ data: { success: true } })
    await waitFor(() =>
      expect(useAuthStore.getState().auth.user?.setting).toBe(
        '{"display_currency":"USD"}'
      )
    )
    await userEvent.click(view('units'))
    expect(put).toHaveBeenLastCalledWith('/api/user/self', {
      display_currency: 'site',
    })
    expect(screen.getByText('750,000')).toBeVisible()
  })

  test('sends nothing for the view already on screen', async () => {
    showSite('TOKENS')
    const put = vi.spyOn(api, 'put')
    render(<Console />)

    await userEvent.click(view('units'))

    expect(view('units')).toHaveAttribute('aria-pressed', 'true')
    expect(put).not.toHaveBeenCalled()
  })

  test('goes back and says so when the account refuses the choice', async () => {
    showSite('TOKENS')
    vi.spyOn(api, 'put').mockResolvedValue({ data: { success: false } })
    const error = vi.spyOn(toast, 'error')
    render(<Console />)

    await userEvent.click(view('USD'))

    await waitFor(() =>
      expect(view('units')).toHaveAttribute('aria-pressed', 'true')
    )
    expect(screen.getByText('750,000')).toBeVisible()
    expect(error).toHaveBeenCalledTimes(1)
  })
})
