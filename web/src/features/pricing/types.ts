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
// ----------------------------------------------------------------------------
// Pricing Types
// ----------------------------------------------------------------------------

export type PricingVendor = {
  id: number
  name: string
  icon?: string
  description?: string
}

export type BillingUsageUnit = 'second' | 'count' | 'token' | 'credit'

export type BillingUsageFieldSchema = {
  type?: 'number' | 'boolean'
  unit?: BillingUsageUnit
  unitLabel?: string | Record<string, string>
  enum?: string[]
  enumLabels?: Record<string, string | Record<string, string>>
  description?: string | Record<string, string>
}

export type BillingUsageSchema = Record<string, BillingUsageFieldSchema>

export type BillingUsageExample = {
  label: string
  facts: Record<string, string | number>
}

export type BillingPluginVariant = {
  plugin_key: string
  plugin_name: string
  icon?: string
  billing_expr: string
  billing_mode?: 'ratio' | 'tiered_expr'
  billing_usage_schema: BillingUsageSchema
  billing_usage_examples?: BillingUsageExample[]
}

/** Group display names by group, then by interface language code. */
export type GroupLabels = Record<string, Record<string, string>>

/**
 * Prices in USD before currency and recharge conversion, with the group's
 * ratio applied: token prices per 1M tokens, per_request per request. A price
 * the pricing page does not show is absent.
 */
export type GroupPriceValues = {
  input?: number
  output?: number
  cache_read?: number
  cache_write?: number
  cache_write_1h?: number
  cache_write_12h?: number
  image?: number
  image_cache_read?: number
  image_output?: number
  audio_input?: number
  audio_output?: number
  per_request?: number
  /** per_request is charged for each generated image. */
  per_image?: boolean
}

/** One tier of an expression price, in expression order. */
export type GroupPriceTier = GroupPriceValues & {
  /** The tier's condition; absent on the tier of every other request. */
  condition?: string
  conditions?: {
    var: 'p' | 'c' | 'len'
    op: '<' | '<=' | '>' | '>='
    value: number
  }[]
  /** The tier applies when each condition evaluates to `matches`. */
  time_conditions?: { condition: string; matches: boolean }[]
}

type LocalizedLabel = string | Record<string, string>

/**
 * One tier of a price by plugin task usage: the usage values that select it,
 * a price per task and a price per unit of each usage quantity, per 1M tokens
 * for a token quantity. Labels are the plugin's own; the usage schema is not
 * sent.
 */
export type GroupPriceTaskTier = {
  conditions?: {
    field: string
    value: string
    boolean?: boolean
    field_label?: LocalizedLabel
    value_label?: LocalizedLabel
  }[]
  constant?: number
  unit_prices: {
    field: string
    price: number
    unit: BillingUsageUnit
    label?: LocalizedLabel
    unit_label?: LocalizedLabel
  }[]
}

/**
 * A keyed price of a model priced per image: the price of each image of a
 * request that selects `key`, or, with `over_pixels`, the amount added to
 * each image of more than that many pixels. `edits` marks the edits route;
 * its entry without a key is its price for a request that selects none.
 */
export type GroupImagePrice = {
  key?: string
  over_pixels?: number
  edits?: boolean
  per_image: number
}

/**
 * A model's price in one group. The top-level prices head the model card;
 * `special` marks an expression whose prices cannot be listed, `task_usage`
 * prices that depend on plugin task usage, listed in `task_tiers` when they
 * can be. `image_prices` are the keyed prices beside a price per image.
 */
export type GroupPrice = GroupPriceValues & {
  tiers?: GroupPriceTier[]
  task_tiers?: GroupPriceTaskTier[]
  image_prices?: GroupImagePrice[]
  request_rules?: { condition: string; multiplier: number }[]
  special?: boolean
  task_usage?: boolean
}

/**
 * The members of a request body, besides the model and the input, that the
 * sample of an endpoint type shows for one model.
 */
export type EndpointExample = Record<string, string | number | boolean>

