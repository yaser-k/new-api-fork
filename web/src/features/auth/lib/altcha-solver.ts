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
  pbkdf2,
  solveChallenge,
  solveChallengeWorkers,
  type Challenge,
} from 'altcha/lib'

/**
 * Solves a puzzle in a worker, or on the page's own thread where no worker
 * starts, and returns the answer as the server reads it. Aborting ends the
 * worker at once.
 */
export async function solveAltchaPuzzle(
  challenge: Challenge,
  controller: AbortController
): Promise<string | null> {
  if (controller.signal.aborted) return null

  let solution
  try {
    solution = await solveChallengeWorkers({
      challenge,
      concurrency: 1,
      controller,
      createWorker: () => {
        const worker = new Worker(
          new URL('altcha/workers/pbkdf2', import.meta.url)
        )
        controller.signal.addEventListener('abort', () => worker.terminate())
        return worker
      },
    })
  } catch {
    solution = await solveChallenge({
      challenge,
      controller,
      deriveKey: pbkdf2.deriveKey,
    })
  }
  return solution && btoa(JSON.stringify({ challenge, solution }))
}
