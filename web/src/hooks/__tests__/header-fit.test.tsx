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
import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { fitHeader, useHeaderFit, type HeaderWidths } from '../use-header-fit'

// A bar 1000 wide: a brand of 80 in a box of 200, and links and controls that
// fill their box of 700, 500 of it the row of links.
const ROOMY: HeaderWidths = {
  brandBox: 200,
  brandContent: 80,
  gap: 8,
  free: 0,
  groupBox: 700,
  groupContent: 700,
  groupSlack: 0,
  links: 500,
  linksPlace: 500,
}

describe('whether a top bar holds its links in a row', () => {
  test('a bar with room beside the brand keeps the row', () => {
    expect(fitHeader(ROOMY, false).collapsed).toBe(false)
  })

  test('links and controls that stick out of their box give the row up', () => {
    const widths = { ...ROOMY, brandBox: 80, groupBox: 640 }
    expect(fitHeader(widths, false).collapsed).toBe(true)
  })

  test('what sticks out is forgiven when the room beside the brand covers it', () => {
    const widths = { ...ROOMY, groupBox: 640 }
    expect(fitHeader(widths, false).collapsed).toBe(false)
  })

  test('what sticks out is forgiven when a control can still shrink by as much', () => {
    const widths = { ...ROOMY, brandBox: 80, groupBox: 640, groupSlack: 60 }
    expect(fitHeader(widths, false).collapsed).toBe(false)
  })

  // Collapsed, the menu button (28) stands where the row (500) was, so the
  // row would add 472. The brand's box holds the brand and no more, and the
  // room is what the row leaves empty.
  test('a collapsed bar stays collapsed while the row needs more than the room', () => {
    const widths = {
      ...ROOMY,
      brandBox: 80,
      free: 471,
      groupBox: 228,
      groupContent: 228,
      linksPlace: 28,
    }
    expect(fitHeader(widths, true).collapsed).toBe(true)
  })

  test('a collapsed bar opens once the room covers the row', () => {
    const widths = {
      ...ROOMY,
      brandBox: 80,
      free: 472,
      groupBox: 228,
      groupContent: 228,
      linksPlace: 28,
    }
    expect(fitHeader(widths, true).collapsed).toBe(false)
  })

  test('a width on the edge leaves the bar as it was, open or collapsed', () => {
    const open = { ...ROOMY, brandBox: 80, groupBox: 699.6 }
    const collapsed = {
      ...ROOMY,
      brandBox: 80,
      free: 471.6,
      groupBox: 228,
      groupContent: 228,
      linksPlace: 28,
    }
    expect(fitHeader(open, false).collapsed).toBe(false)
    expect(fitHeader(collapsed, true).collapsed).toBe(true)
  })

  test("room counts the same in the brand's box and beside it", () => {
    const collapsed = {
      ...ROOMY,
      groupBox: 228,
      groupContent: 228,
      linksPlace: 28,
    }
    const inBox = { ...collapsed, brandBox: 553 }
    const beside = { ...collapsed, brandBox: 80, free: 473 }
    expect(fitHeader(inBox, true).collapsed).toBe(false)
    expect(fitHeader(beside, true).collapsed).toBe(false)
  })

  test('the brand needs the width of what it holds, rounded up', () => {
    const widths = { ...ROOMY, brandContent: 79.2 }
    expect(fitHeader(widths, false).brandWidth).toBe(80)
  })

  test('the bar needs the brand, the gap, the group and what the row would add', () => {
    const collapsed = {
      ...ROOMY,
      groupBox: 228,
      groupContent: 228,
      linksPlace: 28,
    }
    expect(fitHeader(ROOMY, false).barWidth).toBe(788)
    expect(fitHeader(collapsed, true).barWidth).toBe(788)
  })
})

// jsdom lays nothing out, so each test gives the boxes their place: the left
// edge and the width of an element, by its test id.
type Box = { left: number; width: number }
let boxes: Record<string, Box> = {}
let resized: Array<() => void> = []
let watched: Element[] = []

function Bar() {
  const { fit, brandRef, groupRef, linksRef, placeRef } = useHeaderFit()
  return (
    <div style={{ columnGap: '8px' }}>
      <div ref={brandRef} data-testid='brand'>
        <span data-testid='name' />
      </div>
      <div ref={groupRef} data-testid='group'>
        <div ref={placeRef} data-testid='place'>
          <nav ref={linksRef} data-testid='links' />
        </div>
        <button
          type='button'
          data-testid='search'
          style={{ flexShrink: 1, minWidth: '32px' }}
        />
      </div>
      <output>
        {fit.collapsed ? 'menu' : 'row'} {fit.brandWidth} {fit.barWidth}
      </output>
    </div>
  )
}

