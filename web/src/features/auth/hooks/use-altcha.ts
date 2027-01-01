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

import { useStatus } from '@/hooks/use-status'

import { findAltchaAnswer } from '../lib/altcha-answer'

const ALTCHA_REQUIRED = 'altcha_required'

/** The server takes an answer for 10 minutes; an older one than this is not used. */
const ANSWER_LIFETIME_MS = 8 * 60 * 1000

interface PreparedAnswer {
  startedAt: number
  answer: Promise<string | null>
}

/** What the hook reads in the reply to a request that may need an answer. */
interface AltchaReply {
  success: boolean
  code?: string
  data?: unknown
}

export interface SendWithAltcha {
  /**
   * `request` gets the answer to send, if there is one. It runs a second time
   * when the server asks for an answer, with the reply that refused it.
   */
  <T extends AltchaReply>(
    request: (answer?: string, refused?: T) => Promise<T>,
    options?: {
      /** A reply of success closes the form, so no other answer is prepared. */
      closesForm?: boolean
    }
  ): Promise<T>
}

/**
 * Prepares proof-of-work answers for the requests of one form, unseen by the
 * visitor. With `onlyWhenAsked` the form gets no puzzle before the server has
 * said that its next request needs an answer.
 */
export function useAltcha(options?: { onlyWhenAsked?: boolean }) {
  const { status } = useStatus()
  const enabled =
    !options?.onlyWhenAsked &&
    (status?.altcha_check ?? status?.data?.altcha_check ?? false)
  const leaving = useRef(new AbortController())
  const prepared = useRef<PreparedAnswer | null>(null)
  // Whether the last request said that the next one needs an answer.
  const asked = useRef(false)

  useEffect(() => {
    const controller = new AbortController()
    leaving.current = controller
    return () => controller.abort()
  }, [])

  // An attempt that found no answer is kept until it is used or too old, so
  // that touching the form again does not repeat it.
  const prepare = (): PreparedAnswer => {
    const current = prepared.current
    if (current && Date.now() - current.startedAt <= ANSWER_LIFETIME_MS) {
      return current
    }
    const next = {
      startedAt: Date.now(),
      answer: findAltchaAnswer(leaving.current.signal),
    }
    prepared.current = next
    return next
  }

  /** Waits for the answer; no other request can take the same one. */
  const takeAnswer = async (): Promise<string | undefined> => {
    const { answer } = prepare()
    prepared.current = null
    const taken = await answer
    // A request that is still waiting when the form is left is not sent.
    leaving.current.signal.throwIfAborted()
    return taken ?? undefined
  }

  const prepareAltcha = () => {
    if (enabled || asked.current) prepare()
  }

  const sendWithAltcha: SendWithAltcha = async (request, sending) => {
    let closed = false
    let refused = false
    try {
      let reply = await request(
        enabled || asked.current ? await takeAnswer() : undefined
      )
      if (reply.code === ALTCHA_REQUIRED) {
        refused = true
        const answer = await takeAnswer()
        if (answer) reply = await request(answer, reply)
      }
      asked.current =
        refused ||
        (reply.data as { altcha_required?: boolean } | null | undefined)
          ?.altcha_required === true
      closed = reply.success && sending?.closesForm === true
      return reply
    } finally {
      if (!closed) prepareAltcha()
    }
  }

  return { prepareAltcha, sendWithAltcha }
}
