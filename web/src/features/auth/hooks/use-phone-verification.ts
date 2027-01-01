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
import i18next from 'i18next'
import { useState } from 'react'
import { toast } from 'sonner'

import { useCountdown } from '@/hooks/use-countdown'
import { currentInterfaceLanguage } from '@/i18n/languages'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { createServerError } from '@/lib/server-error-message'

import { sendPhoneVerification } from '../api'
import type { SendWithAltcha } from './use-altcha'

interface UsePhoneVerificationOptions {
  /** The wait the server states when a code is sent, in seconds */
  resendSeconds?: number
  inviteToken?: string
  /** Takes the human check's token for this request; null when it is not ready */
  consumeTurnstileToken: () => string | null
  sendWithAltcha: SendWithAltcha
}

/**
 * Sends the sign-up code to a phone number and counts down the wait before
 * another one, as the server states it.
 */
export function usePhoneVerification(options: UsePhoneVerificationOptions) {
  const [isSending, setIsSending] = useState(false)
  const {
    secondsLeft,
    isActive,
    start: startCountdown,
  } = useCountdown({ initialSeconds: options.resendSeconds ?? 60 })

  const sendCode = async (phone: string) => {
    if (!phone.trim()) {
      toast.error(i18next.t('Please enter your phone number first'))
      return false
    }
    const turnstileToken = options.consumeTurnstileToken()
    if (turnstileToken === null) return false
    setIsSending(true)
    try {
      const res = await options.sendWithAltcha((altcha) =>
        sendPhoneVerification(
          {
            phone,
            invite_token: options.inviteToken,
            language: currentInterfaceLanguage(),
          },
          turnstileToken,
          altcha
        )
      )
      if (res?.success) {
        startCountdown(res.data?.resend_after ?? options.resendSeconds)
        toast.success(i18next.t('The code was sent to your phone number'))
        return true
      }
      handleServerError(
        createServerError(res, i18next.t('Failed to send verification code'))
      )
      return false
    } catch (error) {
      handleServerError(
        AuthOperationError.from(
          error,
          i18next.t('Failed to send verification code')
        )
      )
      return false
    } finally {
      setIsSending(false)
    }
  }

  return { isSending, secondsLeft, isActive, sendCode }
}
