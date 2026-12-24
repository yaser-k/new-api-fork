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
import { FILTER_ALL } from '../constants'
import type {
  BillingUsageSchema,
  GroupPrice,
  GroupPriceTier,
  GroupPriceValues,
  PriceType,
  PricingModel,
} from '../types'
import {
  BILLING_PRICING_VARS,
  requestRuleGroupsFromTrace,
  tryParseRequestRuleExpr,
  type ParsedTaskTier,
  type ParsedTier,
  type RequestRuleGroup,
} from './billing-expr'
import { compileBillingExpression } from './billing-expression/parser'
import { evaluateBillingCondition } from './billing-expression/runtime'
import { withoutUnbilledTaskPrices } from './task-matrix-display'

// ----------------------------------------------------------------------------
// Group prices
//
// Viewers below administrator receive each listed group's prices instead of
// the ratios and expressions behind them. The prices come with the group's
// ratio applied, so they are shown as they are, at group ratio 1.
// ----------------------------------------------------------------------------

/** Whether the row carries prices per group instead of ratios. */
export function hasGroupPrices(model: PricingModel): boolean {
  return model.group_prices != null && model.model_ratio == null
}

/**
 * The prices a summary of the model shows: those of the chosen group when the
 * model lists it, then those of the viewer's own user group when the model
 * lists it, otherwise those of the group the server heads it with.
 */
export function getSummaryGroupPrice(
  model: PricingModel,
  selectedGroup?: string
): GroupPrice | undefined {
  const enableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []
  let group = model.headline_group
  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    enableGroups.includes(selectedGroup)
  ) {
    group = selectedGroup
  } else if (model.viewer_group && enableGroups.includes(model.viewer_group)) {
    group = model.viewer_group
  }
  return group ? model.group_prices?.[group] : undefined
}

/**
 * The model card lists a cached price only for a model with a cache ratio. A
 * row priced per group is sent no ratios, so when its prices hold a cache
 * price this gives it the ratio those prices show: cache price over input
 * price, or 0 without an input price. Its prices are still read from
 * group_prices; the ratio only says that there is a cache price.
 */
export function withGroupCacheRatio(
  model: PricingModel,
  selectedGroup?: string
): PricingModel {
  if (!hasGroupPrices(model)) return model
  const price = getSummaryGroupPrice(model, selectedGroup)
  if (price?.cache_read == null) return model
  const input = price.input ?? 0
  return { ...model, cache_ratio: input > 0 ? price.cache_read / input : 0 }
}

const TOKEN_PRICE_KEYS: Record<PriceType, keyof GroupPriceValues> = {
  input: 'input',
  output: 'output',
  cache: 'cache_read',
  create_cache: 'cache_write',
  image: 'image',
  audio_input: 'audio_input',
  audio_output: 'audio_output',
}

// The group price of each expression variable that prices a tier.
const TIER_PRICE_KEYS: Record<string, keyof GroupPriceValues> = {
  p: 'input',
  c: 'output',
  cr: 'cache_read',
  cc: 'cache_write',
  cc1h: 'cache_write_1h',
  cc12h: 'cache_write_12h',
  img: 'image',
  img_cr: 'image_cache_read',
  img_o: 'image_output',
  ai: 'audio_input',
  ao: 'audio_output',
}

function priceValue(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value)
    ? value
    : Number.NaN
}

/** A token price in USD per 1M tokens; NaN when there is none. */
export function groupTokenPrice(
  price: GroupPrice | undefined,
  type: PriceType
): number {
  return priceValue(price?.[TOKEN_PRICE_KEYS[type]])
}

/** A price in USD per request; NaN when there is none. */
export function groupRequestPrice(price: GroupPrice | undefined): number {
  return priceValue(price?.per_request)
}

function parsedTier(tier: GroupPriceTier): ParsedTier {
  const conditions = tier.conditions ?? []
  // The tier parser names a tier with only token conditions by them alone.
  const conditionsText = conditions
    .map((condition) => `${condition.var} ${condition.op} ${condition.value}`)
    .join(' && ')
  const parsed: ParsedTier = {
    label: '',
    ...(tier.per_image ? { imageCount: true } : {}),
    conditions,
    ...(tier.per_request != null
      ? { billingUnit: 'request' as const, fixedPrice: tier.per_request }
      : {}),
    ...(tier.condition && tier.condition !== conditionsText
      ? { conditionText: tier.condition }
      : {}),
  }
  for (const variable of BILLING_PRICING_VARS) {
    const value = tier[TIER_PRICE_KEYS[variable.key]]
    if (variable.field && typeof value === 'number') {
      parsed[variable.field] = value
    }
  }
  return parsed
}