function boxOf(element: Element): Box | undefined {
  return boxes[element.getAttribute('data-testid') ?? '']
}

function resize(next: Record<string, Box>) {
  boxes = next
  act(() => {
    for (const notify of resized) notify()
  })
}

// 1000 wide: brand box 0..200 holding a name of 80, group 300..1000 holding
// the links 300..800 and a search box 808..1000.
const WIDE: Record<string, Box> = {
  brand: { left: 0, width: 200 },
  name: { left: 0, width: 80 },
  group: { left: 300, width: 700 },
  place: { left: 300, width: 500 },
  links: { left: 300, width: 500 },
  search: { left: 808, width: 192 },
}

// 600 wide: the search box is down to its least width and the group still
// holds 28 more than its box, with no room left beside the name.
const NARROW: Record<string, Box> = {
  brand: { left: 0, width: 80 },
  name: { left: 0, width: 80 },
  group: { left: 88, width: 512 },
  place: { left: 88, width: 500 },
  links: { left: 88, width: 500 },
  search: { left: 596, width: 32 },
}

// 600 wide and collapsed: the menu button stands for the row, the search box
// is whole again, the brand's box holds the name and no more, and the rest
// of the row is empty.
const NARROW_COLLAPSED: Record<string, Box> = {
  brand: { left: 0, width: 80 },
  name: { left: 0, width: 80 },
  group: { left: 372, width: 228 },
  place: { left: 372, width: 28 },
  links: { left: 0, width: 500 },
  search: { left: 408, width: 192 },
}

describe('a top bar that reads its own widths', () => {
  beforeEach(() => {
    resized = []
    watched = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(notify: () => void) {
          resized.push(notify)
        }
        observe(element: Element) {
          watched.push(element)
        }
        disconnect() {}
      }
    )
    vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(
      function (this: Element) {
        const box = boxOf(this) ?? { left: 0, width: 0 }
        return new DOMRect(box.left, 0, box.width, box.width ? 32 : 0)
      }
    )
    vi.spyOn(Element.prototype, 'getClientRects').mockImplementation(function (
      this: Element
    ) {
      const rects = boxOf(this) ? [this.getBoundingClientRect()] : []
      return rects as unknown as DOMRectList
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  test('a bar that holds everything keeps the row and reports what it needs', () => {
    boxes = WIDE
    render(<Bar />)

    expect(screen.getByRole('status')).toHaveTextContent('row 80 788')
  })

  test('a bar whose links and controls stick out switches to the menu', () => {
    boxes = NARROW
    render(<Bar />)

    expect(screen.getByRole('status')).toHaveTextContent('menu 80')
  })

  test('a collapsed bar keeps the menu while the row would not fit', () => {
    boxes = NARROW
    render(<Bar />)

    resize(NARROW_COLLAPSED)

    expect(screen.getByRole('status')).toHaveTextContent('menu 80')
  })

  test('a collapsed bar returns to the row when the window grows enough', () => {
    boxes = NARROW
    render(<Bar />)
    resize(NARROW_COLLAPSED)

    resize({
      ...NARROW_COLLAPSED,
      group: { left: 472, width: 228 },
      place: { left: 472, width: 28 },
      search: { left: 508, width: 192 },
    })

    expect(screen.getByRole('status')).toHaveTextContent('row 80')
  })

  test('the bar watches its row, the one box that grows while the links are in the menu', () => {
    boxes = NARROW
    render(<Bar />)

    const brand = screen.getByTestId('brand')
    expect(watched).toContain(brand.parentElement)
    expect(watched).toContain(brand)
    expect(watched).toContain(screen.getByTestId('group'))
  })

  test('a search box that can still shrink keeps the row', () => {
    boxes = {
      ...NARROW,
      group: { left: 88, width: 560 },
      search: { left: 596, width: 72 },
    }
    render(<Bar />)

    expect(screen.getByRole('status')).toHaveTextContent('row 80')
  })

  test('a bar whose links the styles hide is never collapsed', () => {
    boxes = NARROW
    render(<Bar />)

    resize({ brand: NARROW.brand, name: NARROW.name })

    expect(screen.getByRole('status')).toHaveTextContent('row 80')
  })
})
