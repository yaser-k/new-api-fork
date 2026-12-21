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
import { useTranslation } from 'react-i18next'

import { BuyerNameForm } from '@/components/buyer-name-form'
import { Dialog } from '@/components/dialog'

/** Asks for the buyer's name on the way to a payment. */
export function BuyerNameDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSaved: () => void
}) {
  const { t } = useTranslation()

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Buyer name')}
      description={t(
        'Enter your first and last name to continue to payment. You can change them later in your profile.'
      )}
      // The shadow sets it apart when it opens over another dialog.
      contentClassName='shadow-2xl max-sm:w-[calc(100vw-1.5rem)] sm:max-w-md'
    >
      <BuyerNameForm
        submitLabel={t('Save and continue')}
        onSaved={props.onSaved}
      />
    </Dialog>
  )
}
