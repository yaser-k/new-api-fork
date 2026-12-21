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
import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

/** The site's purchase help link, or '' on a site that has none. */
export function usePurchaseHelpLink(): string {
  return useSystemConfigStore((state) => state.config.payment.helpLink ?? '')
}

type PurchaseHelpLinkProps = {
  className?: string
}

/**
 * A link to the page that explains what is sold and how use is counted.
 * Renders nothing on a site without one.
 */
export function PurchaseHelpLink(props: PurchaseHelpLinkProps) {
  const { t } = useTranslation()
  const href = usePurchaseHelpLink()
  if (!href) return null
  return (
    <a
      href={href}
      target='_blank'
      rel='noopener noreferrer'
      className={cn(
        'text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-xs underline-offset-4 hover:underline',
        props.className
      )}
    >
      {t('How purchasing works')}
      <ExternalLink className='h-3 w-3 shrink-0' aria-hidden='true' />
    </a>
  )
}
