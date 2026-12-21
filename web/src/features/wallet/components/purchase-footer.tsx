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
import { HtmlContent } from '@/components/html-content'
import { useSystemConfigStore } from '@/stores/system-config-store'

/**
 * The site's own closing block of the purchase page: what a seller states
 * beside a sale (who sells, how to reach them, a trust seal). Renders nothing
 * on a site without one.
 */
export function PurchaseFooter() {
  const html = useSystemConfigStore(
    (state) => state.config.payment.footerHtml ?? ''
  )
  if (!html.trim()) return null
  return (
    <div data-slot='purchase-footer' className='rounded-lg border p-3 sm:p-4'>
      <HtmlContent
        variant='embedded'
        content={html}
        className='text-muted-foreground text-xs leading-6 sm:text-sm [&_a]:underline-offset-4 [&_a:hover]:underline [&_img]:inline-block [&_img]:max-h-24'
      />
    </div>
  )
}
