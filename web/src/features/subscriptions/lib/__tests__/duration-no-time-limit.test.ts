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
import { createInstance } from 'i18next'
import { describe, expect, it } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'
import en from '@/i18n/locales/en.json'
import fa from '@/i18n/locales/fa.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import vi from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'

import { getDurationUnitOptions } from '../../constants'
import { formatDuration, hasNoEndDate } from '../format'

async function translator(language: string) {
  const i18n = createInstance()
  await i18n.init({
    lng: language,
    fallbackLng: 'en',
    resources: { en, fa, fr, ja, ru, vi, zh, 'zh-TW': zhTW },
    nsSeparator: false,
    interpolation: { escapeValue: false },
  })
  return i18n.t
}

describe('duration of a plan with no time limit', () => {
  it.each([
    { language: 'en', text: 'No time limit' },
    { language: 'fa', text: 'بدون محدودیت زمانی' },
  ])('in $language, reads "$text"', async ({ language, text }) => {
    const t = await translator(language)

    // A stored duration value is not part of what is shown.
    expect(
      formatDuration(
        { duration_unit: 'none', duration_value: 99 },
        t,
        toIntlLocale(language)
      )
    ).toBe(text)
  })

  it.each(['zh', 'zh-TW', 'fr', 'ja', 'ru', 'vi'])(
    'in %s, has a text of its own that is not the English one',
    async (language) => {
      const t = await translator(language)

      const text = formatDuration({ duration_unit: 'none' }, t)
      expect(text).not.toBe('No time limit')
      expect(text).not.toMatch(/\d/)
    }
  )

  it.each([
    { language: 'en', text: 'No time limit' },
    { language: 'fa', text: 'بدون محدودیت زمانی' },
  ])(
    'in $language, is offered among the duration units of the plan form',
    async ({ language, text }) => {
      const t = await translator(language)

      expect(getDurationUnitOptions(t)).toContainEqual({
        value: 'none',
        label: text,
      })
    }
  )

  it('still writes a monthly plan as a count of months', async () => {
    const t = await translator('en')

    expect(
      formatDuration({ duration_unit: 'month', duration_value: 3 }, t, 'en')
    ).toBe('3 months')
  })
})

describe('subscription with no end date', () => {
  it('is the one whose end time is 0 or absent', () => {
    expect(hasNoEndDate({ end_time: 0 })).toBe(true)
    expect(hasNoEndDate({})).toBe(true)
  })

  it('is not one that has an end time', () => {
    expect(hasNoEndDate({ end_time: 1_800_000_000 })).toBe(false)
  })
})
