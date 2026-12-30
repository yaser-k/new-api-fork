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
import {
  buyerNameFormSchema,
  type BuyerName,
} from '@/features/profile/lib/buyer-name'
import { api, getSelf } from '@/lib/api'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { readAccountSetting } from '@/stores/display-currency-store'

import { usePaymentGate } from './use-payment-gate'
import { useStatus } from './use-status'

/** Whether the site asks a buyer's first and last name before a payment. */
export function useBuyerNameRequired(): boolean {
  const { status } = useStatus()
  return status?.buyer_name_required === true
}

function namePart(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

/** The buyer's name in an account's settings, as text or already parsed. */
export function readBuyerName(setting: unknown): BuyerName {
  const user = { setting } as Parameters<typeof readAccountSetting>[0]
  const settings = readAccountSetting(user)
  return {
    firstName: namePart(settings.first_name),
    lastName: namePart(settings.last_name),
  }
}

/** Save the buyer's name in the account. Rejects when the account refuses. */
export async function saveBuyerName(name: BuyerName): Promise<void> {
  const response = await api.put('/api/user/self', {
    first_name: name.firstName,
    last_name: name.lastName,
  })
  if (!response.data?.success) throw createServerError(response.data)

  const { user, setUser } = useAuthStore.getState().auth
  if (!user) return
  setUser({
    ...user,
    setting: JSON.stringify({
      ...readAccountSetting(user),
      first_name: name.firstName,
      last_name: name.lastName,
    }),
  })
}

/** True when the account lacks a name; null also when that cannot be read. */
async function findMissingBuyerName(): Promise<true | null> {
  try {
    const response = await getSelf()
    if (!response?.success || !response.data) return null
    const name = readBuyerName(response.data.setting)
    return buyerNameFormSchema.safeParse(name).success ? null : true
  } catch {
    // The payment request itself is refused while the name is missing.
    return null
  }
}

/**
 * Asks for the buyer's name before a payment on a site that needs it. See
 * `usePaymentGate` for `run` and `scope`.
 */
export function useBuyerNameGate(scope: string | number | null = '') {
  const gate = usePaymentGate(
    useBuyerNameRequired(),
    findMissingBuyerName,
    scope
  )

  return {
    run: gate.run,
    dialog: {
      open: gate.open,
      onOpenChange: (open: boolean) => {
        if (!open) gate.dismiss()
      },
      onSaved: gate.proceed,
    },
  }
}
