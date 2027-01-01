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
import { describe, expect, it } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'

import { localizeDigits, readPhoneCodeDigits } from '../phone-code'

describe('readPhoneCodeDigits', () => {
  it.each([
    ['ASCII digits', '048213', '048213'],
    ['Persian digits', '۰۴۸۲۱۳', '048213'],
    ['Arabic-Indic digits', '٠٤٨٢١٣', '048213'],
    ['Devanagari digits', '०४८२१३', '048213'],
    ['fullwidth digits', '０４８２１３', '048213'],
    ['mathematical bold digits', '𝟎𝟒𝟖𝟐𝟏𝟑', '048213'],
    ['mixed scripts', '۰4٨२１𝟑', '048213'],
  ])('reads %s as ASCII digits', (_name, written, expected) => {
    expect(readPhoneCodeDigits(written)).toBe(expected)
  })

  it('drops spaces, hyphens and direction marks a pasted code carries', () => {
    expect(readPhoneCodeDigits(' 048-213‏⁦ ')).toBe('048213')
  })

  it('keeps any other character, so the server refuses the code', () => {
    expect(readPhoneCodeDigits('04821x')).toBe('04821x')
  })

  it('reads an empty field as no code', () => {
    expect(readPhoneCodeDigits('')).toBe('')
  })
})

describe('localizeDigits', () => {
  it.each([
    ['zhCN', '05'],
    ['zhTW', '05'],
    ['en', '05'],
    ['fr', '05'],
    ['ru', '05'],
    ['ja', '05'],
    ['vi', '05'],
    ['fa', '۰۵'],
    ['not a language', '05'],
  ])(
    'writes the last digits in the %s interface as %s, leading zero kept',
    (language, expected) => {
      expect(localizeDigits('05', toIntlLocale(language))).toBe(expected)
    }
  )
})
