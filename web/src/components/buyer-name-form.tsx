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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  BUYER_NAME_REFUSED,
  buyerNameFormSchema,
  type BuyerName,
} from '@/features/profile/lib/buyer-name'
import { saveBuyerName } from '@/hooks/use-buyer-name'
import { handleServerError } from '@/lib/handle-server-error'

/** Whether a failed save is the account refusing the name itself. */
function isNameRefusal(error: unknown): boolean {
  const answer: unknown = error instanceof Error ? error.cause : error
  return (
    typeof answer === 'object' &&
    answer !== null &&
    (answer as { message_key?: unknown }).message_key === BUYER_NAME_REFUSED
  )
}

/** The buyer's first and last name, saved in the account on submit. */
export function BuyerNameForm(props: {
  name?: BuyerName
  submitLabel: string
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const [saving, setSaving] = useState(false)
  const form = useForm<BuyerName>({
    resolver: zodResolver(buyerNameFormSchema),
    defaultValues: {
      firstName: props.name?.firstName ?? '',
      lastName: props.name?.lastName ?? '',
    },
  })

  async function onSubmit(name: BuyerName) {
    setSaving(true)
    try {
      await saveBuyerName(name)
      props.onSaved()
    } catch (error) {
      // The account does not say which part it refused.
      if (isNameRefusal(error)) {
        form.setError('root', { message: BUYER_NAME_REFUSED })
      } else {
        handleServerError(error, t('Failed to update settings'))
      }
    } finally {
      setSaving(false)
    }
  }

  const refused = form.formState.errors.root?.message

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        noValidate
        className='space-y-4'
      >
        <div className='grid items-start gap-3 sm:grid-cols-2'>
          <FormField
            control={form.control}
            name='firstName'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('First name')}</FormLabel>
                <FormControl>
                  <Input autoComplete='given-name' aria-required {...field} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='lastName'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Last name')}</FormLabel>
                <FormControl>
                  <Input autoComplete='family-name' aria-required {...field} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </div>
        {refused && (
          <p role='alert' className='text-destructive text-sm'>
            {t(refused)}
          </p>
        )}
        <div className='flex justify-end'>
          <Button type='submit' disabled={saving}>
            {saving && <Loader2 aria-hidden className='size-4 animate-spin' />}
            {props.submitLabel}
          </Button>
        </div>
      </form>
    </Form>
  )
}
