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
import { ReceiptText } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StatusBadge } from '@/components/status-badge'
import { buttonVariants } from '@/components/ui/button'
import { getPlanPrice } from '@/features/subscriptions/lib/format'
import { usePaymentCurrencyName } from '@/hooks/use-payment-currency-name'
import { normalizeInterfaceLanguage, toIntlLocale } from '@/i18n/languages'
import {
  formatCurrencyFromUSD,
  getPurchaseDisplayType,
  isolateCurrencySymbol,
  withPaymentCurrencyName,
} from '@/lib/currency'
import {
  appendPercentSign,
  formatGregorianTitle,
  formatNumber,
} from '@/lib/format'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  formatTimestamp,
  getOrderStatusConfig,
  getPaymentMethodName,
  isPaymentReceived,
} from '../lib/billing'
import type { TopupRecord } from '../types'

/**
 * Payment methods that charge in a currency of their own. Every other method
 * is a method of the site's payment gateway, which charges in the site's
 * payment currency.
 */
const OWN_CURRENCY_PAYMENT_METHODS = new Set([
  'stripe',
  'creem',
  'waffo',
  'waffo_pancake',
  'balance',
])

interface OrderFieldProps {
  label: string
  children: ReactNode
}

function OrderField(props: OrderFieldProps) {
  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <dt className='text-muted-foreground text-xs'>{props.label}</dt>
      <dd className='text-sm font-medium break-words'>{props.children}</dd>
    </div>
  )
}

interface OrderCardProps {
  record: TopupRecord
  /** Whether the reader sees whose order it is */
  showUser: boolean
  /** What the reader can do about the order */
  action?: ReactNode
}

/**
 * One order: what it was for, how its payment stands, and what the payment
 * provider has on record about the payment.
 */
