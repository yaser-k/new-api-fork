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
import { z } from 'zod'

export const BUYER_NAME_PART_MAX_LENGTH = 50

/** The message the account answers with when it refuses a name. */
export const BUYER_NAME_REFUSED =
  'First and last name must each be 1 to 50 characters'

// Control and invisible formatting characters, apart from the two joiners
// that some scripts write names with.
const HIDDEN_CHARACTER = /(?![\u200c\u200d])[\p{Cc}\p{Cf}\p{Co}\p{Cs}]/u

/** One part of a name, as the account accepts it. */
const buyerNamePartSchema = z
  .string()
  .trim()
  .refine(
    (text) =>
      text.length > 0 &&
      [...text].length <= BUYER_NAME_PART_MAX_LENGTH &&
      /\p{L}/u.test(text) &&
      !HIDDEN_CHARACTER.test(text),
    { message: BUYER_NAME_REFUSED }
  )

export const buyerNameFormSchema = z.object({
  firstName: buyerNamePartSchema,
  lastName: buyerNamePartSchema,
})

export type BuyerName = z.infer<typeof buyerNameFormSchema>
