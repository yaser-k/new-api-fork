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
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ModelDetailsApi } from '../components/model-details-api'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const endpointMap = {
  gemini: { path: '/v1beta/models/{model}:generateContent', method: 'POST' },
}

const url = `${window.location.origin}/v1beta/models/example-model:generateContent`

const plain = {
  id: 1,
  model_name: 'example-model',
  quota_type: 0,
  enable_groups: ['standard'],
  supported_endpoint_types: ['gemini'],
} as unknown as PricingModel

const withExample = {
  ...plain,
  endpoint_examples: { gemini: { temperature: 0.2 } },
} as unknown as PricingModel

const models: [string, PricingModel][] = [
  ['without example members', plain],
  ['with example members', withExample],
]
const languages = ['cURL', 'Python', 'TypeScript', 'JavaScript']
const cases = models.flatMap(([title, model]) =>
  languages.map((language) => [language, title, model] as const)
)

// The sample as a reader takes it from the page, with the copy button.
async function copiedSample(model: PricingModel, language: string) {
  const user = userEvent.setup()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsApi model={model} endpointMap={endpointMap} />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('tab', { name: language }))
  await user.click(screen.getByRole('button', { name: 'Copy code' }))
  return navigator.clipboard.readText()
}

afterEach(() => {
  cleanup()
})

describe('the sample of a Gemini request', () => {
  it.each(cases)(
    'in %s %s goes to the address of the page and nowhere else',
    async (language, _title, model) => {
      const sample = await copiedSample(model, language)

      expect(sample).toContain(url)
      expect(sample.match(/https?:\/\/[^\s'"`]+/g)).toEqual([url])
    }
  )

  it.each(cases)(
    'in %s %s is a plain HTTP request',
    async (language, _title, model) => {
      const sample = await copiedSample(model, language)

      const imports = sample
        .split('\n')
        .filter((line) => /^(import|from)\s/.test(line))
      expect(imports).toEqual(language === 'Python' ? ['import requests'] : [])
    }
  )

  it.each(cases)(
    'in %s %s reads the key where it is expanded',
    async (language, _title, model) => {
      const sample = await copiedSample(model, language)

      expect(sample).not.toMatch(/'[^'\n]*\$[A-Za-z_][^'\n]*'/)
      expect(sample).not.toContain('?key=')
    }
  )

  it.each([
    ['cURL', '  -H "x-goog-api-key: $NEW_API_KEY" \\'],
    ['Python', '    headers={"x-goog-api-key": "<YOUR_API_KEY>"},'],
    ['TypeScript', "    'x-goog-api-key': process.env.NEW_API_KEY!,"],
    ['JavaScript', "    'x-goog-api-key': process.env.NEW_API_KEY,"],
  ])('in %s passes the key in a header', async (language, line) => {
    const sample = await copiedSample(plain, language)

    expect(sample.split('\n')).toContain(line)
  })
})
