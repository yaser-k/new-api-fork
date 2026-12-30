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
import type { StatusBadgeProps } from '@/components/status-badge'
import { formatTimestampToDate } from '@/lib/format'

import type {
  OrderPayment,
  OrderPaymentState,
  TopupRecord,
  TopupStatus,
} from '../types'

// ============================================================================
// Billing Utility Functions
// ============================================================================

interface StatusConfig {
  variant: StatusBadgeProps['variant']
  label: string
}

/**
 * Status badge configuration
 */
export const STATUS_CONFIG: Record<TopupStatus, StatusConfig> = {
  success: {
    variant: 'success',
    label: 'Success',
  },
  pending: {
    variant: 'warning',
    label: 'Pending',
  },
  expired: {
    variant: 'danger',
    label: 'Expired',
  },
  failed: {
    variant: 'danger',
    label: 'Payment failed',
  },
}

/**
 * Badges of an order that is not completed here, by how its payment stands at
 * the payment provider. A payment the provider holds as paid is confirmed here
 * a moment later.
 */
const PENDING_ORDER_STATUS_CONFIG: Record<OrderPaymentState, StatusConfig> = {
  paid: { variant: 'info', label: 'Confirming payment' },
  processing: { variant: 'info', label: 'Confirming payment' },
  failed: { variant: 'danger', label: 'Payment failed' },
  unpaid: { variant: 'neutral', label: 'Not paid' },
  refunded: { variant: 'neutral', label: 'Refunded' },
}

/**
 * Get status badge configuration
 */
function getStatusConfig(status: TopupStatus): StatusConfig {
  return STATUS_CONFIG[status] || STATUS_CONFIG.pending
}

/**
 * Get the status badge of an order from what this site and the payment
 * provider know about it
 */
export function getOrderStatusConfig(record: TopupRecord): StatusConfig {
  const state = record.payment?.state
  if (state && (record.status === 'pending' || state === 'refunded')) {
    return PENDING_ORDER_STATUS_CONFIG[state]
  }
  return getStatusConfig(record.status)
}

/**
 * Whether the buyer's money reached the payment provider
 */
export function isPaymentReceived(payment?: OrderPayment): boolean {
  return (
    payment?.state === 'paid' ||
    payment?.state === 'processing' ||
    payment?.state === 'refunded'
  )
}

/**
 * Payment method display names
 */
export const PAYMENT_METHOD_NAMES: Record<string, string> = {
  stripe: 'Stripe',
  alipay: 'Alipay',
  wxpay: 'WeChat Pay',
  waffo: 'Waffo',
}

/**
 * Get payment method display name: the built-in one, else the site's
 */
export function getPaymentMethodName(
  method: string,
  t?: (key: string) => string,
  siteName?: string
): string {
  const name = PAYMENT_METHOD_NAMES[method]
  if (!name) return siteName || (t ? t(method) : method)
  return t ? t(name) : name
}

/**
 * Format timestamp to readable date string
 * (Solar Hijri for a Persian locale from `toIntlLocale`)
 */
export function formatTimestamp(timestamp: number, locale?: string): string {
  return formatTimestampToDate(timestamp, 'seconds', locale)
}
