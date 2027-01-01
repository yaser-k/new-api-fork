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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { ModelDetailsApi } from '../components/model-details-api'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const model = {
  model_name: 'gpt-4.1',
  enable_groups: ['default'],
  supported_endpoint_types: ['openai'],
} as unknown as PricingModel

function renderApiTab(shown = model) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsApi
        model={shown}
        endpointMap={{
          openai: { path: '/v1/chat/completions' },
          'openai-video': { path: '/v1/videos' },
        }}
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  document.documentElement.removeAttribute('dir')
})

it('names only the limits a key can carry', () => {
  renderApiTab()

  expect(
    screen.getByText(
      'Generate tokens from the Tokens page; you can scope them to specific models, groups, and IPs.'
    )
  ).toBeVisible()
})

it('pushes the code language tabs to the inline end', () => {
  renderApiTab()

  const languageTabs = screen
    .getByRole('tab', { name: 'cURL' })
    .closest('[class*="ms-auto"], [class*="ml-auto"]')
  expect(languageTabs).toHaveClass('ms-auto')
  expect(languageTabs).not.toHaveClass('ml-auto')
})

it('keeps a video sample left to right in a right-to-left interface', () => {
  document.documentElement.setAttribute('dir', 'rtl')
  renderApiTab({ ...model, supported_endpoint_types: ['openai-video'] })

  const [sample] = screen.getAllByRole('textbox')
  expect(sample).toHaveTextContent('/v1/videos')
  expect(sample.closest('[dir]')).toHaveAttribute('dir', 'ltr')
})
