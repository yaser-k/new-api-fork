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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import {
  saveDisplayCurrency,
  useQuotaViewOptions,
} from '@/hooks/use-display-currency'
import { handleServerError } from '@/lib/handle-server-error'
import {
  parseDisplayCurrency,
  useDisplayCurrencyStore,
} from '@/stores/display-currency-store'

/**
 * The switch between units and US dollars for the figures of the whole
 * console, kept in the account. Nothing where the operator does not offer it.
 */
export function QuotaViewSwitch() {
  const { t } = useTranslation()
  const options = useQuotaViewOptions()
  const [saving, setSaving] = useState(false)
  if (!options) return null

  const handleChange = async (next: unknown) => {
    const view = parseDisplayCurrency(next)
    if (!view || view === options.value || saving) return
    setSaving(true)
    try {
      await saveDisplayCurrency(view)
    } catch (error) {
      // The account still holds the previous choice.
      useDisplayCurrencyStore.getState().setDisplayCurrency(options.value)
      handleServerError(error, t('Failed to update settings'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <ToggleGroup
      value={[options.value]}
      onValueChange={(values) => handleChange(values[0])}
      variant='outline'
      size='sm'
      aria-label={t('Currency')}
    >
      <ToggleGroupItem value='site'>{t('units')}</ToggleGroupItem>
      <ToggleGroupItem value='USD'>{t('USD')}</ToggleGroupItem>
    </ToggleGroup>
  )
}
