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
import { getRouteApi } from '@tanstack/react-router'
import { useId, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  formatDuration,
  getUpgradeGroupName,
} from '@/features/subscriptions/lib'
import type { PlanRecord } from '@/features/subscriptions/types'
import { toIntlLocale } from '@/i18n/languages'
import {
  useSystemConfigStore,
  type PlanTabConfig,
} from '@/stores/system-config-store'

const route = getRouteApi('/_authenticated/billing/')

const PLAN_GRID_CLASS =
  'grid grid-cols-1 gap-3 @2xl:grid-cols-2 @2xl:gap-4 @4xl:grid-cols-3'

// A name or a tagline may be one long word: it breaks inside its box.
const TAB_TEXT_CLASS = 'max-w-full [overflow-wrap:anywhere]'

// Lengths for ordering periods only; a month and a year need not be exact.
const PERIOD_UNIT_SECONDS: Record<string, number> = {
  hour: 3600,
  day: 86400,
  month: 30 * 86400,
  year: 365 * 86400,
}

interface PlanLayoutProps {
  plans: PlanRecord[]
  /** Draws the card of one plan; index is its place in the server's list. */
  children: (record: PlanRecord, index: number) => ReactNode
}

interface ListedPlan {
  record: PlanRecord
  index: number
}

interface ShownPlanTab {
  key: string
  /** What the address calls the tab. */
  address: string
  name: string
  tagline: string
  plans: ListedPlan[]
}

/**
 * The plans of the purchase page: one grid, or with plan tabs saved a tab for
 * each group, the plans of the open tab in a row for each period.
 */
export function SubscriptionPlanLayout(props: PlanLayoutProps) {
  const tabs = useSystemConfigStore((state) => state.config.payment.planTabs)
  if (!tabs?.length) {
    return (
      <div className={PLAN_GRID_CLASS}>
        {props.plans.map((record, index) => props.children(record, index))}
      </div>
    )
  }
  return (
    <SubscriptionPlanTabs tabs={tabs} plans={props.plans}>
      {props.children}
    </SubscriptionPlanTabs>
  )
}

