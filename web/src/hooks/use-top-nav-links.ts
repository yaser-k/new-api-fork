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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useStatus } from '@/hooks/use-status'
import {
  getNavLinkKind,
  type LinkModule,
  parseHeaderNavModulesFromStatus,
} from '@/lib/nav-modules'
import { useAuthStore } from '@/stores/auth-store'

export type TopNavLink = {
  title: string
  href: string
  disabled?: boolean
  requiresAuth?: boolean
  external?: boolean
  /** A plain same-tab anchor the browser loads; the router does not handle it */
  reloadDocument?: boolean
}

/**
 * The top link of a module with an address of its own: a same-site path the
 * app has no route for, or an http(s) URL. `null` when the module is off or
 * its link is neither.
 */
function toLinkModuleNavLink(
  module: LinkModule | undefined,
  title: string
): TopNavLink | null {
  if (!module?.enabled) return null
  const href = module.link.trim()
  const kind = getNavLinkKind(href)
  if (kind === 'path') return { title, href, reloadDocument: true }
  if (kind === 'url') return { title, href, external: true }
  return null
}

/**
 * Generate top navigation links based on HeaderNavModules configuration from backend /api/status
 * Backend format example (stringified JSON):
 * {
 *   home: true,
 *   console: true,
 *   pricing: { enabled: true, requireAuth: false },
 *   subscriptions: { enabled: true, link: '/subscriptions' },
 *   rankings: { enabled: true, requireAuth: false },
 *   docs: true,
 *   about: true,
 *   contact: { enabled: true, link: '/contact' }
 * }
 */
export function useTopNavLinks(): TopNavLink[] {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { auth } = useAuthStore()

  // Parse HeaderNavModules
  const modules = useMemo(() => {
    return parseHeaderNavModulesFromStatus(
      status as Record<string, unknown> | null
    )
  }, [status])

  // Documentation link (may be external)
  const docsLink: string | undefined = status?.docs_link as string | undefined

  const isAuthed = !!auth?.user

  const links: TopNavLink[] = []

  // Home
  if (modules?.home !== false) {
    links.push({ title: t('Home'), href: '/' })
  }

  // Console -> /dashboard (new console path)
  if (modules?.console !== false) {
    links.push({ title: t('Console'), href: '/dashboard' })
  }

  // Pricing
  const pricing = modules?.pricing
  if (pricing && typeof pricing === 'object' && pricing.enabled) {
    const requiresAuth = pricing.requireAuth && !isAuthed
    links.push({ title: t('Model Square'), href: '/pricing', requiresAuth })
  }

  // Subscriptions: a page of the site's own or an http(s) URL. The item has a
  // text key of its own, which ships without a text.
  const subscriptionsLink = toLinkModuleNavLink(
    modules?.subscriptions,
    t('Subscriptions_nav', { defaultValue: t('Subscriptions') })
  )
  if (subscriptionsLink) links.push(subscriptionsLink)

  // Rankings
  const rankings = modules?.rankings
  if (rankings && typeof rankings === 'object' && rankings.enabled) {
    const requiresAuth = rankings.requireAuth && !isAuthed
    links.push({ title: t('Rankings'), href: '/rankings', requiresAuth })
  }

  // Docs (supports external links)
  if (modules?.docs !== false) {
    if (docsLink) {
      links.push({ title: t('Docs'), href: docsLink, external: true })
    } else {
      links.push({ title: t('Docs'), href: '/docs' })
    }
  }

  // About
  if (modules?.about !== false) {
    links.push({ title: t('About'), href: '/about' })
  }

  // Contact: a same-site path the app has no route for, or an http(s) URL
  const contactLink = toLinkModuleNavLink(modules?.contact, t('Contact'))
  if (contactLink) links.push(contactLink)

  return links
}
