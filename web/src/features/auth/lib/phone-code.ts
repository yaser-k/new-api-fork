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

import { normalizeInterfaceLanguage } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

const DECIMAL_DIGIT = /^\p{Nd}$/u
// Spaces, hyphens and direction marks a code may be written or pasted with.
const CODE_SEPARATOR = /^[\s\p{Pd}؜‎‏‪-‮⁦-⁩]$/u

/**
 * The value of a Unicode decimal digit. Unicode lays out every decimal digit
 * set as ten consecutive code points from zero to nine, so the value is the
 * digit's distance from the start of its run of digits, modulo ten.
 */
function decimalDigitValue(codePoint: number): number {
  let start = codePoint
  while (start > 0 && DECIMAL_DIGIT.test(String.fromCodePoint(start - 1))) {
    start--
  }
  return (codePoint - start) % 10
}

/**
 * The code as the server reads it: digits of any decimal script become ASCII
 * digits, spaces, hyphens and direction marks are dropped, and any other
 * character stays so the server refuses the code.
 */
export function readPhoneCodeDigits(value: string): string {
  let code = ''
  for (const char of value) {
    const codePoint = char.codePointAt(0) ?? 0
    if (DECIMAL_DIGIT.test(char)) {
      code += String(decimalDigitValue(codePoint))
    } else if (!CODE_SEPARATOR.test(char)) {
      code += char
    }
  }
  return code
}

/** The interface language a phone code message is written in. */
export function phoneCodeLanguage(): string {
  return normalizeInterfaceLanguage(
    i18next.resolvedLanguage || i18next.language
  )
}

/**
 * Writes the ASCII digits of value in the digits of an Intl locale (Persian
 * digits for Persian), one by one, so leading zeros stay. Without a locale
 * the runtime's default is used.
 */
export function localizeDigits(value: string, locale?: string): string {
  return value.replaceAll(/[0-9]/g, (digit) =>
    formatNumber(Number(digit), locale)
  )
}