/** Whether a price by plugin task usage comes with its tiers. */
export function hasGroupTaskTiers(price: GroupPrice | undefined): boolean {
  return Boolean(price?.task_tiers?.length)
}

/**
 * The tiers of an expression price, as the tier parser reads an expression,
 * or those of a price by plugin task usage, as the task tier reader reads
 * one.
 */
export function groupPriceTiers(
  price: GroupPrice | undefined
): (ParsedTier | ParsedTaskTier)[] {
  if (price?.task_tiers?.length) {
    return withoutUnbilledTaskPrices(
      price.task_tiers.map((tier) => ({
        // Tier names are internal; tiers are named by their conditions.
        label: '',
        conditions: (tier.conditions ?? []).map((condition) => ({
          field: condition.field,
          value: condition.value,
        })),
        constant: tier.constant ?? 0,
        unitPrices: Object.fromEntries(
          tier.unit_prices.map((unitPrice) => [
            unitPrice.field,
            unitPrice.price,
          ])
        ),
      }))
    )
  }
  return (price?.tiers ?? []).map(parsedTier)
}

/**
 * The usage fields a price's task tiers are labelled by, shaped as the usage
 * schema the task price display reads: the quantities the tiers bill and the
 * values they are selected by. An enum lists only those values, so the
 * display never names a fallback tier by the values it leaves.
 */
export function groupTaskUsageSchema(
  price: GroupPrice | undefined
): BillingUsageSchema {
  const schema: BillingUsageSchema = {}
  for (const tier of price?.task_tiers ?? []) {
    for (const unitPrice of tier.unit_prices) {
      schema[unitPrice.field] ??= {
        type: 'number',
        unit: unitPrice.unit,
        ...(unitPrice.label ? { description: unitPrice.label } : {}),
        ...(unitPrice.unit_label ? { unitLabel: unitPrice.unit_label } : {}),
      }
    }
    for (const condition of tier.conditions ?? []) {
      if (condition.boolean) {
        schema[condition.field] ??= {
          type: 'boolean',
          ...(condition.field_label
            ? { description: condition.field_label }
            : {}),
        }
        continue
      }
      const definition = (schema[condition.field] ??= {
        enum: [],
        enumLabels: {},
        ...(condition.field_label
          ? { description: condition.field_label }
          : {}),
      })
      if (definition.enum?.includes(condition.value)) continue
      definition.enum = [...(definition.enum ?? []), condition.value]
      if (condition.value_label) {
        definition.enumLabels = {
          ...definition.enumLabels,
          [condition.value]: condition.value_label,
        }
      }
    }
  }
  return schema
}

function tierInEffect(tier: GroupPriceTier, now: Date): boolean {
  return (tier.time_conditions ?? []).every(({ condition, matches }) => {
    const compiled = compileBillingExpression(condition)
    return (
      compiled.status === 'ready' &&
      evaluateBillingCondition(compiled, compiled.ast, now) === matches
    )
  })
}

/**
 * The tiers in effect at a time, when they depend on the time; otherwise
 * null.
 */
export function currentGroupPriceTiers(
  price: GroupPrice | undefined,
  now: Date
): ParsedTier[] | null {
  const tiers = price?.tiers ?? []
  if (!tiers.some((tier) => tier.time_conditions?.length)) return null
  return tiers.filter((tier) => tierInEffect(tier, now)).map(parsedTier)
}

/** A time condition of the summary's tiers, for the billing clock to watch. */
export function groupPriceTimeCondition(
  model: PricingModel
): string | undefined {
  return getSummaryGroupPrice(model)?.tiers?.find(
    (tier) => tier.time_conditions?.length
  )?.time_conditions?.[0].condition
}

/** The request multipliers, as they are read from an expression. */
export function groupPriceRuleGroups(
  price: GroupPrice | undefined
): RequestRuleGroup[] {
  return (price?.request_rules ?? []).map(
    (rule) =>
      tryParseRequestRuleExpr(
        `(${rule.condition} ? ${rule.multiplier} : 1)`
      )?.[0] ??
      requestRuleGroupsFromTrace([
        { cond: rule.condition, multiplier: rule.multiplier, matched: false },
      ])[0]
  )
}

/**
 * The lowest and highest keyed price per image of a group, surcharges left
 * out; undefined when it lists none.
 */
export function groupImagePriceRange(
  price: GroupPrice | undefined
): { min: number; max: number } | undefined {
  const prices = (price?.image_prices ?? [])
    .filter((imagePrice) => imagePrice.over_pixels == null)
    .map((imagePrice) => imagePrice.per_image)
  if (prices.length === 0) return undefined
  return { min: Math.min(...prices), max: Math.max(...prices) }
}