function SubscriptionPlanTabs(
  props: PlanLayoutProps & { tabs: PlanTabConfig[] }
) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const id = useId()

  const listed: ListedPlan[] = props.plans
    .map((record, index) => ({ record, index }))
    .filter((listedPlan) => listedPlan.record?.plan)
  const groupOf = (listedPlan: ListedPlan) =>
    (listedPlan.record.plan.upgrade_group ?? '').trim()

  const shown: ShownPlanTab[] = []
  for (const tab of props.tabs) {
    const plans = listed.filter(
      (listedPlan) => groupOf(listedPlan) === tab.group
    )
    if (plans.length === 0) continue
    shown.push({
      key: `group:${tab.group}`,
      address: tab.group || '_general',
      name:
        tab.label?.[i18n.language]?.trim() ||
        tab.label?.en?.trim() ||
        (tab.group
          ? getUpgradeGroupName(plans[0].record, i18n.language)
          : t('General_plans')),
      tagline:
        tab.tagline?.[i18n.language]?.trim() || tab.tagline?.en?.trim() || '',
      plans,
    })
  }
  const others = listed.filter(
    (listedPlan) => !props.tabs.some((tab) => tab.group === groupOf(listedPlan))
  )
  if (others.length > 0) {
    shown.push({
      key: 'other',
      address: '_other',
      name: t('Other_plans'),
      tagline: '',
      plans: others,
    })
  }
  if (shown.length === 0) return null

  const openIndex = Math.max(
    0,
    shown.findIndex((tab) => tab.address === search.plan_tab)
  )

  // One row for each period of the open tab, the shortest first. A unit
  // without a length is a period of its own, after the others.
  const rows: { key: string; length: number; plans: ListedPlan[] }[] = []
  for (const listedPlan of shown[openIndex].plans) {
    const plan = listedPlan.record.plan
    const unit = plan.duration_unit || 'month'
    const unitSeconds = PERIOD_UNIT_SECONDS[unit]
    let key = `${unit}:${plan.duration_value || 1}`
    let length = unitSeconds * (plan.duration_value || 1)
    if (unit === 'custom') {
      length = plan.custom_seconds || 0
      key = `custom:${length}`
    } else if (!unitSeconds) {
      length = Infinity
      key = unit
    }
    const row = rows.find((candidate) => candidate.key === key)
    if (row) row.plans.push(listedPlan)
    else rows.push({ key, length, plans: [listedPlan] })
  }
  rows.sort((a, b) => (a.length < b.length ? -1 : Number(a.length > b.length)))

  const openPlans = (
    <div className='space-y-4 sm:space-y-5'>
      {rows.map((row, rowIndex) => {
        let heading = formatDuration(row.plans[0].record.plan, t, locale)
        if (row.key === 'hour:1') heading = t('Hourly_plans')
        if (row.key === 'day:1') heading = t('Daily_plans')
        if (row.key === 'month:1') heading = t('Monthly_plans')
        if (row.key === 'year:1') heading = t('Yearly_plans')
        return (
          <section key={row.key} aria-labelledby={`${id}-row-${rowIndex}`}>
            <h3
              id={`${id}-row-${rowIndex}`}
              className='text-muted-foreground mb-2 text-xs font-medium sm:mb-3 sm:text-sm'
            >
              {heading}
            </h3>
            <div className={PLAN_GRID_CLASS}>
              {row.plans.map((listedPlan) =>
                props.children(listedPlan.record, listedPlan.index)
              )}
            </div>
          </section>
        )
      })}
    </div>
  )

  if (shown.length === 1) {
    const only = shown[0]
    return (
      <section
        aria-labelledby={`${id}-name`}
        aria-describedby={only.tagline ? `${id}-tagline` : undefined}
        className='space-y-3 sm:space-y-4'
      >
        <div className='min-w-0 space-y-0.5'>
          <p
            id={`${id}-name`}
            className={`text-sm font-semibold ${TAB_TEXT_CLASS}`}
          >
            {only.name}
          </p>
          {only.tagline && (
            <p
              id={`${id}-tagline`}
              className={`text-muted-foreground text-xs ${TAB_TEXT_CLASS}`}
            >
              {only.tagline}
            </p>
          )}
        </div>
        {openPlans}
      </section>
    )
  }

  return (
    <Tabs
      value={String(openIndex)}
      onValueChange={(value) =>
        void navigate({
          search: (previous) => ({
            ...previous,
            plan_tab: shown[Number(value)].address,
          }),
          replace: true,
        })
      }
      className='gap-3 sm:gap-4'
    >
      <TabsList className='flex w-full flex-wrap items-stretch justify-start gap-1 group-data-horizontal/tabs:h-auto'>
        {shown.map((tab, index) => (
          <TabsTrigger
            key={tab.key}
            value={String(index)}
            aria-labelledby={`${id}-${index}-name`}
            aria-describedby={
              tab.tagline ? `${id}-${index}-tagline` : undefined
            }
            className='h-auto min-w-0 flex-[1_1_10rem] flex-col items-start justify-start gap-0.5 px-3 py-2 text-start whitespace-normal'
          >
            <span id={`${id}-${index}-name`} className={TAB_TEXT_CLASS}>
              {tab.name}
            </span>
            {tab.tagline && (
              <span
                id={`${id}-${index}-tagline`}
                className={`text-muted-foreground text-xs font-normal ${TAB_TEXT_CLASS}`}
              >
                {tab.tagline}
              </span>
            )}
          </TabsTrigger>
        ))}
      </TabsList>
      <TabsContent value={String(openIndex)}>{openPlans}</TabsContent>
    </Tabs>
  )
}
