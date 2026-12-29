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
import { useNavigate, useSearch } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import {
  getSitePricingCurrency,
  USD_PRICING_CURRENCY,
} from '@/features/model-pricing/currency'
import { useDisplayCurrencyOptions } from '@/hooks/use-display-currency'
import { usePaymentCurrencyName } from '@/hooks/use-payment-currency-name'
import {
  parseDisplayCurrency,
  useDisplayCurrencyStore,
  type PricingCurrencyView,
} from '@/stores/display-currency-store'
import {
  offeredPricingViews,
  offersDisplayCurrency,
  useSystemConfigStore,
} from '@/stores/system-config-store'

/** The pricing toolbar's currency switch. */
export type CurrencyView = {
  value: PricingCurrencyView
  items: { value: PricingCurrencyView; label: string }[]
  select: (value: unknown) => void
}

/** Where a browser keeps the view picked among those the operator offers. */
const PRICING_VIEW_STORAGE_KEY = 'pricing-currency-view'

function readKeptView(): string | null {
  try {
    return window.localStorage.getItem(PRICING_VIEW_STORAGE_KEY)
  } catch {
    return null
  }
}

function keepView(view: PricingCurrencyView): void {
  try {
    window.localStorage.setItem(PRICING_VIEW_STORAGE_KEY, view)
  } catch {
    // The link still carries the view when storage is blocked or full.
  }
}

/**
 * Where the operator offers views: the link's, else the one this browser kept,
 * else the first. Elsewhere the link's, which may name no custom currency; a
 * site with no currency of its own keeps its prices as they are there, whatever
 * a viewer reads usage in.
 */
function showCurrencyView(match: {
  search: { currency?: PricingCurrencyView }
}): void {
  const linked = match.search.currency
  const { config } = useSystemConfigStore.getState()
  const views = offeredPricingViews(config)
  const shown =
    views.length > 0
      ? (views.find((view) => view === linked) ??
        views.find((view) => view === readKeptView()) ??
        views[0])
      : (parseDisplayCurrency(linked) ??
        (offersDisplayCurrency(config.siteCurrency) ? null : 'site'))
  useDisplayCurrencyStore.getState().setViewDisplayCurrency(shown)
}

/**
 * Route lifecycle of the pricing pages: while one is open, its view is the
 * currency figures are shown in; leaving it gives every other page the
 * viewer's choice again. The router calls these before it renders the next
 * page, so no reader there sees this page's view.
 */
export const currencyViewLifecycle = {
  onEnter: showCurrencyView,
  onStay: showCurrencyView,
  onLeave: () =>
    useDisplayCurrencyStore.getState().setViewDisplayCurrency(null),
}

/**
 * The switch between the views the operator offers on the pricing pages, or
 * null where none are set. A click is kept for these pages in this browser and
 * written in the link; the viewer's choice for the other pages stays.
 */
export function useOfferedCurrencyView(): CurrencyView | null {
  const { t } = useTranslation()
  const config = useSystemConfigStore((state) => state.config)
  const shown = useDisplayCurrencyStore((state) => state.viewDisplayCurrency)
  const paymentCurrencyName = usePaymentCurrencyName()
  const navigate = useNavigate()
  const views = offeredPricingViews(config)
  if (views.length === 0) return null

  const { siteCurrency } = config
  const siteLabel =
    siteCurrency.quotaDisplayType === 'TOKENS'
      ? t('units')
      : (getSitePricingCurrency(siteCurrency) ?? USD_PRICING_CURRENCY).label
  const labels: Record<PricingCurrencyView, string> = {
    CUSTOM: paymentCurrencyName || siteCurrency.customCurrencySymbol,
    USD: t('USD'),
    site: siteLabel,
  }
  return {
    value: shown ?? 'site',
    items: views.map((view) => ({ value: view, label: labels[view] })),
    select: (value) => {
      const next = views.find((view) => view === value)
      if (!next) return
      keepView(next)
      void navigate({
        to: '.',
        search: (prev) => ({ ...prev, currency: next }),
        replace: true,
      })
    },
  }
}

/**
 * The pricing list's currency switch, or null on a site that offers no
 * choice. Like the token unit it is a view of the page, not the viewer's
 * choice: a click rewrites the link (without `currency` when it matches the
 * choice) and never the choice kept in the browser or the account.
 */
export function useCurrencyView(): CurrencyView | null {
  const options = useDisplayCurrencyOptions()
  const currency = useSearch({
    from: '/pricing/',
    select: (search) => search.currency,
  })
  const navigate = useNavigate({ from: '/pricing/' })
  if (!options) return null

  return {
    value: parseDisplayCurrency(currency) ?? options.value,
    items: [
      { value: 'site', label: options.siteLabel },
      { value: 'USD', label: USD_PRICING_CURRENCY.label },
    ],
    select: (value) => {
      const next = parseDisplayCurrency(value)
      if (!next) return
      void navigate({
        search: (prev) => ({
          ...prev,
          currency: next === options.value ? undefined : next,
        }),
        replace: true,
      })
    },
  }
}
