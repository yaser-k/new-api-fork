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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import {
  localizeDigits,
  readPhoneCodeDigits,
} from '@/features/auth/lib/phone-code'
import { SecureVerificationDialog } from '@/features/auth/secure-verification'
import {
  bindPhone,
  resendPhoneBinding,
  startPhoneBinding,
} from '@/features/profile/api'
import type { PhoneBindingFlow } from '@/features/profile/types'
import { useCountdown } from '@/hooks/use-countdown'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'

import { useAccountSecurity } from '../../hooks/use-account-security'

const emptyPhoneForm = { phone: '', code: '' }

interface PhoneBindDialogProps {
  onClose: () => void
  /** The unproved number the account holds; empty to add one */
  currentPhone: string
  onSuccess: () => void
}

/**
 * Proves the account's mobile number with a code, or adds and proves one. It is
 * mounted while it is open, so that each opening starts afresh.
 */
export function PhoneBindDialog(props: PhoneBindDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { status } = useStatus()
  const security = useAccountSecurity()
  const [flow, setFlow] = useState<PhoneBindingFlow | null>(null)
  const form = useForm({ defaultValues: emptyPhoneForm })
  const resend = useCountdown({ initialSeconds: 60 })

  const ended =
    flow !== null &&
    (security.error?.code === 'AUTH_FLOW_INVALID' ||
      security.error?.code === 'ACCOUNT_SECURITY_STATE_CHANGED')

  const sendFirstCode = async (phone: string) => {
    if (!props.currentPhone && !phone) {
      form.setError(
        'phone',
        { message: 'Phone number is required' },
        { shouldFocus: true }
      )
      return
    }
    const result = await security.run(async (signal) => {
      if (props.currentPhone) return startPhoneBinding({}, signal)
      const proofToken = await security.verify(
        {
          scope: 'account.binding.bind',
          context: { provider: 'phone', phone },
        },
        signal
      )
      return startPhoneBinding({ phone, proofToken }, signal)
    })
    if (!result) return
    setFlow(result)
    form.setValue('code', '')
    resend.start(result.resend_after)
  }

  const submit = async (values: typeof emptyPhoneForm) => {
    if (!flow) {
      await sendFirstCode(values.phone.trim())
      return
    }
    const code = readPhoneCodeDigits(values.code)
    if (!code) {
      form.setError(
        'code',
        { message: 'Enter the code sent to your phone number' },
        { shouldFocus: true }
      )
      return
    }
    const result = await security.run((signal) =>
      bindPhone(flow.flow_token, code, signal)
    )
    if (!result) return
    toast.success(t('Mobile number verified'))
    props.onSuccess()
  }

  const resendCode = async () => {
    if (!flow) return
    const result = await security.run((signal) =>
      resendPhoneBinding(flow.flow_token, signal)
    )
    if (!result) return
    resend.start(result.resend_after)
    toast.success(t('The code was sent to your phone number'))
  }

  const restart = () => {
    security.cancel()
    setFlow(null)
    form.setValue('code', '')
    form.clearErrors()
    resend.reset()
  }

  let description = t(
    'Add your mobile number. It is verified with a code sent to it.'
  )
  if (flow) {
    description = t('Enter the code sent to {{phone}}.', {
      phone: localizeDigits(flow.phone, locale),
    })
  } else if (props.currentPhone) {
    description = t('A verification code will be sent to {{phone}}.', {
      phone: localizeDigits(props.currentPhone, locale),
    })
  }

  return (
    <>
      <Dialog
        open={!security.showVerification}
        onOpenChange={(open) => {
          if (!open) props.onClose()
        }}
        title={t('Verify mobile number')}
        description={description}
        contentClassName='shadow-2xl max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
        footer={
          <>
            <Button type='button' variant='outline' onClick={props.onClose}>
              {t('Cancel')}
            </Button>
            {ended ? (
              <Button type='button' onClick={restart}>
                {t('Start again')}
              </Button>
            ) : (
              <Button
                type='submit'
                form='phone-bind-form'
                disabled={security.pending}
              >
                {security.pending && <Spinner data-icon='inline-start' />}
                {flow ? t('Confirm') : t('Send code')}
              </Button>
            )}
          </>
        }
      >
        <Form {...form}>
          <form
            id='phone-bind-form'
            onSubmit={form.handleSubmit(submit)}
            className='flex flex-col gap-4'
          >
            {!flow && !props.currentPhone && (
              <FormField
                control={form.control}
                name='phone'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Mobile number')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        autoFocus
                        type='tel'
                        inputMode='tel'
                        autoComplete='tel'
                        dir='ltr'
                        placeholder={
                          status?.register_phone_placeholder || undefined
                        }
                        disabled={security.pending}
                      />
                    </FormControl>
                    {status?.register_phone_hint ? (
                      <FormDescription>
                        {status.register_phone_hint}
                      </FormDescription>
                    ) : null}
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {flow && (
              <>
                <FormField
                  control={form.control}
                  name='code'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Verification code')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          autoFocus
                          dir='ltr'
                          inputMode='numeric'
                          autoComplete='one-time-code'
                          // Room for spaces and direction marks in a pasted code.
                          maxLength={flow.code_length * 2}
                          disabled={security.pending || ended}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                {ended && (
                  <p role='alert' className='text-destructive text-sm'>
                    {t('This verification has ended. Start again to continue.')}
                  </p>
                )}
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => void resendCode()}
                  disabled={security.pending || resend.isActive || ended}
                >
                  {resend.isActive
                    ? t('Resend in {{seconds}}s', {
                        seconds: resend.secondsLeft,
                      })
                    : t('Resend code')}
                </Button>
              </>
            )}
            {props.currentPhone && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'If this number is no longer yours, contact support to change it.'
                )}
              </p>
            )}
          </form>
        </Form>
      </Dialog>
      {security.showVerification && (
        <SecureVerificationDialog {...security.verificationDialogProps} />
      )}
    </>
  )
}
