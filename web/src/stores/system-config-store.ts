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
import { create } from 'zustand'
import { persist } from 'zustand/middleware'

import { DEFAULT_SYSTEM_NAME, DEFAULT_LOGO } from '@/lib/constants'
import {
  useDisplayCurrencyStore,
  type PricingCurrencyView,
} from '@/stores/display-currency-store'

export type CurrencyDisplayType = 'USD' | 'CNY' | 'TOKENS' | 'CUSTOM'

export interface CurrencyConfig {
  /** Whether to render quota values as currency instead of raw units */
  displayInCurrency: boolean
  /** Currency presentation strategy configured by the admin */
  quotaDisplayType: CurrencyDisplayType
  /** Number of quota units that equal one USD */
  quotaPerUnit: number
  /** Exchange rate from USD to the configured local currency */
  usdExchangeRate: number
  /** Custom currency symbol configured by the admin (used when type === CUSTOM) */
  customCurrencySymbol: string
  /** Exchange rate from USD to the custom currency (used when type === CUSTOM) */
  customCurrencyExchangeRate: number
}

/** One tab of the plans on the purchase page. */
export interface PlanTabConfig {
  /** The upgrade group whose plans the tab holds; '' for plans that change no group */
  group: string
  /** Name of the tab, per interface language */
  label?: Record<string, string>
  /** One line under the name, per interface language */
  tagline?: Record<string, string>
}

/** How the site names and derives the amounts a person pays. */
export interface PaymentDisplayConfig {
  /** Name of the currency payments are made in, per interface language */
  currencyNames: Record<string, string>
  /** Show a subscription plan's price as its US dollar price times topupPrice */
  planPriceByTopupPrice: boolean
  /** What one US dollar of balance costs, in the payment currency */
  topupPrice: number
  /** Tax shown on every amount to pay, in percent; 0 shows none */
  taxPercent: number
  /** Address of the page that explains purchases, linked from the purchase page; '' shows no link */
  helpLink?: string
  /** Address the purchase page's notice line leads to; '' leaves it plain text */
  noticeLink?: string
  /** Tabs the purchase page lays the plans out in, in order; none keeps one grid */
  planTabs?: PlanTabConfig[]
  /** Send an Epay payment form in the window the order was made in; off opens a new tab */
  epaySameWindow?: boolean
}

export interface SystemConfig {
  systemName: string
  logo: string
  footerHtml?: string
  demoSiteEnabled?: boolean
  displayTokenStatEnabled?: boolean
  /** Currency settings as this viewer reads them (see applyDisplayCurrency) */
  currency: CurrencyConfig
  /**
   * The admin's currency settings, whatever the viewer chose: for amounts the
   * site charges in its own currency and for editors of the site's values.
   */
  siteCurrency: CurrencyConfig
  payment: PaymentDisplayConfig
  /** The views the operator set for the pricing pages, in the switch's order */
  pricingCurrencyViews?: PricingCurrencyView[]
  /** Let a viewer read usage and remaining quota in US dollars on a site that counts both in quota */
  quotaUsdView?: boolean
}

export const DEFAULT_PAYMENT_DISPLAY_CONFIG: PaymentDisplayConfig = {
  currencyNames: {},
  planPriceByTopupPrice: false,
  topupPrice: 1,
  taxPercent: 0,
  helpLink: '',
  noticeLink: '',
}

export const DEFAULT_CURRENCY_CONFIG: CurrencyConfig = {
  displayInCurrency: true,
  quotaDisplayType: 'USD',
  quotaPerUnit: 500000,
  usdExchangeRate: 1,
  customCurrencySymbol: '¤',
  customCurrencyExchangeRate: 1,
}

/** Whether a viewer may read this site's figures in US dollars instead. */
export function offersDisplayCurrency(site: CurrencyConfig): boolean {
  return site.quotaDisplayType === 'CUSTOM' || site.quotaDisplayType === 'CNY'
}

/**
 * Whether a viewer may read usage and remaining quota in US dollars on this
 * site, which counts both in quota. What the site sells stays in quota there.
 */
export function offersQuotaUsdView(
  config: Pick<SystemConfig, 'siteCurrency' | 'quotaUsdView'>
): boolean {
  return (
    config.quotaUsdView === true &&
    config.siteCurrency.quotaDisplayType === 'TOKENS'
  )
}

/**
 * The views the pricing pages offer: the operator's, without the custom
 * currency while it has no rate. None on a site that sets no view.
 */
export function offeredPricingViews(
  config: Pick<SystemConfig, 'siteCurrency' | 'pricingCurrencyViews'>
): PricingCurrencyView[] {
  return (config.pricingCurrencyViews ?? []).filter(
    (view) =>
      view !== 'CUSTOM' || config.siteCurrency.customCurrencyExchangeRate > 0
  )
}

