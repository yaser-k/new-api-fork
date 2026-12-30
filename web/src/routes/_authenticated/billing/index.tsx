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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { Wallet } from '@/features/wallet'

const walletSearchSchema = z.object({
  // The address the order history had while it was a dialog of this page.
  show_history: z.boolean().optional(),
  // The plan tab that is open. A value that is no text opens the first tab.
  plan_tab: z.coerce.string().optional().catch(undefined),
})

export const Route = createFileRoute('/_authenticated/billing/')({
  component: Wallet,
  validateSearch: walletSearchSchema,
  beforeLoad: ({ search }) => {
    if (search.show_history) {
      throw redirect({ to: '/orders', replace: true })
    }
  },
})
