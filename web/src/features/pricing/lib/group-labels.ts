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
import type { GroupLabels } from '../types'

/**
 * The display name the operator gave a group, in the interface language, else
 * in English; undefined when it has neither, so the caller shows the group key.
 */
export function pricingGroupLabel(
  group: string,
  labels: GroupLabels | undefined,
  language: string
): string | undefined {
  const groupLabels = labels?.[group]
  return groupLabels?.[language] || groupLabels?.en || undefined
}

/**
 * What the operator says about a group's prices, in the interface language,
 * else in English; undefined when it has neither.
 */
export function pricingGroupNote(
  group: string | undefined,
  notes: GroupLabels | undefined,
  language: string
): string | undefined {
  const groupNotes = group ? notes?.[group] : undefined
  return groupNotes?.[language]?.trim() || groupNotes?.en?.trim() || undefined
}
