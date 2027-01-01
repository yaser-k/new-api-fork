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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { getPricing } from '../api'
import { ModelDetails } from '../components/model-details'
import { Pricing } from '../index'
import type { PricingData, PricingModel } from '../types'

vi.mock('../api', () => ({ getPricing: vi.fn() }))

vi.mock('@/features/performance-metrics/api', () => ({
  getPerfMetricsSummary: async () => ({
    success: true,
    data: { models: [], recent_success_series: {} },
  }),
}))

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: React.ReactNode }) => (
    <div>{props.children}</div>
  ),
}))

const soldModel: PricingModel = {
  id: 1,
  model_name: 'example-model',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 2,
  enable_groups: ['default'],
}

function answer(models: PricingModel[]): PricingData {
  return {
    success: true,
    data: models,
    vendors: [],
    group_ratio: { default: 1 },
    usable_group: { default: 'Default' },
    supported_endpoint: {},
    auto_groups: [],
  } as unknown as PricingData
}

function renderAt(url: string) {
  const root = createRootRoute({ component: Outlet })
  const pricingRoute = createRoute({
    getParentRoute: () => root,
    path: 'pricing',
    component: Outlet,
  })
  const list = createRoute({
    getParentRoute: () => pricingRoute,
    path: '/',
    component: Pricing,
  })
  const details = createRoute({
    getParentRoute: () => pricingRoute,
    path: '$modelId/',
    component: ModelDetails,
  })
  const router = createRouter({
    routeTree: root.addChildren([pricingRoute.addChildren([list, details])]),
    history: createMemoryHistory({ initialEntries: [url] }),
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.mocked(getPricing).mockReset()
})

describe('the page of a model', () => {
  it('says that the list could not be loaded when its read fails, not that the model does not exist', async () => {
    vi.mocked(getPricing).mockRejectedValue(new Error('Network Error'))

    renderAt('/pricing/example-model')

    expect(
      await screen.findByText('The model list could not be loaded.')
    ).toBeVisible()
    expect(screen.queryByText('Model not found')).not.toBeInTheDocument()
    expect(
      screen.queryByText("The model you're looking for doesn't exist.")
    ).not.toBeInTheDocument()
  })

  it('reads the list again from the error state and then judges the model by the answer', async () => {
    const user = userEvent.setup()
    vi.mocked(getPricing)
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockResolvedValue(answer([]))
    renderAt('/pricing/example-model')

    await user.click(await screen.findByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('Model not found')).toBeVisible()
    expect(
      screen.queryByText('The model list could not be loaded.')
    ).not.toBeInTheDocument()
    expect(getPricing).toHaveBeenCalledTimes(2)
  })
})

describe('the list of models', () => {
  it('says that the list could not be loaded when its read fails, not that the site has no models', async () => {
    vi.mocked(getPricing).mockRejectedValue(new Error('Network Error'))

    renderAt('/pricing')

    expect(
      await screen.findByText('The model list could not be loaded.')
    ).toBeVisible()
    expect(
      screen.queryByText(/This site currently has/)
    ).not.toBeInTheDocument()
    expect(screen.queryByText('No models found')).not.toBeInTheDocument()
  })

  it('reads the list again from the error state and shows the models of the answer', async () => {
    const user = userEvent.setup()
    vi.mocked(getPricing)
      .mockRejectedValueOnce(new Error('Network Error'))
      .mockResolvedValue(answer([soldModel]))
    renderAt('/pricing')

    await user.click(await screen.findByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('example-model')).toBeVisible()
    expect(
      screen.queryByText('The model list could not be loaded.')
    ).not.toBeInTheDocument()
  })
})