export function OrderCard(props: OrderCardProps) {
  const { t, i18n } = useTranslation()
  const language = normalizeInterfaceLanguage(
    i18n.resolvedLanguage || i18n.language
  )
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const paymentConfig = useSystemConfigStore((state) => state.config.payment)
  const paymentCurrencyName = usePaymentCurrencyName()

  const { record } = props
  const { payment } = record
  const status = getOrderStatusConfig(record)
  const received = isPaymentReceived(payment)
  const inPaymentCurrency = (amount: number) =>
    withPaymentCurrencyName(formatNumber(amount, locale), paymentCurrencyName)

  // A plan order adds no quota, and its payment is the plan's price in US
  // dollars: write it as the plan card prices it.
  const isPlanOrder = record.amount === 0
  let item: string
  let price: string
  if (isPlanOrder) {
    item = record.plan_title || t('Subscription')
    const planPrice = getPlanPrice(
      record.money,
      // The price of the day the order was placed, when the row kept it, so a
      // later price change leaves it be.
      record.topup_price
        ? { ...paymentConfig, topupPrice: record.topup_price }
        : paymentConfig,
      paymentCurrencyName,
      locale
    )
    price = planPrice.format(planPrice.amount)
  } else {
    const displayType = getPurchaseDisplayType()
    const quantity = formatCurrencyFromUSD(record.amount, {
      digitsLarge: 2,
      digitsSmall: 2,
      abbreviate: false,
      locale,
      displayType,
    })
    const packUnit =
      displayType === 'TOKENS' ? t('Pack_unit', { defaultValue: '' }) : ''
    item = packUnit
      ? `${quantity} ${isolateCurrencySymbol(packUnit)}`
      : `${t('Amount')}: ${quantity}`
    price = OWN_CURRENCY_PAYMENT_METHODS.has(record.payment_method)
      ? formatNumber(record.money, locale)
      : inPaymentCurrency(record.money)
  }
  if (payment?.price) price = inPaymentCurrency(payment.price)

  // An order completed all the same needs no word about a payment that failed.
  let failure = ''
  if (payment?.state === 'failed' && record.status !== 'success') {
    const general = payment.code
      ? t('The payment was not completed. Bank answer code: {{code}}', {
          code: payment.code,
        })
      : t('The payment was not completed.')
    failure = payment.result?.[language] || general
  }

  // A payment the provider still holds can be gone on with while the order is
  // pending here, the only status an order is completed from, and its money
  // has not reached the provider.
  const continueUrl =
    record.status === 'pending' &&
    !received &&
    (payment?.state === 'unpaid' || payment?.state === 'failed')
      ? payment.continue_url
      : undefined

  return (
    <div className='flex flex-col gap-3 rounded-lg border p-3 sm:gap-4 sm:p-4'>
      <div className='flex items-start justify-between gap-2'>
        <div className='flex min-w-0 flex-1 flex-col gap-1'>
          <h3 className='text-sm font-semibold break-words sm:text-base'>
            <bdi>{item}</bdi>
          </h3>
          <div className='text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
            <span
              title={formatGregorianTitle(record.create_time, locale)}
              className='shrink-0'
            >
              {formatTimestamp(record.create_time, locale)}
            </span>
            <span className='flex min-w-0 items-center gap-1'>
              <code dir='ltr' className='truncate font-mono'>
                {record.trade_no}
              </code>
              <CopyButton
                value={record.trade_no}
                className='size-5'
                iconClassName='size-3'
                aria-label={t('Copy order number')}
              />
            </span>
            {props.showUser && record.user_id != null && (
              <StatusBadge
                label={`${t('User ID')}: ${record.user_id}`}
                variant='neutral'
                size='sm'
                copyText={String(record.user_id)}
              />
            )}
          </div>
        </div>
        <StatusBadge
          label={t(status.label)}
          variant={status.variant}
          showDot
          copyable={false}
        />
      </div>

      {failure && (
        <p className='bg-muted rounded-md px-3 py-2 text-sm'>
          <bdi>{failure}</bdi>
        </p>
      )}

      <dl className='grid grid-cols-2 gap-3 sm:grid-cols-4 sm:gap-4'>
        <OrderField label={t('Payment Method')}>
          <bdi>
            {payment?.provider?.[language] ||
              payment?.provider?.en ||
              getPaymentMethodName(
                record.payment_method,
                t,
                record.payment_method_name
              )}
          </bdi>
        </OrderField>
        <OrderField label={t('Price')}>{price}</OrderField>
        {!!payment?.tax && (
          <OrderField
            label={t('Tax ({{percent}})', {
              percent: appendPercentSign(
                formatNumber(payment.tax_percent ?? 0, locale),
                locale
              ),
            })}
          >
            {inPaymentCurrency(payment.tax)}
          </OrderField>
        )}
        {!!payment?.total && (
          <OrderField label={received ? t('Total paid') : t('Total with tax')}>
            {inPaymentCurrency(payment.total)}
          </OrderField>
        )}
        {received && !!payment?.paid_at && (
          <OrderField label={t('Payment time')}>
            <span title={formatGregorianTitle(payment.paid_at, locale)}>
              {formatTimestamp(payment.paid_at, locale)}
            </span>
          </OrderField>
        )}
        {payment?.reference && (
          <OrderField label={t('Bank reference number')}>
            <span className='flex items-center gap-1'>
              <bdi dir='ltr' className='font-mono break-all'>
                {payment.reference}
              </bdi>
              <CopyButton
                value={payment.reference}
                className='size-5'
                iconClassName='size-3'
                aria-label={t('Copy bank reference number')}
              />
            </span>
          </OrderField>
        )}
        {payment?.card && (
          <OrderField label={t('Card number')}>
            <bdi
              dir='ltr'
              className='font-mono tracking-tight whitespace-nowrap'
            >
              {payment.card}
            </bdi>
          </OrderField>
        )}
      </dl>

      {(continueUrl || payment?.receipt_url || props.action) && (
        <div className='flex flex-wrap justify-end gap-2'>
          {props.action}
          {continueUrl && (
            <a
              href={continueUrl}
              target={paymentConfig.epaySameWindow ? undefined : '_blank'}
              rel={
                paymentConfig.epaySameWindow ? undefined : 'noopener noreferrer'
              }
              className={cn(buttonVariants({ size: 'sm' }))}
            >
              {t('Continue payment')}
            </a>
          )}
          {payment?.receipt_url && (
            <a
              href={payment.receipt_url}
              target='_blank'
              rel='noopener noreferrer'
              className={cn(buttonVariants({ variant: 'outline', size: 'sm' }))}
            >
              <ReceiptText data-icon='inline-start' />
              {t('View receipt')}
            </a>
          )}
        </div>
      )}
    </div>
  )
}
