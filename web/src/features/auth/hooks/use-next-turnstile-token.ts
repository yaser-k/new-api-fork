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
import { useEffect, useRef } from 'react'

import type { useTurnstile } from './use-turnstile'

const TOKEN_WAIT_MS = 10_000
const TOKEN_POLL_MS = 100

type TurnstileState = Pick<
  ReturnType<typeof useTurnstile>,
  'turnstileReady' | 'consumeTurnstileToken'
>

/**
 * Returns a function that waits for the token of the widget drawn after the
 * last one was spent, and takes it; null when it does not come in time. An
 * empty token means that Turnstile is off.
 */
export function useNextTurnstileToken(turnstile: TurnstileState) {
  const latest = useRef(turnstile)
  useEffect(() => {
    latest.current = turnstile
  })

  return async (): Promise<string | null> => {
    for (let waited = 0; waited < TOKEN_WAIT_MS; waited += TOKEN_POLL_MS) {
      if (latest.current.turnstileReady) {
        return latest.current.consumeTurnstileToken()
      }
      await new Promise((resolve) => setTimeout(resolve, TOKEN_POLL_MS))
    }
    return null
  }
}
