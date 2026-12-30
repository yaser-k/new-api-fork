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
import { CircleCheck, Mail, Smartphone } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from '@/components/ui/item'
import { localizeDigits } from '@/features/auth/lib/phone-code'
import type { Contact, ContactsToVerify } from '@/hooks/use-verified-contacts'
import { toIntlLocale } from '@/i18n/languages'

import { EmailBindDialog } from './email-bind-dialog'
import { PhoneBindDialog } from './phone-bind-dialog'

interface Progress {
  contacts: ContactsToVerify | null
  /** The contact being verified, or null while the list is shown */
  step: Contact | null
  verified: Contact[]
}

/**
 * Asks for the contacts a purchase needs verified, one at a time, on the way
 * to a payment. `onVerified` is called once none is missing.
 */
export function VerifiedContactsDialog(props: {
  open: boolean
  contacts: ContactsToVerify | null
  onClose: () => void
  onVerified: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [state, setState] = useState<Progress | null>(null)
  // Contacts read for another payment start from the beginning.
  const progress: Omit<Progress, 'contacts'> =
    state?.contacts === props.contacts ? state : { step: null, verified: [] }
  const step = props.open ? progress.step : null

  const setProgress = (next: Partial<Omit<Progress, 'contacts'>>) =>
    setState({
      step: null,
      verified: progress.verified,
      ...next,
      contacts: props.contacts,
    })
  const missing = (props.contacts?.missing ?? []).filter(
    (contact) => !progress.verified.includes(contact)
  )
  const finishStep = (contact: Contact) => {
    setProgress({ verified: [...progress.verified, contact] })
    if (missing.every((other) => other === contact)) props.onVerified()
  }
  const details = {
    email: { icon: Mail, label: t('Email'), value: props.contacts?.email },
    phone: {
      icon: Smartphone,
      label: t('Mobile number'),
      value: localizeDigits(props.contacts?.phone ?? '', locale),
    },
  }

  return (
    <>
      <Dialog
        open={props.open && step === null}
        onOpenChange={(open) => {
          if (!open) props.onClose()
        }}
        title={t('Verify your contact details')}
        description={t(
          'A purchase needs these contact details verified. The payment continues once they are.'
        )}
        // The shadow sets it apart when it opens over another dialog.
        contentClassName='shadow-2xl max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
      >
        <ItemGroup>
          {(props.contacts?.required ?? []).map((contact) => {
            const { icon: Icon, label, value } = details[contact]
            const isMissing = missing.includes(contact)
            return (
              <Item key={contact} variant='outline'>
                <ItemMedia variant='icon'>
                  <Icon aria-hidden='true' />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle>{label}</ItemTitle>
                  {(isMissing || value) && (
                    <ItemDescription>
                      <bdi>{value || t('Not added yet')}</bdi>
                    </ItemDescription>
                  )}
                </ItemContent>
                <ItemActions>
                  {isMissing ? (
                    <Button
                      size='sm'
                      onClick={() => setProgress({ step: contact })}
                    >
                      {value ? t('Verify') : t('Add and verify')}
                    </Button>
                  ) : (
                    <Badge variant='secondary'>
                      <CircleCheck data-icon='inline-start' />
                      {t('Verified')}
                    </Badge>
                  )}
                </ItemActions>
              </Item>
            )
          })}
        </ItemGroup>
      </Dialog>
      <EmailBindDialog
        open={step === 'email'}
        onOpenChange={(open) => {
          if (!open) setProgress({ step: null })
        }}
        onSuccess={() => finishStep('email')}
      />
      {step === 'phone' && (
        <PhoneBindDialog
          currentPhone={props.contacts?.phone ?? ''}
          onClose={() => setProgress({ step: null })}
          onSuccess={() => finishStep('phone')}
        />
      )}
    </>
  )
}
