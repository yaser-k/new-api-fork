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
import { createInstance, type i18n } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import fa from '@/i18n/locales/fa.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import type { UpdateOptionRequest } from '../../types'
import { BotProtectionSection } from '../bot-protection-section'

const defaults = {
  TurnstileCheckEnabled: false,
  TurnstileSiteKey: '',
  TurnstileSecretKey: '',
  AltchaCheckEnabled: false,
  AltchaLoginCheckEnabled: false,
  AltchaLoginFailures: 3,
}

let testI18n: i18n

function Fixture() {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  )

  return (
    <I18nextProvider i18n={testI18n}>
      <QueryClientProvider client={client}>
        <div ref={setContainer} />
        <SettingsPageProvider actionsContainer={container}>
          <BotProtectionSection defaultValues={defaults} />
        </SettingsPageProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

async function renderSettings(language = 'en') {
  await testI18n.changeLanguage(language)
  const route = createRootRoute({ component: Fixture })
  const router = createRouter({
    routeTree: route,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
}

beforeEach(async () => {
  testI18n = createInstance()
  await testI18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} }, zh, fa },
    interpolation: { escapeValue: false },
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

describe('Bot Protection settings saves', () => {
  it('saves both keys before enabling Turnstile in one save', async () => {
    const savedOptions: Record<string, string | number | boolean> = {}
    const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
      const request = body as UpdateOptionRequest
      savedOptions[request.key] = request.value
      return { data: { success: true, message: '' } } as never
    })
    const user = userEvent.setup()
    await renderSettings()
    await user.type(
      screen.getByRole('textbox', { name: 'Site Key' }),
      'site-key'
    )
    await user.type(screen.getByLabelText('Secret Key'), 'secret-key')
    await user.click(screen.getByRole('switch', { name: 'Enable Turnstile' }))
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(put).toHaveBeenCalledTimes(3))
    expect(
      put.mock.calls.map(([, body]) => (body as UpdateOptionRequest).key)
    ).toEqual([
      'TurnstileSiteKey',
      'TurnstileSecretKey',
      'TurnstileCheckEnabled',
    ])
    expect(savedOptions).toEqual({
      TurnstileSiteKey: 'site-key',
      TurnstileSecretKey: 'secret-key',
      TurnstileCheckEnabled: true,
    })
  })

  it('saves the two ALTCHA checks and the number of failed attempts', async () => {
    const put = vi.spyOn(api, 'put')
    const user = userEvent.setup()
    await renderSettings()
    await user.click(
      screen.getByRole('switch', {
        name: 'Check sign-up and code requests with ALTCHA',
      })
    )
    await user.click(
      screen.getByRole('switch', {
        name: 'Check sign-in with ALTCHA after failed attempts',
      })
    )
    const failures = screen.getByRole('spinbutton', {
      name: 'Failed attempts before the sign-in check',
    })
    await user.tripleClick(failures)
    await user.keyboard('5')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(put).toHaveBeenCalledTimes(3))
    expect(put.mock.calls.map(([, body]) => body)).toEqual([
      { key: 'AltchaCheckEnabled', value: true },
      { key: 'AltchaLoginCheckEnabled', value: true },
      { key: 'AltchaLoginFailures', value: 5 },
    ])
  })

  it.each(['101', '2.5'])(
    'refuses %s failed attempts under the field and saves nothing',
    async (typed) => {
      const put = vi.spyOn(api, 'put')
      const user = userEvent.setup()
      await renderSettings()
      const failures = screen.getByRole('spinbutton', {
        name: 'Failed attempts before the sign-in check',
      })
      await user.tripleClick(failures)
      await user.keyboard(typed)
      await user.click(screen.getByRole('button', { name: 'Save Changes' }))

      await waitFor(() =>
        expect(failures).toHaveAttribute('aria-invalid', 'true')
      )
      expect(put).not.toHaveBeenCalled()
    }
  )
})

describe('Bot Protection settings texts', () => {
  it.each([
    [
      'en',
      'Check sign-up and code requests with ALTCHA',
      /this server.*no third party.*visitors/i,
    ],
    [
      'fa',
      'بررسی درخواست‌های ثبت‌نام و کد با ALTCHA',
      /همین سرور.*شخص ثالث.*بازدیدکنندگان/,
    ],
  ])(
    'in %s, each ALTCHA field says where the check runs and that nobody sees it',
    async (language, name, says) => {
      await renderSettings(language)

      const fields = [
        screen.getByRole('switch', { name }),
        screen.getAllByRole('switch').at(-1),
        screen.getByRole('spinbutton'),
      ]
      for (const field of fields) {
        expect(field).toHaveAccessibleDescription(says)
      }
    }
  )
})
