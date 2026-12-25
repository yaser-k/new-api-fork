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
import { useLayoutEffect, useRef, useState } from 'react'

/** Widths read from a top bar, in CSS pixels. */
export type HeaderWidths = {
  /** The box of the brand: the logo, the name and anything beside them. */
  brandBox: number
  /** What that box holds, none of it squeezed. */
  brandContent: number
  /** The gap between the brand and the links and controls. */
  gap: number
  /** The room the row leaves empty before the links and controls. */
  free: number
  /** The box of the links and controls. */
  groupBox: number
  /** What that box holds, as it is drawn now. */
  groupContent: number
  /** What its controls can still give up before a link is touched. */
  groupSlack: number
  /** The whole row of links. */
  links: number
  /** The place the links take now: the row itself, or the menu button. */
  linksPlace: number
}

export type HeaderFit = {
  /** The row of links does not fit: the menu button stands in for it. */
  collapsed: boolean
  /** The least width the brand needs to be drawn whole. */
  brandWidth: number
  /** The width the bar's content needs with the links in a row. */
  barWidth: number
}

/**
 * Whether a top bar can hold its links in a row.
 *
 * The room is what the brand's box does not use, what the row leaves empty
 * and what the controls can give up, less what sticks out and what the row
 * of links would add to the place it has now. A row in place is forgiven
 * half a pixel and a collapsed bar opens again only once the row fits
 * outright, so a width on the edge does not flip it back and forth.
 */
export function fitHeader(widths: HeaderWidths, collapsed: boolean): HeaderFit {
  const linksExtra = widths.links - widths.linksPlace
  const room =
    widths.brandBox -
    widths.brandContent +
    widths.free +
    widths.groupBox -
    widths.groupContent +
    widths.groupSlack -
    linksExtra
  return {
    collapsed: collapsed ? room < 0 : room < -0.5,
    brandWidth: Math.ceil(widths.brandContent),
    barWidth: Math.ceil(
      widths.brandContent + widths.gap + widths.groupContent + linksExtra
    ),
  }
}

/** The width spanned by the children of `box` that take room in it. */
function contentWidth(box: Element): number {
  let start = Infinity
  let end = -Infinity
  for (const child of box.children) {
    const rect = child.getBoundingClientRect()
    if (rect.width === 0) continue
    const position = getComputedStyle(child).position
    if (position === 'absolute' || position === 'fixed') continue
    start = Math.min(start, rect.left)
    end = Math.max(end, rect.right)
  }
  return end > start ? end - start : 0
}

/** The room left empty between `box` and the box before it, beyond `gap`. */
function roomBefore(box: Element, gap: number): number {
  const before = box.previousElementSibling
  if (!before) return 0
  const first = before.getBoundingClientRect()
  const second = box.getBoundingClientRect()
  const apart =
    Math.max(first.left, second.left) - Math.min(first.right, second.right)
  return Math.max(0, apart - gap)
}

/** What the children of `box` that may shrink still hold above their least width. */
function shrinkRoom(box: Element): number {
  let room = 0
  for (const child of box.children) {
    const style = getComputedStyle(child)
    const least = Number.parseFloat(style.minWidth)
    if (Number.parseFloat(style.flexShrink) > 0 && !Number.isNaN(least)) {
      room += Math.max(0, child.getBoundingClientRect().width - least)
    }
  }
  return room
}

const WHOLE: HeaderFit = { collapsed: false, brandWidth: 0, barWidth: 0 }

type PartRef = (element: HTMLElement | null) => void

/** Ref callbacks for the parts of the bar that are measured. */
export type HeaderPartRefs = {
  /**
   * The brand's box. It takes the room left over while the links are in a
   * row, and only what it holds while they are in the menu, so that what it
   * holds is the same in both states.
   */
  brandRef: PartRef
  /** The box of the links and controls. */
  groupRef: PartRef
  /** The row of links. It stays in the page while collapsed, unseen. */
  linksRef: PartRef
  /** The place of the links in the bar: the row's own box or the menu button. */
  placeRef: PartRef
}

/**
 * Keeps a top bar whole on a wide screen: reads its widths after every render
 * and every change of size, and says when the row of links must give way to
 * the menu button. A bar that is not drawn in a row (a narrow screen, where
 * the styles already hide the links) is left as it is.
 */
export function useHeaderFit(): HeaderPartRefs & { fit: HeaderFit } {
  const parts = useRef<
    Record<'brand' | 'group' | 'links' | 'place', HTMLElement | null>
  >({ brand: null, group: null, links: null, place: null })
  const [partRefs] = useState<HeaderPartRefs>(() => ({
    brandRef: (element) => void (parts.current.brand = element),
    groupRef: (element) => void (parts.current.group = element),
    linksRef: (element) => void (parts.current.links = element),
    placeRef: (element) => void (parts.current.place = element),
  }))
  const [fit, setFit] = useState(WHOLE)

  useLayoutEffect(() => {
    const { brand, group, links, place } = parts.current
    const row = brand?.parentElement
    if (!brand || !group || !row) return

    const read = () => {
      if (group.getClientRects().length === 0) {
        if (fit.collapsed) setFit({ ...fit, collapsed: false })
        return
      }
      const linksWidth = links?.getBoundingClientRect().width ?? 0
      const gap = Number.parseFloat(getComputedStyle(row).columnGap) || 0
      const next = fitHeader(
        {
          brandBox: brand.getBoundingClientRect().width,
          brandContent: contentWidth(brand),
          gap,
          free: roomBefore(group, gap),
          groupBox: group.getBoundingClientRect().width,
          groupContent: contentWidth(group),
          groupSlack: shrinkRoom(group),
          links: linksWidth,
          linksPlace: place?.getBoundingClientRect().width ?? linksWidth,
        },
        fit.collapsed
      )
      if (
        next.collapsed !== fit.collapsed ||
        next.brandWidth !== fit.brandWidth ||
        next.barWidth !== fit.barWidth
      ) {
        setFit(next)
      }
    }

    read()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(read)
    // The row is the one box that still grows with the window while the
    // links are in the menu.
    observer.observe(row)
    observer.observe(brand)
    observer.observe(group)
    for (const child of brand.children) observer.observe(child)
    for (const child of group.children) observer.observe(child)
    if (links) observer.observe(links)
    return () => observer.disconnect()
  })

  return { fit, ...partRefs }
}
