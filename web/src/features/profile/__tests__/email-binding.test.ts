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
import i18next from 'i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  bindEmail,
  resendEmailBinding,
  sendEmailVerification,
  startEmailBinding,
} from '../api'

afterEach(async () => {
  vi.restoreAllMocks()
  await i18next.changeLanguage('en')
})

it.each(['fa', 'zhCN'])(
  'with the %s interface, the email code and email binding requests send that language',
  async (language) => {
    await i18next.changeLanguage(language)
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true } })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: {} } })
    const signal = new AbortController().signal

    await sendEmailVerification('new@example.com', 'turnstile-token')
    await startEmailBinding('new@example.com', 'email-proof', signal)
    await resendEmailBinding('email-flow', signal)
    await bindEmail('email-flow', '123456', '654321', signal)

    expect(get).toHaveBeenCalledExactlyOnceWith(
      `/api/verification?email=new%40example.com&turnstile=turnstile-token&language=${language}`
    )
    expect(post.mock.calls.map(([url, body]) => [url, body])).toEqual([
      ['/api/oauth/email/bind/start', { email: 'new@example.com', language }],
      ['/api/oauth/email/bind/resend', { flow_token: 'email-flow', language }],
      [
        '/api/oauth/email/bind',
        {
          flow_token: 'email-flow',
          new_code: '123456',
          old_code: '654321',
          language,
        },
      ],
    ])
  }
)
