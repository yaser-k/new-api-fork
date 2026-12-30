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
import { zodResolver } from '@hookform/resolvers/zod'
import { Loader2 } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import {
  PasswordConfirmationStatus,
  PasswordStrength,
} from '@/components/password-strength'
import { Turnstile } from '@/components/turnstile'
import { Alert, AlertDescription } from '@/components/ui/alert'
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
import { Label } from '@/components/ui/label'
import { register, wechatLoginByCode } from '@/features/auth/api'
import { LegalConsent } from '@/features/auth/components/legal-consent'
import { OAuthProviders } from '@/features/auth/components/oauth-providers'
import { registerFormSchema } from '@/features/auth/constants'
import { useAltcha } from '@/features/auth/hooks/use-altcha'
import { useAuthRedirect } from '@/features/auth/hooks/use-auth-redirect'
import { useEmailVerification } from '@/features/auth/hooks/use-email-verification'
import { usePhoneVerification } from '@/features/auth/hooks/use-phone-verification'
import { useTurnstile } from '@/features/auth/hooks/use-turnstile'
import { readPhoneCodeDigits } from '@/features/auth/lib/phone-code'
import {
  getAffiliateCode,
  saveAffiliateCode,
} from '@/features/auth/lib/storage'
import { useStatus } from '@/hooks/use-status'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

