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
import { useCallback, useEffect, useRef, useState } from 'react'

type PendingAction = () => void | Promise<void>
type PaymentScope = string | number | null

interface PendingPayment<Missing> {
  action: PendingAction
  missing: Missing
  scope: PaymentScope
  open: boolean
}

/**
 * Holds a payment back while the account lacks something the site asks a
 * buyer for. `run` carries the payment out at once when the site asks for
 * nothing or `findMissing` finds nothing, and otherwise keeps it until
 * `proceed` is called; `open` and `missing` describe the dialog that asks.
 *
 * `scope` names what the payment belongs to, such as the plan whose dialog is
 * open, and is null while that is closed: a payment whose scope has changed by
 * the time the account has answered is dropped, and so is what is still asked
 * for it.
 */
export function usePaymentGate<Missing>(
  required: boolean,
  findMissing: () => Promise<Missing | null>,
  scope: PaymentScope
) {
  const [pending, setPending] = useState<PendingPayment<Missing> | null>(null)
  const currentScope = useRef(scope)
  useEffect(() => {
    currentScope.current = scope
  }, [scope])

  const run = useCallback(
    async (action: PendingAction) => {
      if (!required) {
        await action()
        return
      }
      const startedIn = currentScope.current
      const missing = await findMissing()
      if (currentScope.current !== startedIn) return
      if (missing !== null) {
        setPending({ action, missing, scope: startedIn, open: true })
        return
      }
      await action()
    },
    [required, findMissing]
  )

  const open = pending !== null && pending.open && pending.scope === scope
  const dismiss = () =>
    setPending((current) => current && { ...current, open: false })

  return {
    run,
    open,
    /** What was missing; it stays while the dialog closes. */
    missing: pending?.missing ?? null,
    dismiss,
    proceed: () => {
      dismiss()
      if (open) void pending.action()
    },
  }
}
