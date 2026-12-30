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
import { useCallback } from 'react'

import { getSelf } from '@/lib/api'

import { usePaymentGate } from './use-payment-gate'
import { useStatus } from './use-status'

export type Contact = 'email' | 'phone'

/** The contacts a purchase needs verified, and what the account has of them. */
export interface ContactsToVerify {
  required: Contact[]
  missing: Contact[]
  email: string
  /** The number the account holds, as it is written nationally */
  phone: string
}

async function readContactsToVerify(
  required: Contact[]
): Promise<ContactsToVerify | null> {
  try {
    const response = await getSelf()
    if (!response?.success || !response.data) return null
    const account = response.data
    const verified: Record<Contact, boolean> = {
      // An address is stored only once it is verified.
      email: Boolean(account.email),
      phone: Boolean(account.phone && account.phone_verified_at),
    }
    const missing = required.filter((contact) => !verified[contact])
    if (missing.length === 0) return null
    return {
      required,
      missing,
      email: account.email || '',
      phone: account.phone_display || account.phone || '',
    }
  } catch {
    // The payment request itself is refused while a contact is missing.
    return null
  }
}

/**
 * Asks for a verified email address and phone number before a payment on a
 * site that needs them. See `usePaymentGate` for `run` and `scope`.
 */
export function useVerifiedContactsGate(scope: string | number | null = '') {
  const { status } = useStatus()
  const emailRequired = status?.verified_email_required === true
  const phoneRequired = status?.verified_phone_required === true
  const findMissing = useCallback(() => {
    const required: Contact[] = []
    if (emailRequired) required.push('email')
    if (phoneRequired) required.push('phone')
    return readContactsToVerify(required)
  }, [emailRequired, phoneRequired])
  const gate = usePaymentGate(
    emailRequired || phoneRequired,
    findMissing,
    scope
  )

  return {
    run: gate.run,
    dialog: {
      open: gate.open,
      contacts: gate.missing,
      onClose: gate.dismiss,
      onVerified: gate.proceed,
    },
  }
}
