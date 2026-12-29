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
import { Info } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'

import type { CurrencyView } from '../hooks/use-currency-view'
import { pricingGroupLabel } from '../lib/group-labels'
import { getDisplayGroup } from '../lib/model-helpers'
import type { PricingModel } from '../types'

/** A quiet line that says what the prices under it are. */
export function PricingNote(props: { text: string }) {
  return (
    <p
      role='note'
      className='text-muted-foreground flex items-start gap-2 px-1 text-xs sm:text-sm'
    >
      <Info className='mt-0.5 size-3.5 shrink-0' aria-hidden='true' />
      <span className='min-w-0'>{props.text}</span>
    </p>
  )
}

/**
 * The line about prices in the site's custom currency, in that view only. Its
 * text is the interface text `Pricing_currency_note`, which ships empty, so
 * the line shows only on a site whose text overrides word it.
 */
export function CustomCurrencyNote(props: { view?: CurrencyView | null }) {
  const { t } = useTranslation()
  if (props.view?.value !== 'CUSTOM') return null
  const text = t('Pricing_currency_note', { defaultValue: '' }).trim()
  return text ? <PricingNote text={text} /> : null
}

/**
 * Names the group whose prices head a model, where that is not the group the
 * note above the list speaks of. Nothing without such a note.
 */
export function PriceGroupTag(props: {
  model: PricingModel
  notedGroup?: string
  selectedGroup?: string
}) {
  const { t, i18n } = useTranslation()
  const group = getDisplayGroup(props.model, props.selectedGroup)
  if (!props.notedGroup || !group || group === props.notedGroup) return null
  const text = t('Price for {{group}}', {
    group:
      pricingGroupLabel(group, props.model.group_labels, i18n.language) ??
      group,
  })
  return (
    <Badge variant='outline' className='max-w-full min-w-0 shrink' title={text}>
      <span className='truncate'>{text}</span>
    </Badge>
  )
}
