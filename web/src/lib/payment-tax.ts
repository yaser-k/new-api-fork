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
/** A tax on an amount to pay, and the two together. */
export interface PaymentTax {
  tax: number
  total: number
}

/**
 * The tax a site shows on an amount to pay: `percent` of the amount, rounded
 * (a half upwards) to `fractionDigits`, a whole number unless told otherwise.
 * Null without a tax to show: no percent above zero, or no amount.
 */
export function calculatePaymentTax(
  amount: number,
  percent: number,
  fractionDigits = 0
): PaymentTax | null {
  if (!Number.isFinite(percent) || percent <= 0) return null
  if (!Number.isFinite(amount) || amount <= 0) return null
  const scale = 10 ** fractionDigits
  const tax = Math.round(((amount * percent) / 100) * scale) / scale
  return { tax, total: amount + tax }
}
