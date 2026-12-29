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
import { ChevronRight } from 'lucide-react'
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardFooter, CardHeader } from '@/components/ui/card'
import { isCurrencyDisplayEnabled, stripCurrencyIsolates } from '@/lib/currency'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveLocalizedTextString } from '@/lib/localized-text-string'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getCardExamplePrice,
  getDynamicDisplayGroupRatio,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { parseTags } from '../lib/filters'
import { pricingGroupLabel } from '../lib/group-labels'
import {
  getSummaryGroupPrice,
  groupImagePriceRange,
  groupPriceTimeCondition,
  groupRequestPrice,
  groupTokenPrice,
  hasGroupPrices,
  withGroupCacheRatio,
} from '../lib/group-prices'
import { isTokenBasedModel } from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
import {
  formatListedGroupPrice,
  formatPrice,
  formatRequestPrice,
} from '../lib/price'
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
import type { PricingModel, TokenUnit } from '../types'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import { ModelPerfBadge, type ModelPerfBadgeData } from './model-perf-badge'
import { PriceGroupTag } from './pricing-note'

export interface ModelCardProps {
  model: PricingModel
  onClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  /** The group the note above the list speaks of, when there is a note. */
  notedGroup?: string
  perf?: ModelPerfBadgeData
}

// Whether prices sent per group give the card a price to head with.
function hasSummaryPrice(
  model: PricingModel,
  isTokenBased: boolean,
  selectedGroup?: string
): boolean {
  const price = getSummaryGroupPrice(model, selectedGroup)
  return isTokenBased
    ? !Number.isNaN(groupTokenPrice(price, 'input')) ||
        !Number.isNaN(groupTokenPrice(price, 'output'))
    : !Number.isNaN(groupRequestPrice(price))
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t, i18n } = useTranslation()
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  // Prices summarise the model-level price when ordinary requests pay it.
  const model = useMemo(
    () =>
      withGroupCacheRatio(withBasePricing(props.model), props.selectedGroup),
    [props.model, props.selectedGroup]
  )
  const isTokenBased = isTokenBasedModel(model)
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const tags = parseTags(props.model.tags)
  const groups = (props.model.enable_groups || []).map(
    (group) =>
      pricingGroupLabel(group, props.model.group_labels, i18n.language) ?? group
  )
  const endpoints = props.model.supported_endpoint_types || []
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 28) : null
  const initial = props.model.model_name?.charAt(0).toUpperCase() || '?'
  const isUnconfiguredTaskUsage = isUnconfiguredTaskUsageModel(model)
  const billingTime = useBillingTime(
    model.billing_expr ?? groupPriceTimeCondition(model)
  )
  const currency = useSystemConfigStore((state) => state.config.currency)
  const dynamicPriceOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(
        model,
        props.selectedGroup
      ),
      group: props.selectedGroup,
    }),
    [
      model,
      props.selectedGroup,
      billingTime,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const cardExamplePrice = useMemo(
    () => getCardExamplePrice(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const tokenPrices = isTokenBased
    ? [
        { type: 'input' as const, label: t('Input') },
        { type: 'output' as const, label: t('Output') },
        ...(model.cache_ratio != null
          ? [{ type: 'cache' as const, label: t('Cached') }]
          : []),
      ].map((price) => ({
        ...price,
        amount: formatPrice(
          model,
          price.type,
          tokenUnit,
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          props.selectedGroup
        ),
      }))
    : []
  const amounts = dynamicSummary
    ? dynamicSummary.primaryEntries.map(
        (entry) => entry.formattedRange ?? entry.formatted
      )
    : tokenPrices.map((price) => price.amount)
  // Prices share a row only while each fits the narrowest column (88px, about
  // ten monospace characters). Longer ones get a line each, label beside price.
  const stackPrices = amounts.some(
    (amount) => stripCurrencyIsolates(amount).length > 10
  )
  // Quota prices carry the unit's words, too wide for a row at times: there the
  // label may take a line of its own above the price, and a range may break
  // between its two prices. A currency needs that only past 23 characters
  // (format marks aside), what the narrowest card holds beside a label.
  const wrapPrices =
    !isCurrencyDisplayEnabled() ||
    amounts.some((amount) => amount.replaceAll(/\p{Cf}/gu, '').length > 23)
  const priceItemClassName = cn(
    'flex min-w-0 gap-1',
    stackPrices ? 'items-baseline justify-between gap-x-3' : 'flex-col',
    stackPrices && wrapPrices && 'flex-wrap'
  )
  let priceSummary: ReactNode
  if (dynamicSummary) {
    const cacheReadEntries = dynamicSummary.secondaryEntries.filter(
      (entry) => entry.field === 'cacheReadPrice' && entry.unit === 'token'
    )
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <div className='col-span-full min-w-0'>
          <span className='text-warning'>
            {t('Special billing expression')}
          </span>
          {dynamicSummary.rawExpression && (
            <code className='text-muted-foreground mt-1 line-clamp-2 block font-mono text-xs break-all'>
              {dynamicSummary.rawExpression}
            </code>
          )}
        </div>
      )
    } else if (
      dynamicSummary.primaryEntries.length > 0 ||
      cacheReadEntries.length > 0
    ) {
      priceSummary = (
        <>
          {[
            dynamicSummary.primaryEntries.slice(
              0,
              dynamicSummary.providerCount ? 2 : undefined
            ),
            cacheReadEntries,
          ]
            .flat()
            .map((entry) => {
              const unitLabelKey = getDynamicPriceUnitLabelKey(entry)
              const unitLabel = taskUsageUnitLabel(
                entry,
                i18n.language,
                unitLabelKey ? t(unitLabelKey) : tokenUnitLabel
              )
              let label: ReactNode = null
              if (entry.labelKind !== 'schema') {
                label = t(entry.shortLabel)
              } else {
                label = taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              }
              return (
                <div
                  key={entry.key}
                  className={cn(
                    priceItemClassName,
                    dynamicSummary.isTaskUsage && 'col-span-full'
                  )}
                >
                  {label && (
                    <span className='text-muted-foreground text-xs break-words whitespace-normal'>
                      {label}
                    </span>
                  )}
                  <span className='flex flex-wrap items-baseline gap-x-1 font-mono text-sm font-semibold tabular-nums'>
                    {wrapPrices && entry.formattedBounds ? (
                      <>
                        <span className='pe-1 whitespace-nowrap'>
                          {entry.formattedBounds[0]} –{' '}
                        </span>
                        <span className='whitespace-nowrap'>
                          {entry.formattedBounds[1]}
                        </span>
                      </>
                    ) : (
                      <span className='whitespace-nowrap'>
                        {entry.formattedRange ?? entry.formatted}
                      </span>
                    )}
                    <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
                      {' '}
                      / {unitLabel}
                    </span>
                  </span>
                </div>
              )
            })}
          {dynamicSummary.isTimePricing && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Current period price')}
            </span>
          )}
          {dynamicSummary.isMixedBilling && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Token or per-call pricing')}
            </span>
          )}
          {cardExamplePrice && (
            <span className='text-muted-foreground col-span-full text-xs break-words'>
              {cardExamplePrice.label} ≈ {cardExamplePrice.formatted}
            </span>
          )}
          {dynamicSummary.isTaskUsage &&
            dynamicSummary.tierCount > 1 &&
            dynamicSummary.tier?.label &&
            !dynamicSummary.primaryEntries.some(
              (entry) => entry.formattedRange
            ) && (
              <span className='text-muted-foreground col-span-full text-xs break-words'>
                ({dynamicSummary.tier.label})
              </span>
            )}
        </>
      )
    } else {
      let label = t('Dynamic Pricing')
      if (dynamicSummary.hasUnconfiguredProviders) {
        label = t('Usage-based billing · price not configured')
      } else if (dynamicSummary.isTaskUsage && hasGroupPrices(model)) {
        label = t('Usage-based billing')
      }
      priceSummary = (
        <span className='text-muted-foreground col-span-full'>{label}</span>
      )
    }
  } else if (isUnconfiguredTaskUsage) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full'>
        {t('Usage-based billing · price not configured')}
      </span>
    )
  } else if (
    hasGroupPrices(model) &&
    !hasSummaryPrice(model, isTokenBased, props.selectedGroup)
  ) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full'>
        {t('Unset price')}
      </span>
    )
  } else if (isTokenBased) {
    priceSummary = tokenPrices.map((price) => (
      <div key={price.type} className={priceItemClassName}>
        <span className='text-muted-foreground text-xs'>{price.label}</span>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          <span className='whitespace-nowrap'>{price.amount}</span>
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {tokenUnitLabel}
          </span>
        </span>
      </div>
    ))
  } else {
    const groupPrice = hasGroupPrices(model)
      ? getSummaryGroupPrice(model, props.selectedGroup)
      : undefined
    const imagePriceRange = groupImagePriceRange(groupPrice)
    const formatImagePrice = (price: number) =>
      formatListedGroupPrice(
        price,
        showRechargePrice,
        priceRate,
        usdExchangeRate
      )
    priceSummary = (
      <div className='col-span-full flex min-w-0 flex-col gap-1'>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          {formatRequestPrice(
            model,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {groupPrice?.per_image ? t('image') : t('request')}
          </span>
        </span>
        {imagePriceRange && (
          <span className='text-muted-foreground text-xs'>
            {t('Prices by image option')}:{' '}
            <span className='font-mono tabular-nums'>
              {formatImagePrice(imagePriceRange.min)}
              {imagePriceRange.max > imagePriceRange.min &&
                ` – ${formatImagePrice(imagePriceRange.max)}`}
            </span>{' '}
            / {t('image')}
          </span>
        )}
      </div>
    )
  }

  return (
    <Card className='hover:ring-foreground/20 h-full min-w-0 gap-3 transition-colors'>
      <CardHeader className='flex flex-row items-start gap-3'>
        <div
          aria-hidden
          className='bg-muted/50 flex size-10 shrink-0 items-center justify-center rounded-lg'
        >
          {modelIcon || (
            <span className='text-muted-foreground text-sm font-bold'>
              {initial}
            </span>
          )}
        </div>
        <div className='min-w-0 flex-1'>
          <h3
            className='line-clamp-2 font-mono text-[15px] leading-snug font-semibold [overflow-wrap:anywhere]'
            title={props.model.model_name}
          >
            {props.model.model_name}
          </h3>
          {props.model.vendor_name && (
            <p
              className='text-muted-foreground mt-1 truncate text-xs'
              title={props.model.vendor_name}
            >
              {props.model.vendor_name}
            </p>
          )}
        </div>
        <CopyButton
          value={props.model.model_name}
          tooltip={t('Copy model name')}
          className='size-7'
          iconClassName='size-3.5'
        />
      </CardHeader>
      <CardContent className='flex flex-1 flex-col gap-3'>
        <div className='flex min-w-0 flex-col gap-1.5'>
          <p className='text-muted-foreground line-clamp-2 text-[13px] leading-5 break-words'>
            {resolveLocalizedTextString(
              props.model.description,
              i18n.language
            ) || t('No description available.')}
          </p>
          {tags.length > 0 && (
            <div
              role='group'
              aria-label={t('Tags')}
              className='text-muted-foreground flex min-w-0 items-baseline gap-1.5 text-xs'
            >
              <span className='shrink-0'>{t('Tags')}</span>
              <span className='truncate' title={tags.join(', ')}>
                {tags.slice(0, 2).join(', ')}
              </span>
              {tags.length > 2 && (
                <span className='shrink-0' title={tags.slice(2).join(', ')}>
                  +{tags.length - 2}
                </span>
              )}
            </div>
          )}
        </div>
        <div
          role='group'
          aria-label={t('Pricing')}
          className='mt-auto flex min-w-0 flex-col gap-1.5'
        >
          <ModelBillingModeBadge model={props.model} appearance='caption' />
          <PriceGroupTag
            model={props.model}
            selectedGroup={props.selectedGroup}
            notedGroup={props.notedGroup}
          />
          {dynamicSummary?.providerCount && (
            <span className='text-muted-foreground text-xs break-words'>
              {t('{{count}} providers', {
                count: dynamicSummary.providerCount,
              })}
              {dynamicSummary.hasUnconfiguredProviders &&
                ` · ${t('Not configured for some providers')}`}
            </span>
          )}
          <div
            className={cn(
              'grid gap-x-3 gap-y-2',
              stackPrices
                ? 'grid-cols-1'
                : 'grid-cols-[repeat(auto-fit,minmax(88px,1fr))]'
            )}
          >
            {priceSummary}
          </div>
        </div>
        {(groups.length > 0 || endpoints.length > 0) && (
          <dl
            className={cn(
              'grid min-w-0 grid-cols-2 gap-3 text-xs',
              (groups.length === 0 || endpoints.length === 0) && 'grid-cols-1'
            )}
          >
            {groups.length > 0 && (
              <div className='flex min-w-0 items-baseline gap-1.5'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Groups')}
                </dt>
                <dd className='flex min-w-0 items-baseline gap-1'>
                  <span className='truncate' title={groups.join(', ')}>
                    {groups[0]}
                  </span>
                  {groups.length > 1 && (
                    <span
                      className='text-muted-foreground shrink-0'
                      title={groups.slice(1).join(', ')}
                    >
                      +{groups.length - 1}
                    </span>
                  )}
                </dd>
              </div>
            )}
            {endpoints.length > 0 && (
              <div className='flex min-w-0 items-baseline gap-1.5'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Endpoints')}
                </dt>
                <dd className='flex min-w-0 items-baseline gap-1'>
                  <span className='truncate' title={endpoints.join(', ')}>
                    {endpoints.slice(0, 2).join(', ')}
                  </span>
                  {endpoints.length > 2 && (
                    <span
                      className='text-muted-foreground shrink-0'
                      title={endpoints.slice(2).join(', ')}
                    >
                      +{endpoints.length - 2}
                    </span>
                  )}
                </dd>
              </div>
            )}
          </dl>
        )}
      </CardContent>
      <CardFooter className='mt-auto border-0 bg-transparent pt-0'>
        <ModelPerfBadge
          perf={props.perf}
          className='border-border/60 border-t pt-2'
        >
          <Button
            variant='ghost'
            size='sm'
            onClick={() => props.onClick(props.model.model_name || '')}
          >
            {t('Details')}
            <ChevronRight aria-hidden className='size-3.5' />
          </Button>
        </ModelPerfBadge>
      </CardFooter>
    </Card>
  )
})