export function SignUpForm({
  className,
  invitation,
  ...props
}: React.HTMLAttributes<HTMLFormElement> & {
  /** Set when an invitation link opened the page; the account gets its email. */
  invitation?: { token: string; email: string }
}) {
  const { t } = useTranslation()
  const [isLoading, setIsLoading] = useState(false)
  const [verificationCode, setVerificationCode] = useState('')
  const [phoneCode, setPhoneCode] = useState('')
  const [agreedToLegal, setAgreedToLegal] = useState(false)
  const [wechatCode, setWeChatCode] = useState('')
  const [isWeChatDialogOpen, setIsWeChatDialogOpen] = useState(false)
  const [isWeChatSubmitting, setIsWeChatSubmitting] = useState(false)
  const legalConsentErrorMessage = t('Please agree to the legal terms first')

  const { status } = useStatus()
  const {
    isTurnstileEnabled,
    turnstileReady,
    turnstileWidgetKey,
    turnstileProps,
    consumeTurnstileToken,
  } = useTurnstile()
  const { prepareAltcha, sendWithAltcha } = useAltcha()
  const { redirectToLogin, handleLoginResult } = useAuthRedirect()
  const {
    isSending: isSendingCode,
    secondsLeft,
    isActive,
    sendCode,
  } = useEmailVerification(consumeTurnstileToken, sendWithAltcha)

  const form = useForm<z.infer<typeof registerFormSchema>>({
    resolver: zodResolver(registerFormSchema),
    defaultValues: {
      username: '',
      email: '',
      phone: '',
      password: '',
      confirmPassword: '',
    },
  })
  const passwordValue = useWatch({ control: form.control, name: 'password' })
  const confirmationValue = useWatch({
    control: form.control,
    name: 'confirmPassword',
  })

  const emailValue = form.watch('email')
  // An invitation opens the sign-up whatever the registration switches say,
  // and its mailed link already proved the invited address.
  const registrationEnabled =
    !!invitation ||
    (status?.register_enabled ?? status?.data?.register_enabled ?? true)
  const passwordRegisterEnabled =
    !!invitation ||
    (status?.password_register_enabled ??
      status?.data?.password_register_enabled ??
      true)
  const emailVerificationRequired =
    !invitation &&
    (status?.email_verification ?? status?.data?.email_verification ?? false)
  const hasUserAgreement = Boolean(status?.user_agreement_enabled)
  const hasPrivacyPolicy = Boolean(status?.privacy_policy_enabled)
  const requiresLegalConsent = hasUserAgreement || hasPrivacyPolicy
  const oauthRegisterEnabled =
    status?.oauth_register_enabled ??
    status?.data?.oauth_register_enabled ??
    true
  const hasWeChatLogin = Boolean(status?.wechat_login)
  // The server reads the number and is the authority; the accepted format
  // stays on the server, and the administrator may add a line of their own.
  const phoneRequired = Boolean(status?.register_phone_required)
  const phoneHint = status?.register_phone_hint
  // The administrator's example inside the field; none when it is not set.
  const phonePlaceholder = status?.register_phone_placeholder
  // With phone verification on, the number is proved by a code sent to it.
  const phoneVerificationRequired =
    phoneRequired && Boolean(status?.register_phone_verification)
  const phoneVerification = usePhoneVerification({
    resendSeconds: status?.phone_code_resend_seconds,
    inviteToken: invitation?.token,
    consumeTurnstileToken,
    sendWithAltcha,
  })
  const phoneValue = useWatch({ control: form.control, name: 'phone' })

  const wechatQrCodeUrl = useMemo(() => {
    return (
      status?.wechat_qrcode ||
      status?.wechat_qr_code ||
      status?.wechat_qrcode_image_url ||
      status?.wechat_qr_code_image_url ||
      status?.wechat_account_qrcode_image_url ||
      status?.WeChatAccountQRCodeImageURL ||
      status?.data?.wechat_qrcode ||
      status?.data?.WeChatAccountQRCodeImageURL ||
      ''
    )
  }, [status])

  useEffect(() => {
    if (requiresLegalConsent) {
      setAgreedToLegal(false)
    } else {
      setAgreedToLegal(true)
    }
  }, [requiresLegalConsent])

  useEffect(() => {
    const aff = new URLSearchParams(window.location.search).get('aff')?.trim()
    if (aff) {
      saveAffiliateCode(aff)
    }
  }, [])

  async function onSubmit(data: z.infer<typeof registerFormSchema>) {
    if (
      !registrationEnabled ||
      !passwordRegisterEnabled ||
      isSendingCode ||
      isLoading
    ) {
      return
    }
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    // Validate email verification if required
    if (emailVerificationRequired) {
      if (!data.email) {
        toast.error(t('Please enter your email'))
        return
      }
      if (!verificationCode) {
        toast.error(t('Please enter the verification code'))
        return
      }
    }

    if (phoneRequired && !data.phone?.trim()) {
      form.setError('phone', { message: 'Phone number is required' })
      return
    }
    if (phoneVerificationRequired && !readPhoneCodeDigits(phoneCode)) {
      toast.error(t('Enter the code sent to your phone number'))
      return
    }

    const turnstileToken = consumeTurnstileToken()
    if (turnstileToken === null) return

    setIsLoading(true)
    try {
      const res = await sendWithAltcha(
        (altcha) =>
          register(
            {
              username: data.username,
              password: data.password,
              email: data.email || undefined,
              phone: phoneRequired ? data.phone : undefined,
              verification_code: verificationCode || undefined,
              phone_verification_code: phoneVerificationRequired
                ? readPhoneCodeDigits(phoneCode)
                : undefined,
              aff_code: getAffiliateCode(),
              turnstile: turnstileToken,
              invite_token: invitation?.token,
            },
            altcha
          ),
        { closesForm: true }
      )

      if (res?.success) {
        toast.success(t('Account created! Please sign in'))
        redirectToLogin()
      } else {
        handleServerError(createServerError(res, t('Failed to create account')))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error, t('Failed to create account'))
      )
    } finally {
      setIsLoading(false)
    }
  }

  const handleOpenWeChatDialog = () => {
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    setIsWeChatDialogOpen(true)
  }

  const handleWeChatDialogChange = (open: boolean) => {
    setIsWeChatDialogOpen(open)
    if (!open) {
      setWeChatCode('')
      setIsWeChatSubmitting(false)
    }
  }

  async function handleWeChatLogin() {
    if (!wechatCode.trim()) {
      toast.error(t('Please enter the verification code'))
      return
    }

    setIsWeChatSubmitting(true)
    try {
      const res = await wechatLoginByCode(wechatCode)
      if (res?.success) {
        handleWeChatDialogChange(false)
        if (await handleLoginResult(res.data)) {
          toast.success(t('Signed in via WeChat'))
        }
      } else {
        handleServerError(createServerError(res, t('Login failed')))
      }
    } catch (error: unknown) {
      handleServerError(
        new AuthOperationError(t('Login failed'), undefined, { cause: error })
      )
    } finally {
      setIsWeChatSubmitting(false)
    }
  }

  if (!registrationEnabled) {
    return (
      <Alert>
        <AlertDescription>
          {t('New user registration has been disabled by administrator')}
        </AlertDescription>
      </Alert>
    )
  }

  let verificationCodeAction: ReactNode = t('Send code')
  if (isActive) {
    verificationCodeAction = t('Resend ({{seconds}}s)', {
      seconds: secondsLeft,
    })
  } else if (isSendingCode) {
    verificationCodeAction = <Loader2 className='h-4 w-4 animate-spin' />
  }
  let phoneCodeAction: ReactNode = t('Send code')
  if (phoneVerification.isActive) {
    phoneCodeAction = t('Resend ({{seconds}}s)', {
      seconds: phoneVerification.secondsLeft,
    })
  } else if (phoneVerification.isSending) {
    phoneCodeAction = <Loader2 className='h-4 w-4 animate-spin' />
  }

  let passwordFields: ReactNode
  if (passwordRegisterEnabled) {
    passwordFields = (
      <>
        {invitation && (
          <div className='grid gap-2'>
            <Label htmlFor='invitation-email'>{t('Email')}</Label>
            <Input
              id='invitation-email'
              type='email'
              dir='ltr'
              value={invitation.email}
              readOnly
            />
          </div>
        )}

        {/* Username Field */}
        <FormField
          control={form.control}
          name='username'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Username')}</FormLabel>
              <FormControl>
                <Input placeholder={t('Enter your username')} {...field} />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />

        {/* Password Field */}
        <FormField
          control={form.control}
          name='password'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Password')}</FormLabel>
              <FormControl describedBy='sign-up-password-strength'>
                <PasswordInput
                  placeholder={t('Enter password (8–128 characters)')}
                  autoComplete='new-password'
                  {...field}
                />
              </FormControl>
              <PasswordStrength
                id='sign-up-password-strength'
                value={passwordValue}
                lengthRuleInStatusLine
              />
              <FormMessage />
            </FormItem>
          )}
        />

        {/* Confirm Password Field */}
        <FormField
          control={form.control}
          name='confirmPassword'
          render={({ field, fieldState }) => (
            <FormItem>
              <FormLabel>{t('Confirm password')}</FormLabel>
              <FormControl describedBy='sign-up-password-confirmation-status'>
                <PasswordInput
                  placeholder={t('Confirm password')}
                  autoComplete='new-password'
                  {...field}
                />
              </FormControl>
              <PasswordConfirmationStatus
                id='sign-up-password-confirmation-status'
                password={passwordValue}
                confirmation={confirmationValue}
                hasFieldError={!!fieldState.error}
              />
              <FormMessage />
            </FormItem>
          )}
        />

        {/* Email Verification Section */}
        {emailVerificationRequired && (
          <>
            {/* Email Field */}
            <FormField
              control={form.control}
              name='email'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Email')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('name@example.com')}
                      type='email'
                      dir='ltr'
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Verification Code Field */}
            <div className='flex items-end gap-2'>
              <div className='flex-1'>
                <Input
                  placeholder={t('Email verification code')}
                  value={verificationCode}
                  onChange={(e) => setVerificationCode(e.target.value)}
                />
              </div>
              <Button
                variant='outline'
                type='button'
                disabled={
                  isLoading ||
                  isSendingCode ||
                  isActive ||
                  !emailValue ||
                  !turnstileReady
                }
                onClick={() => void sendCode(emailValue || '')}
              >
                {verificationCodeAction}
              </Button>
            </div>
          </>
        )}

        {phoneRequired && (
          <FormField
            control={form.control}
            name='phone'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Mobile number')}</FormLabel>
                <div className='flex items-end gap-2'>
                  <FormControl>
                    <Input
                      type='tel'
                      inputMode='tel'
                      autoComplete='tel'
                      dir='ltr'
                      placeholder={phonePlaceholder || undefined}
                      className='flex-1'
                      {...field}
                    />
                  </FormControl>
                  {phoneVerificationRequired && (
                    <Button
                      variant='outline'
                      type='button'
                      disabled={
                        isLoading ||
                        phoneVerification.isSending ||
                        phoneVerification.isActive ||
                        !phoneValue?.trim() ||
                        !turnstileReady
                      }
                      onClick={() =>
                        void phoneVerification.sendCode(phoneValue || '')
                      }
                    >
                      {phoneCodeAction}
                    </Button>
                  )}
                </div>
                {phoneHint ? (
                  <FormDescription>{phoneHint}</FormDescription>
                ) : null}
                <FormMessage />
              </FormItem>
            )}
          />
        )}

        {/* The placeholder names the field, which has no visible label. */}
        {phoneVerificationRequired && (
          <Input
            id='sign-up-phone-code'
            name='sign-up-phone-code'
            dir='ltr'
            inputMode='numeric'
            autoComplete='one-time-code'
            placeholder={t('Mobile number verification code')}
            aria-label={t('Mobile number verification code')}
            maxLength={
              status?.phone_code_length ? status.phone_code_length * 2 : 20
            }
            value={phoneCode}
            onChange={(event) => setPhoneCode(event.target.value)}
          />
        )}

        {/* Turnstile */}
        {isTurnstileEnabled && (
          <div className='mt-2'>
            <Turnstile key={turnstileWidgetKey} {...turnstileProps} />
          </div>
        )}
      </>
    )
  } else {
    passwordFields = (
      <Alert>
        <AlertDescription>
          {t(
            'Password registration has been disabled by administrator, please use third-party account verification'
          )}
        </AlertDescription>
      </Alert>
    )
  }

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        onFocus={prepareAltcha}
        onPointerDown={prepareAltcha}
        className={cn('grid gap-4', className)}
        {...props}
      >
        {passwordFields}
        <LegalConsent
          status={status}
          checked={agreedToLegal}
          onCheckedChange={setAgreedToLegal}
          className='mt-1'
        />

        {/* Submit Button */}
        {passwordRegisterEnabled && (
          <Button
            type='submit'
            className='mt-2 w-full justify-center gap-2'
            disabled={
              isLoading ||
              isSendingCode ||
              (requiresLegalConsent && !agreedToLegal) ||
              !turnstileReady
            }
          >
            {isLoading ? <Loader2 className='h-4 w-4 animate-spin' /> : null}
            {t('Create account')}
          </Button>
        )}

        {/* A third-party sign-in cannot create an account while a phone number is required. */}
        {oauthRegisterEnabled && !invitation && !phoneRequired && (
          <OAuthProviders
            status={status}
            disabled={isLoading || (requiresLegalConsent && !agreedToLegal)}
            onWeChatLogin={hasWeChatLogin ? handleOpenWeChatDialog : undefined}
            isWeChatLoading={isWeChatSubmitting}
            className='pt-2'
          />
        )}
      </form>

      {hasWeChatLogin && (
        <Dialog
          open={isWeChatDialogOpen}
          onOpenChange={handleWeChatDialogChange}
          title={t('WeChat sign in')}
          description={t(
            'Scan the QR code to follow the official account and reply with “验证码” to receive your verification code.'
          )}
          contentClassName='max-w-sm'
          headerClassName='text-start'
          contentHeight='auto'
          bodyClassName='space-y-4'
          footer={
            <>
              <Button
                type='button'
                variant='outline'
                onClick={() => handleWeChatDialogChange(false)}
                disabled={isWeChatSubmitting}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                onClick={handleWeChatLogin}
                disabled={
                  isWeChatSubmitting ||
                  !wechatCode.trim() ||
                  (requiresLegalConsent && !agreedToLegal)
                }
                className='gap-2'
              >
                {isWeChatSubmitting ? (
                  <Loader2 className='h-4 w-4 animate-spin' />
                ) : null}
                {t('Confirm')}
              </Button>
            </>
          }
        >
          {wechatQrCodeUrl ? (
            <div className='flex justify-center'>
              <img
                src={wechatQrCodeUrl}
                alt={t('WeChat login QR code')}
                className='h-40 w-40 rounded-md border object-contain'
              />
            </div>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {t('QR code is not configured. Please contact support.')}
            </p>
          )}
          <div className='grid gap-2'>
            <Label htmlFor='wechat-code'>{t('Verification code')}</Label>
            <Input
              id='wechat-code'
              placeholder={t('Enter the verification code')}
              value={wechatCode}
              onChange={(event) => setWeChatCode(event.target.value)}
              autoComplete='one-time-code'
            />
          </div>
        </Dialog>
      )}
    </Form>
  )
}
