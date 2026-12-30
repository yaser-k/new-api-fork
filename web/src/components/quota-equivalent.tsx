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
import { useTranslation } from 'react-i18next'

import { useQuotaViewOptions } from '@/hooks/use-display-currency'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatQuotaWithCurrency,
  withPaymentCurrencyName,
} from '@/lib/currency'
import { cn } from '@/lib/utils'

/**
 * A quota figure in the view that is not on screen, in small print under it:
 * US dollars beside units, units beside US dollars. Nothing where the operator
 * does not offer both.
 */
export function QuotaEquivalent(props: { quota: number; className?: string }) {
  const { t, i18n } = useTranslation()
  const options = useQuotaViewOptions()
  if (!options) return null

  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const amount =
    options.value === 'USD'
      ? withPaymentCurrencyName(
          formatQuotaWithCurrency(props.quota, {
            locale,
            displayType: 'TOKENS',
          }),
          t('units')
        )
      : formatQuotaWithCurrency(props.quota, { locale, displayType: 'USD' })

  return (
    <div
      className={cn(
        'text-muted-foreground text-[11px] leading-snug sm:text-xs',
        props.className
      )}
    >
      {t('Equal to {{amount}}', { amount })}
    </div>
  )
}
