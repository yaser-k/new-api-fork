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
import { UserRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { BuyerNameForm } from '@/components/buyer-name-form'
import { TitledCard } from '@/components/ui/titled-card'
import { readBuyerName, useBuyerNameRequired } from '@/hooks/use-buyer-name'

import type { UserProfile } from '../types'

/** The buyer's name, on a site that asks for it before a payment. */
export function BuyerNameCard(props: {
  profile: UserProfile | null
  onProfileUpdate: () => void
}) {
  const { t } = useTranslation()
  const required = useBuyerNameRequired()
  if (!required || !props.profile) return null

  const name = readBuyerName(props.profile.setting)

  return (
    <TitledCard
      title={t('Buyer name')}
      description={t(
        'Your first and last name are sent to the payment provider with each order.'
      )}
      icon={<UserRound className='h-4 w-4' />}
      iconTone='chart-2'
      disableHoverEffect
    >
      <BuyerNameForm
        // The saved name arrives with the profile; start again from it.
        key={`${name.firstName}\n${name.lastName}`}
        name={name}
        submitLabel={t('Save')}
        onSaved={() => {
          toast.success(t('Saved successfully'))
          props.onProfileUpdate()
        }}
      />
    </TitledCard>
  )
}
