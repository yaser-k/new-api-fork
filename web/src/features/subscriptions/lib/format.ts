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
import type { TFunction } from 'i18next'

import { withPaymentCurrencyName } from '@/lib/currency'
import { formatDisplayDate, formatFixed, formatNumber } from '@/lib/format'
import type { PaymentDisplayConfig } from '@/stores/system-config-store'

import type { PlanRecord, SubscriptionPlan } from '../types'

/** A plan's price as a buyer reads it. */
export interface PlanPrice {
  /** The price, in the currency it is shown in */
  amount: number
  /** Fraction digits that currency's amounts are counted to */
  fractionDigits: number
  /** Writes an amount of that currency the way the price is written */
  format: (amount: number) => string
}

/**
 * A plan's price as a buyer reads it: in US dollars, or, on a site that prices
 * plans by the top-up price, the whole amount to pay followed by the name of
 * the payment currency (`currencyName`, '' for none).
 */
export function getPlanPrice(
  priceAmount: number,
  payment: PaymentDisplayConfig,
  currencyName: string,
  locale?: Intl.LocalesArgument
): PlanPrice {
  if (!payment.planPriceByTopupPrice) {
    return {
      amount: priceAmount,
      fractionDigits: 2,
      format: (amount) => `$${formatFixed(amount, 2, locale)}`,
    }
  }
  return {
    amount: Math.round(priceAmount * payment.topupPrice),
    fractionDigits: 0,
    format: (amount) =>
      withPaymentCurrencyName(formatNumber(amount, locale), currencyName),
  }
}

/**
 * The name of the group a plan moves its buyer to: the display name the
 * operator gave the group, in the interface language, else in English, else
 * the group's key.
 */
export function getUpgradeGroupName(
  record: PlanRecord,
  language: string
): string {
  const labels = record.upgrade_group_labels
  return labels?.[language] || labels?.en || record.plan.upgrade_group || ''
}

/** Pass the interface locale (toIntlLocale) so the number uses its digits. */
export function formatDuration(
  plan: Partial<SubscriptionPlan>,
  t: TFunction,
  locale?: Intl.LocalesArgument
): string {
  const count = (value: number) => formatFixed(value, 0, locale)
  const unit = plan?.duration_unit || 'month'
  if (unit === 'none') return t('No time limit')
  const value = plan?.duration_value || 1
  const unitLabels: Record<string, string> = {
    year: t('years'),
    month: t('months'),
    day: t('days'),
    hour: t('hours'),
    custom: t('Custom (seconds)'),
  }
  if (unit === 'custom') {
    const seconds = plan?.custom_seconds || 0
    if (seconds >= 86400) {
      return `${count(Math.floor(seconds / 86400))} ${t('days')}`
    }
    if (seconds >= 3600) {
      return `${count(Math.floor(seconds / 3600))} ${t('hours')}`
    }
    return `${count(seconds)} ${t('seconds')}`
  }
  return `${count(value)} ${unitLabels[unit] || unit}`
}

/** Pass the interface locale (toIntlLocale) so the number uses its digits. */
export function formatResetPeriod(
  plan: Partial<SubscriptionPlan>,
  t: TFunction,
  locale?: Intl.LocalesArgument
): string {
  const count = (value: number) => formatFixed(value, 0, locale)
  const period = plan?.quota_reset_period || 'never'
  if (period === 'daily') return t('Daily')
  if (period === 'weekly') return t('Weekly')
  if (period === 'monthly') return t('Monthly')
  if (period === 'custom') {
    const seconds = Number(plan?.quota_reset_custom_seconds || 0)
    if (seconds >= 86400) {
      return `${count(Math.floor(seconds / 86400))} ${t('days')}`
    }
    if (seconds >= 3600) {
      return `${count(Math.floor(seconds / 3600))} ${t('hours')}`
    }
    if (seconds >= 60) {
      return `${count(Math.floor(seconds / 60))} ${t('minutes')}`
    }
    return `${count(seconds)} ${t('seconds')}`
  }
  return t('No Reset')
}

/**
 * True for a subscription with no end date: it has no end time while it is
 * active, and ends when its quota is used up.
 */
export function hasNoEndDate(subscription?: { end_time?: number }): boolean {
  return !subscription?.end_time
}

/** Solar Hijri for a Persian locale from `toIntlLocale`, see `formatDisplayDate` */
export function formatTimestamp(ts: number, locale?: string): string {
  if (!ts) return '-'
  return formatDisplayDate(ts * 1000, 'YYYY-MM-DD HH:mm:ss', locale)
}
