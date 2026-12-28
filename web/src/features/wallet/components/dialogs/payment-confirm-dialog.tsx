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
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { PaymentTaxLines } from '@/components/payment-tax-lines'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { usePaymentCurrencyName } from '@/hooks/use-payment-currency-name'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatLocalCurrencyAmount,
  isolateCurrencySymbol,
  withPaymentCurrencyName,
} from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_DISCOUNT_RATE } from '../../constants'
import {
  formatCurrency,
  getPaymentIcon,
  getTopupQuotaStep,
  isTopupAmountOnStep,
} from '../../lib'
import type { PaymentMethod } from '../../types'
import { PaymentUsdFigure } from '../payment-usd-figure'

interface PaymentConfirmDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  onConfirm: () => void
  topupAmount: number
  paymentAmount: number
  paymentMethod: PaymentMethod | undefined
  calculating: boolean
  processing: boolean
  discountRate?: number
  usdExchangeRate?: number
  priceRatio?: number
}

export function PaymentConfirmDialog({
  open,
  onOpenChange,
  onConfirm,
  topupAmount,
  paymentAmount,
  paymentMethod,
  calculating,
  processing,
  discountRate = DEFAULT_DISCOUNT_RATE,
  usdExchangeRate = 1,
  priceRatio = 1,
}: PaymentConfirmDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const hasDiscount = discountRate > 0 && discountRate < 1 && paymentAmount > 0
  const originalAmount = hasDiscount ? paymentAmount / discountRate : 0
  const discountAmount = hasDiscount ? originalAmount - paymentAmount : 0
  const paymentCurrencyName = usePaymentCurrencyName()
  const payable = (amount: number) =>
    withPaymentCurrencyName(formatCurrency(amount, locale), paymentCurrencyName)
  // A site that counts balance in quota tops up a count of quota, not money,
  // and credits it by the step: an amount off the step must not be sent.
  const quotaStep = useSystemConfigStore((state) =>
    getTopupQuotaStep(state.config.siteCurrency)
  )
  const toppedUpInQuota = quotaStep !== undefined
  const amountOffStep = !isTopupAmountOnStep(topupAmount, quotaStep)

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent className='max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'>
        <AlertDialogHeader>
          <AlertDialogTitle className='text-xl font-semibold'>
            {t('Confirm Payment')}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t('Review your payment details')}
          </AlertDialogDescription>
        </AlertDialogHeader>

        <div className='space-y-3 py-3 sm:space-y-4 sm:py-4'>
          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('Topup Amount')}
            </span>
            <span className='text-lg font-semibold'>
              {toppedUpInQuota
                ? `${formatNumber(topupAmount, locale)} ${isolateCurrencySymbol(t('units'))}`
                : formatLocalCurrencyAmount(topupAmount * usdExchangeRate, {
                    digitsLarge: 2,
                    digitsSmall: 2,
                    abbreviate: false,
                    locale,
                  })}
            </span>
          </div>

          <div className='flex items-center justify-between'>
            <span className='text-muted-foreground text-sm'>
              {t('You Pay')}
            </span>
            {calculating ? (
              <Skeleton className='h-6 w-24' />
            ) : (
              <div className='flex items-baseline gap-2'>
                <span className='text-2xl font-semibold'>
                  {payable(paymentAmount)}
                  <PaymentUsdFigure
                    amount={paymentAmount}
                    priceRatio={priceRatio}
                  />
                </span>
                {hasDiscount && (
                  <span className='text-muted-foreground text-sm line-through'>
                    {payable(originalAmount)}
                  </span>
                )}
              </div>
            )}
          </div>

          {!calculating && (
            <PaymentTaxLines
              amount={paymentAmount}
              format={payable}
              className='text-sm'
            />
          )}

          {hasDiscount && !calculating && (
            <div className='bg-muted/50 rounded-lg p-3'>
              <div className='flex items-center justify-between text-sm'>
                <span className='text-muted-foreground'>{t('You save')}</span>
                <span className='font-semibold text-green-600'>
                  {payable(discountAmount)}
                </span>
              </div>
            </div>
          )}

          {amountOffStep && quotaStep !== undefined && (
            <p role='alert' className='text-destructive text-sm'>
              {t('Amount must be a multiple of {{step}}', {
                step: formatNumber(quotaStep, locale),
              })}
            </p>
          )}

          <div className='border-t pt-4'>
            <div className='flex items-center justify-between'>
              <span className='text-muted-foreground text-sm'>
                {t('Payment Method')}
              </span>
              <div className='flex items-center gap-2'>
                {getPaymentIcon(
                  paymentMethod?.type,
                  'h-4 w-4',
                  paymentMethod?.icon,
                  paymentMethod?.name
                )}
                <span className='font-medium'>{paymentMethod?.name}</span>
              </div>
            </div>
          </div>
        </div>

        <AlertDialogFooter className='grid grid-cols-2 gap-2 sm:flex'>
          <AlertDialogCancel disabled={processing}>
            {t('Cancel')}
          </AlertDialogCancel>
          <AlertDialogAction
            onClick={onConfirm}
            disabled={processing || amountOffStep}
          >
            {processing && <Loader2 className='me-2 h-4 w-4 animate-spin' />}
            {t('Confirm Payment')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
