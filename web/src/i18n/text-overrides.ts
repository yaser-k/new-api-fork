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
import i18n from 'i18next'

import { toShippedLanguage } from './interface-language-policy'

const NAMESPACE = 'translation'

/** Interface language code to (source text to the text shown instead). */
export type TextOverrides = Record<string, Record<string, string>>

/**
 * The operator's replacement texts from `/api/status`
 * (`interface_setting.text_overrides` on the backend), for the languages the
 * interface ships. Anything that is not a text is dropped.
 */
export function readTextOverrides(
  status: Record<string, unknown> | null | undefined
): TextOverrides {
  const raw = status?.interface_text_overrides
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
  const overrides: TextOverrides = {}
  for (const [language, texts] of Object.entries(raw)) {
    const code = toShippedLanguage(language)
    if (!code || !texts || typeof texts !== 'object' || Array.isArray(texts)) {
      continue
    }
    for (const [source, text] of Object.entries(texts)) {
      if (typeof text !== 'string') continue
      overrides[code] = { ...overrides[code], [source]: text }
    }
  }
  return overrides
}

// The shipped text of every replaced source text, per language (undefined when
// the language ships none), so an override taken away gives it back.
const shippedTexts: Record<string, Record<string, string | undefined>> = {}

/**
 * Replace interface texts with the operator's from a status payload. Called
 * with the cached status at start-up and with every fresh `/api/status`; an
 * override that is no longer in the setting gives the shipped text back.
 * Without the setting it changes nothing.
 */
export function applyTextOverrides(
  status: Record<string, unknown> | null | undefined
): void {
  if (!status) return
  const overrides = readTextOverrides(status)
  let changed = false

  for (const [language, replaced] of Object.entries(shippedTexts)) {
    const bundle = i18n.getResourceBundle(language, NAMESPACE) as
      | Record<string, string>
      | undefined
    for (const [source, shipped] of Object.entries(replaced)) {
      if (overrides[language]?.[source] !== undefined) continue
      if (bundle && shipped === undefined) delete bundle[source]
      if (bundle && shipped !== undefined) bundle[source] = shipped
      delete replaced[source]
      changed = true
    }
  }

  for (const [language, texts] of Object.entries(overrides)) {
    const bundle = i18n.getResourceBundle(language, NAMESPACE) as
      | Record<string, string>
      | undefined
    const replaced = (shippedTexts[language] ??= {})
    const next: Record<string, string> = {}
    for (const [source, text] of Object.entries(texts)) {
      if (!(source in replaced)) replaced[source] = bundle?.[source]
      if (bundle?.[source] !== text) next[source] = text
    }
    if (Object.keys(next).length === 0) continue
    // Source texts are flat keys; a deep merge would split them at full stops.
    i18n.addResourceBundle(language, NAMESPACE, next, false, true)
    changed = true
  }

  // Texts already on the page are drawn again, as after a language change.
  if (changed) i18n.emit('languageChanged', i18n.language)
}
