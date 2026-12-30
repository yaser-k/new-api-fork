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
import { EXCLUDED_GROUPS, FILTER_ALL, QUOTA_TYPE_VALUES } from '../constants'
import type { PricingModel } from '../types'

// ----------------------------------------------------------------------------
// Model Helper Utilities
// ----------------------------------------------------------------------------

/**
 * Get available groups for a model
 */
export function getAvailableGroups(
  model: PricingModel,
  usableGroup: Record<string, { desc: string; ratio: number }>
): string[] {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []

  return Object.keys(usableGroup)
    .filter((g) => !EXCLUDED_GROUPS.includes(g))
    .filter((g) => modelEnableGroups.includes(g))
}

/**
 * Read a configured group ratio while preserving valid zero ratios.
 */
export function getConfiguredGroupRatio(
  groupRatio: Record<string, number>,
  group: string
): number {
  const ratio = groupRatio[group]
  return typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 1
}

/**
 * Resolve the group whose prices head a model in the model square.
 *
 * When no specific group is selected, the model square shows the price of the
 * viewer's own user group when the model is in it, as the viewer's requests
 * are made there. Otherwise it shows the best price available to the viewer:
 * the lowest ratio among the model's groups that are the viewer's own. The
 * page may list groups the viewer cannot use, so those are left out; a model
 * in none of the viewer's groups, or a server that does not send own groups,
 * uses every group of the model. When a group filter is active, it shows that
 * group's price instead. A row priced per group names its headline group, as it
 * carries no ratios.
 */
export function getDisplayGroup(
  model: PricingModel,
  selectedGroup?: string
): string | undefined {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []
  const groupRatio = model.group_ratio || {}

  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    modelEnableGroups.includes(selectedGroup)
  ) {
    return selectedGroup
  }

  if (model.viewer_group && modelEnableGroups.includes(model.viewer_group)) {
    return model.viewer_group
  }

  if (model.headline_group) return model.headline_group

  const ownGroups = model.own_groups ?? []
  const ownEnableGroups = modelEnableGroups.filter((g) => ownGroups.includes(g))
  const headlineGroups =
    ownEnableGroups.length > 0 ? ownEnableGroups : modelEnableGroups

  let displayGroup = headlineGroups[0]
  let minRatio = Number.POSITIVE_INFINITY

  for (const group of headlineGroups) {
    const ratio = groupRatio[group]
    if (
      typeof ratio === 'number' &&
      Number.isFinite(ratio) &&
      ratio < minRatio
    ) {
      minRatio = ratio
      displayGroup = group
    }
  }

  return displayGroup
}

/** The ratio of the group whose prices head a model in the model square. */
export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  const group = getDisplayGroup(model, selectedGroup)
  return group ? getConfiguredGroupRatio(model.group_ratio || {}, group) : 1
}

/**
 * Replace model placeholder in endpoint path
 */
export function replaceModelInPath(path: string, modelName: string): string {
  return path.replaceAll('{model}', modelName)
}

/**
 * Check if model is token-based pricing
 */
export function isTokenBasedModel(model: PricingModel): boolean {
  return model.quota_type === QUOTA_TYPE_VALUES.TOKEN
}