export type PricingModel = {
  billing_plugin_variants?: BillingPluginVariant[]
  // Requests outside the plugin variants still pay the model-level price.
  ordinary_pricing?: boolean
  id: number
  model_name: string
  description?: string
  icon?: string
  vendor_id?: number
  vendor_name?: string
  vendor_icon?: string
  vendor_description?: string
  quota_type: number
  /** Ratios and expressions reach administrators only; see group_prices. */
  model_ratio?: number
  completion_ratio?: number
  model_price?: number
  cache_ratio?: number | null
  create_cache_ratio?: number | null
  image_ratio?: number | null
  audio_ratio?: number | null
  audio_completion_ratio?: number | null
  enable_groups: string[]
  tags?: string
  supported_endpoint_types?: string[]
  /** The examples of the model's row, by endpoint type; most rows have none. */
  endpoint_examples?: Record<string, EndpointExample>
  key?: string
  group_ratio?: Record<string, number>
  /** Groups the viewer may use; absent when the server does not send them. */
  own_groups?: string[]
  /** The viewer's own user group, which heads the model when it lists it. */
  viewer_group?: string
  /** Display names of the listed groups; older servers omit them. */
  group_labels?: GroupLabels
  /** Each listed group's prices, sent instead of ratios below administrator. */
  group_prices?: Record<string, GroupPrice>
  /** The group whose prices head the model when no group is chosen. */
  headline_group?: string
  /** Filed under task billing, as a plugin usage schema files a model. */
  task_billing?: boolean
  /** Billing mode (e.g. "tiered_expr") used to flag dynamic pricing */
  billing_mode?: string
  /** Raw expression describing dynamic / tiered billing */
  billing_expr?: string
  /** Task-plugin usage facts and their billing units. */
  billing_usage_schema?: BillingUsageSchema
  /** Display-only labeled usage vectors for pricing examples. */
  billing_usage_examples?: BillingUsageExample[]
  /** Pricing version returned by backend, useful for cache busting */
  pricing_version?: string
  /**
   * Optional model metadata fields reserved for backend-provided catalog data.
   * Keep them data-driven; do not synthesize display values on the client.
   */
  context_length?: number
  max_output_tokens?: number
  knowledge_cutoff?: string
  release_date?: string
  parameter_count?: string
  input_modalities?: Modality[]
  output_modalities?: Modality[]
  capabilities?: ModelCapability[]
  /** Set on the entry of a retired model: it has no price and cannot be called */
  retired?: RetiredModel
}

/** Input/output modalities supported by a model. */
export type Modality = 'text' | 'image' | 'audio' | 'video' | 'file'

/** Functional capabilities a model exposes. */
export type ModelCapability =
  | 'function_calling'
  | 'streaming'
  | 'vision'
  | 'json_mode'
  | 'structured_output'
  | 'reasoning'
  | 'tools'
  | 'system_prompt'
  | 'web_search'
  | 'code_interpreter'
  | 'caching'
  | 'embeddings'

/** Model names in each server-ordered sort; unlisted models follow by name. */
export type ModelOrder = Record<'recommended' | 'requests' | 'tokens', string[]>

/** A model the operator retired: it can no longer be called. */
export type RetiredModel = {
  model_name: string
  /** Retirement date, YYYY-MM-DD */
  retired_at: string
  /** Empty when the model was retired with no successor */
  successor: string
  notice_url?: string
  note?: string
}

export type PricingData = {
  success: boolean
  message?: string
  data: PricingModel[]
  vendors: PricingVendor[]
  /** Sent to administrators only. */
  group_ratio?: Record<string, number>
  usable_group: Record<string, { desc: string; ratio: number }>
  /** The groups of usable_group the viewer may use; older servers omit it. */
  own_groups?: string[]
  /**
   * The group of usable_group the viewer's requests are made in: a signed-in
   * viewer's user group, a visitor's the group a new account is created in.
   * Empty when it is not listed; older servers omit it.
   */
  viewer_group?: string
  /** Display names of the groups in usable_group; older servers omit it. */
  group_labels?: GroupLabels
  /** What the operator says about a listed group's prices, by language. */
  group_notes?: GroupLabels
  supported_endpoint: Record<string, string>
  auto_groups: string[]
  model_order?: ModelOrder
  /** Newest retirement first; absent when no model is retired */
  retired_models?: RetiredModel[]
}

export type TokenUnit = 'M' | 'K'
export type PriceType =
  | 'input'
  | 'output'
  | 'cache'
  | 'create_cache'
  | 'image'
  | 'audio_input'
  | 'audio_output'
export type QuotaType = 0 | 1 // 0: token-based, 1: per-request
