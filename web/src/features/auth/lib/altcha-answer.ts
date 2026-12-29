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
import type { Challenge } from 'altcha/lib'

import { api } from '@/lib/api'

/** The longest a request waits for its answer before it goes without one. */
const ANSWER_WAIT_MS = 45_000

/**
 * Gets a puzzle from this server and solves it. Returns null when no answer
 * can be had, whatever the reason: the server decides about a request without
 * one. The solver is a chunk of its own, loaded with the first puzzle.
 */
export async function findAltchaAnswer(
  leaving: AbortSignal
): Promise<string | null> {
  // Browsers offer it on secure pages only.
  if (!globalThis.crypto?.subtle || leaving.aborted) return null

  const controller = new AbortController()
  const stop = () => controller.abort()
  const timer = setTimeout(stop, ANSWER_WAIT_MS)
  leaving.addEventListener('abort', stop)
  const stopped = new Promise<null>((resolve) => {
    controller.signal.addEventListener('abort', () => resolve(null))
  })
  const answer = Promise.all([
    api.get<Challenge>('/api/altcha/challenge', {
      // Every answer needs a puzzle of its own.
      disableDuplicate: true,
      skipAuthRefresh: true,
      skipErrorHandler: true,
      signal: controller.signal,
    }),
    import('./altcha-solver'),
  ]).then(([puzzle, solver]) =>
    solver.solveAltchaPuzzle(puzzle.data, controller)
  )
  try {
    return await Promise.race([answer, stopped])
  } catch {
    return null
  } finally {
    clearTimeout(timer)
    leaving.removeEventListener('abort', stop)
  }
}