/**
 * The currency settings a viewer reads figures in: the site's own, or US
 * dollars (rate 1, symbol $) when the viewer chose them on a site that shows
 * a currency of its own. Every formatter follows from the display type.
 */
export function applyDisplayCurrency(
  site: CurrencyConfig,
  displayCurrency: PricingCurrencyView
): CurrencyConfig {
  if (displayCurrency !== 'USD' || !offersDisplayCurrency(site)) return site
  return { ...site, quotaDisplayType: 'USD' }
}

/**
 * The currency settings on screen: those of an open pricing page's view when
 * the site offers it there, whatever its own display type, else those of the
 * viewer's choice. On a site that counts balance in quota the choice counts
 * only outside the pricing pages, and only when the operator offers it.
 */
function shownCurrency(
  config: Pick<
    SystemConfig,
    'siteCurrency' | 'pricingCurrencyViews' | 'quotaUsdView'
  >
): CurrencyConfig {
  const { displayCurrency, viewDisplayCurrency: view } =
    useDisplayCurrencyStore.getState()
  if (view && view !== 'site' && offeredPricingViews(config).includes(view)) {
    return { ...config.siteCurrency, quotaDisplayType: view }
  }
  if (!view && displayCurrency === 'USD' && offersQuotaUsdView(config)) {
    return { ...config.siteCurrency, quotaDisplayType: 'USD' }
  }
  return applyDisplayCurrency(config.siteCurrency, view ?? displayCurrency)
}

interface SystemConfigState {
  config: SystemConfig
  loading: boolean
  loadedLogoUrl: string
  setConfig: (config: Partial<SystemConfig>) => void
  setLoadedLogoUrl: (url: string) => void
  setLoading: (loading: boolean) => void
}

/**
 * System configuration store with automatic persistence
 * Manages system name, logo, footer HTML and loading states
 */
export const useSystemConfigStore = create<SystemConfigState>()(
  persist(
    (set) => ({
      config: {
        systemName: DEFAULT_SYSTEM_NAME,
        logo: DEFAULT_LOGO,
        currency: { ...DEFAULT_CURRENCY_CONFIG },
        siteCurrency: { ...DEFAULT_CURRENCY_CONFIG },
        payment: { ...DEFAULT_PAYMENT_DISPLAY_CONFIG },
      },
      loading: true,
      loadedLogoUrl: DEFAULT_LOGO,
      setConfig: (newConfig) =>
        set((state) => {
          // `currency` edits the settings as displayed. The viewer's choice
          // shows only in the display type, so a type that just repeats it is
          // not a change of the site's; `siteCurrency` sets the site's values.
          const edit = { ...newConfig.currency }
          const shown = state.config.currency.quotaDisplayType
          if (
            edit.quotaDisplayType === shown &&
            shown !== state.config.siteCurrency.quotaDisplayType
          ) {
            delete edit.quotaDisplayType
          }
          const siteCurrency = {
            ...state.config.siteCurrency,
            ...edit,
            ...newConfig.siteCurrency,
          }
          const config = { ...state.config, ...newConfig, siteCurrency }
          return { config: { ...config, currency: shownCurrency(config) } }
        }),
      setLoadedLogoUrl: (url) => set({ loadedLogoUrl: url }),
      setLoading: (loading) => set({ loading }),
    }),
    {
      name: 'system-config-storage',
      partialize: (state) => ({
        config: state.config,
        loadedLogoUrl: state.loadedLogoUrl,
      }),
      merge: (persisted, current) => {
        const saved = (persisted ?? {}) as Partial<SystemConfigState>
        // A config saved before siteCurrency existed holds the site's values
        // in currency.
        const siteCurrency = {
          ...DEFAULT_CURRENCY_CONFIG,
          ...(saved.config?.siteCurrency ?? saved.config?.currency),
        }
        const config = { ...current.config, ...saved.config, siteCurrency }
        return {
          ...current,
          ...saved,
          config: { ...config, currency: shownCurrency(config) },
        }
      },
    }
  )
)

useDisplayCurrencyStore.subscribe((state, previous) => {
  if (
    state.displayCurrency === previous.displayCurrency &&
    state.viewDisplayCurrency === previous.viewDisplayCurrency
  ) {
    return
  }
  useSystemConfigStore.setState((current) => ({
    config: {
      ...current.config,
      currency: shownCurrency(current.config),
    },
  }))
})

// Selector helpers for convenience
export const getSystemName = () =>
  useSystemConfigStore.getState().config.systemName

export const getLogo = () => useSystemConfigStore.getState().config.logo

export const getFooterHtml = () =>
  useSystemConfigStore.getState().config.footerHtml
