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
import { QueryClient } from '@tanstack/react-query'
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { useTranslation } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, test } from 'vitest'

import { api } from '@/lib/api'
import { statusQueryOptions } from '@/lib/status-query'

import { applyTextOverrides } from '../text-overrides'

function Label() {
  const { t } = useTranslation()
  return <p>{t('Balance')}</p>
}

beforeEach(async () => {
  i18next.addResourceBundle('fr', 'translation', {
    Balance: 'Solde',
    'Saved. Reload to apply.': 'Enregistré. Rechargez.',
  })
  await i18next.changeLanguage('fr')
})

afterEach(async () => {
  applyTextOverrides({ interface_text_overrides: {} })
  i18next.removeResourceBundle('fr', 'translation')
  await i18next.changeLanguage('en')
})

describe('applyTextOverrides', () => {
  test('a text with an override is replaced in its language only', () => {
    applyTextOverrides({ interface_text_overrides: { fr: { Balance: 'B2' } } })

    expect(i18next.getFixedT('fr')('Balance')).toBe('B2')
    expect(i18next.getFixedT('en')('Balance')).toBe('Balance')
  })

  test('a text without an override keeps its shipped translation', () => {
    applyTextOverrides({ interface_text_overrides: { fr: { Balance: 'B2' } } })

    expect(i18next.getFixedT('fr')('Saved. Reload to apply.')).toBe(
      'Enregistré. Rechargez.'
    )
  })

  test('a source text with full stops is replaced as one key', () => {
    applyTextOverrides({
      interface_text_overrides: { fr: { 'Saved. Reload to apply.': 'S2' } },
    })

    expect(i18next.getFixedT('fr')('Saved. Reload to apply.')).toBe('S2')
  })

  test('a text the language does not ship can be given one', () => {
    applyTextOverrides({
      interface_text_overrides: { fr: { 'Not shipped': 'N2' } },
    })
    expect(i18next.getFixedT('fr')('Not shipped')).toBe('N2')

    applyTextOverrides({ interface_text_overrides: {} })
    expect(i18next.getFixedT('fr')('Not shipped')).toBe('Not shipped')
  })

  test('an override taken away gives the shipped translation back', () => {
    applyTextOverrides({ interface_text_overrides: { fr: { Balance: 'B2' } } })
    applyTextOverrides({ interface_text_overrides: { fr: { Balance: 'B3' } } })
    expect(i18next.getFixedT('fr')('Balance')).toBe('B3')

    applyTextOverrides({ interface_text_overrides: {} })

    expect(i18next.getFixedT('fr')('Balance')).toBe('Solde')
  })

  test('a status without the setting, or with a malformed one, changes nothing', () => {
    applyTextOverrides({})
    applyTextOverrides(null)
    applyTextOverrides({ interface_text_overrides: ['Balance'] })
    applyTextOverrides({
      interface_text_overrides: { fr: 'B2', en: { Balance: 7 } },
    })

    expect(i18next.getFixedT('fr')('Balance')).toBe('Solde')
    expect(i18next.getFixedT('en')('Balance')).toBe('Balance')
  })

  test('a status that arrives after the page is drawn updates the text on it', () => {
    render(<Label />)
    expect(screen.getByText('Solde')).toBeInTheDocument()

    act(() => {
      applyTextOverrides({
        interface_text_overrides: { fr: { Balance: 'B2' } },
      })
    })

    expect(screen.getByText('B2')).toBeInTheDocument()
  })

  test('a fresh /api/status applies the overrides it carries', async () => {
    const client = api as unknown as {
      get: (url: string) => Promise<{ data: unknown }>
    }
    const originalGet = client.get
    client.get = async () => ({
      data: {
        success: true,
        data: { interface_text_overrides: { fr: { Balance: 'B2' } } },
      },
    })
    try {
      await new QueryClient().fetchQuery(statusQueryOptions)
    } finally {
      client.get = originalGet
      window.localStorage.clear()
    }

    expect(i18next.getFixedT('fr')('Balance')).toBe('B2')
  })
})
