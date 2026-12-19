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
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { pricingGroupLabel } from '../lib/group-labels'
import { getSummaryGroupPrice } from '../lib/group-prices'
import { formatListedGroupPrice } from '../lib/price'
import type { GroupImagePrice, PricingModel } from '../types'

type GroupImagePricesProps = {
  model: PricingModel
  groups: string[]
  headerClassName?: string
  showRechargePrice?: boolean
  priceRate?: number
  usdExchangeRate?: number
}

/** An image price is the same option in every group it is listed in. */
function imagePriceId(price: GroupImagePrice): string {
  return [price.edits ? 'edits' : '', price.over_pixels ?? '', price.key ?? '']
    .map(String)
    .join('#')
}

/**
 * The keyed prices of a model priced per image, one row per image option and
 * one column per group: the price of each image of a request that selects the
 * option, or the amount added to each image over a pixel count.
 */
export function GroupImagePrices(props: GroupImagePricesProps) {
  const { t, i18n } = useTranslation()
  const options = getSummaryGroupPrice(props.model)?.image_prices ?? []
  if (options.length === 0) return null
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  const optionLabel = (price: GroupImagePrice) => {
    const parts = price.edits ? [t('Image edits')] : []
    if (price.key) parts.push(price.key.split('+').join(' + '))
    if (price.over_pixels != null) {
      parts.push(
        t('Over {{pixels}} pixels, added per image', {
          pixels: formatNumber(price.over_pixels, locale),
        })
      )
    }
    return parts.join(' · ')
  }
  const groupPrice = (group: string, option: GroupImagePrice) => {
    const id = imagePriceId(option)
    const price = props.model.group_prices?.[group]?.image_prices?.find(
      (candidate) => imagePriceId(candidate) === id
    )
    if (!price) return '-'
    return formatListedGroupPrice(
      price.per_image,
      props.showRechargePrice,
      props.priceRate,
      props.usdExchangeRate
    )
  }

  return (
    <StaticDataTable
      className='-mx-4 mt-3 rounded-none border-0 sm:mx-0'
      tableClassName='text-sm'
      headerRowClassName='hover:bg-transparent'
      data={options}
      getRowKey={imagePriceId}
      columns={[
        {
          id: 'option',
          header: t('Image option'),
          className: props.headerClassName,
          cellClassName: 'py-2.5 font-mono text-xs',
          cell: optionLabel,
        },
        ...props.groups.map((group) => ({
          id: group,
          header: (
            <GroupBadge
              group={group}
              label={pricingGroupLabel(
                group,
                props.model.group_labels,
                i18n.language
              )}
              size='sm'
            />
          ),
          className: `${props.headerClassName ?? ''} text-end`,
          cellClassName: 'py-2.5 text-end font-mono',
          cell: (option: GroupImagePrice) => groupPrice(group, option),
        })),
      ]}
    />
  )
}
