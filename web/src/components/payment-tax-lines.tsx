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

import { toIntlLocale } from '@/i18n/languages'
import { appendPercentSign, formatNumber } from '@/lib/format'
import { calculatePaymentTax } from '@/lib/payment-tax'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

interface PaymentTaxLinesProps {
  /** The amount to pay, before the tax */
  amount: number
  /** Writes an amount the way the amount to pay is written beside these lines */
  format: (amount: number) => string
  /** Fraction digits the tax is counted to; a whole number by default */
  fractionDigits?: number
  className?: string
}

/**
 * The tax on an amount to pay and their total, on a site that shows a payment
 * tax; nothing on a site without one. The site only shows the tax: what
 * collects the payment adds it.
 */
export function PaymentTaxLines(props: PaymentTaxLinesProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const percent = useSystemConfigStore(
    (state) => state.config.payment.taxPercent
  )
  const result = calculatePaymentTax(
    props.amount,
    percent,
    props.fractionDigits
  )
  if (!result) return null

  return (
    <div className={cn('space-y-1 text-xs', props.className)}>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-muted-foreground'>
          {t('Tax ({{percent}})', {
            percent: appendPercentSign(formatNumber(percent, locale), locale),
          })}
        </span>
        <span>{props.format(result.tax)}</span>
      </div>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-muted-foreground'>{t('Total with tax')}</span>
        <span className='font-semibold'>{props.format(result.total)}</span>
      </div>
    </div>
  )
}
