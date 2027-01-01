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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ModelDetailsApi } from '../components/model-details-api'
import type { PricingModel } from '../types'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const endpointMap = {
  openai: { path: '/v1/chat/completions', method: 'POST' },
  'openai-response': { path: '/v1/responses', method: 'POST' },
  anthropic: { path: '/v1/messages', method: 'POST' },
  gemini: { path: '/v1beta/models/{model}:generateContent', method: 'POST' },
  embeddings: { path: '/v1/embeddings', method: 'POST' },
  'image-generation': { path: '/v1/images/generations', method: 'POST' },
  'openai-video': { path: '/v1/videos', method: 'POST' },
}

const url = `${window.location.origin}/v1/videos`
const imageUrl = `${window.location.origin}/v1/images/generations`

function row(overrides: Record<string, unknown> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    enable_groups: ['standard'],
    supported_endpoint_types: ['openai-video'],
    ...overrides,
  } as unknown as PricingModel
}

function example(type: string, members: Record<string, unknown>): PricingModel {
  return row({
    supported_endpoint_types: [type],
    endpoint_examples: { [type]: members },
  })
}

const resolutionSchema = {
  seconds: { type: 'number', unit: 'second' },
  resolution: { enum: ['480P', '720P', '1080P', '4K'] },
}
const resolutionExpr =
  'u("resolution") == "720P" ? tier("a", u("seconds") * 0.1) : ' +
  'u("resolution") == "1080P" ? tier("b", u("seconds") * 0.2) : ' +
  'tier("c", u("seconds") * 0.4)'

// The same price as each reader receives it: an administrator the expression,
// everyone else the tiers of each group.
const resolutionRows: [string, PricingModel][] = [
  [
    'a visitor',
    row({
      headline_group: 'standard',
      group_prices: {
        standard: {
          task_usage: true,
          task_tiers: ['720P', '1080P', ''].map((value) => ({
            conditions: value ? [{ field: 'resolution', value }] : [],
            unit_prices: [{ field: 'seconds', price: 0.1, unit: 'second' }],
          })),
        },
      },
    }),
  ],
  [
    'an administrator',
    row({
      model_ratio: 0,
      billing_mode: 'tiered_expr',
      billing_expr: resolutionExpr,
      billing_usage_schema: resolutionSchema,
    }),
  ],
  [
    'an administrator, for a price kept per plugin',
    row({
      model_ratio: 0,
      billing_plugin_variants: [
        {
          plugin_key: 'example',
          plugin_name: 'Example',
          billing_expr: resolutionExpr,
          billing_usage_schema: resolutionSchema,
        },
      ],
    }),
  ],
]

function renderApiTab(model: PricingModel) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsApi model={model} endpointMap={endpointMap} />
    </QueryClientProvider>
  )
}

// The sample as a reader takes it from the page, with the copy button.
async function copiedSample(model: PricingModel, language: string) {
  const user = userEvent.setup()
  renderApiTab(model)
  await user.click(screen.getByRole('tab', { name: language }))
  await user.click(screen.getByRole('button', { name: 'Copy code' }))
  return navigator.clipboard.readText()
}

function parameters(model: PricingModel): Record<string, string> {
  renderApiTab(model)
  const [, ...rows] = screen.getAllByRole('row')
  return Object.fromEntries(
    rows.map((item) => {
      const [name, , range] = within(item).getAllByRole('cell')
      return [
        name.textContent ?? '',
        [...range.querySelectorAll('code')]
          .map((value) => value.textContent)
          .join(' '),
      ]
    })
  )
}

afterEach(() => {
  cleanup()
})

describe('the sample of a video model', () => {
  it.each([
    [
      'cURL',
      `video=$(curl -sS ${url} \\
  -H "Authorization: Bearer $NEW_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
       "model": "example-model",
       "prompt": "A paper boat drifts down a rainy street at dusk.",
       "seconds": "8"
     }')
url="${url}/$(printf '%s' "$video" | jq -r '.id')"

while printf '%s' "$video" |
  jq -e '.status | . != null and . != "completed" and . != "failed"' > /dev/null
do
  sleep 5
  video=$(curl -sS "$url" -H "Authorization: Bearer $NEW_API_KEY")
done

if [ "$(printf '%s' "$video" | jq -r '.status')" = "completed" ]; then
  curl -fsS "$url/content" \\
    -H "Authorization: Bearer $NEW_API_KEY" \\
    -o video.mp4
else
  printf '%s' "$video" | jq '.error // .' >&2
  false
fi`,
    ],
    [
      'Python',
      `import time

import requests

url = "${url}"
headers = {"Authorization": "Bearer <YOUR_API_KEY>"}

video = requests.post(
    url,
    headers=headers,
    json={
        "model": "example-model",
        "prompt": "A paper boat drifts down a rainy street at dusk.",
        "seconds": "8",
    },
).json()

while video.get("status") not in (None, "completed", "failed"):
    time.sleep(5)
    video = requests.get(f"{url}/{video['id']}", headers=headers).json()

if video.get("status") != "completed":
    raise RuntimeError(video.get("error") or video)

content = requests.get(f"{url}/{video['id']}/content", headers=headers)
content.raise_for_status()
with open("video.mp4", "wb") as file:
    file.write(content.content)`,
    ],
    [
      'TypeScript',
      `import { writeFile } from 'node:fs/promises'

type Video = { id: string; status?: string; error?: unknown }

const url = '${url}'
const headers = {
  Authorization: \`Bearer \${process.env.NEW_API_KEY}\`,
  'Content-Type': 'application/json',
}

let response = await fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify({
    model: 'example-model',
    prompt: 'A paper boat drifts down a rainy street at dusk.',
    seconds: '8',
  }),
})
let video = (await response.json()) as Video

while (video.status && !['completed', 'failed'].includes(video.status)) {
  await new Promise((resolve) => setTimeout(resolve, 5000))
  response = await fetch(\`\${url}/\${video.id}\`, { headers })
  video = (await response.json()) as Video
}

if (video.status !== 'completed') {
  throw new Error(JSON.stringify(video.error ?? video))
}

response = await fetch(\`\${url}/\${video.id}/content\`, { headers })
if (!response.ok) throw new Error(await response.text())
await writeFile('video.mp4', Buffer.from(await response.arrayBuffer()))`,
    ],
    [
      'JavaScript',
      `import { writeFile } from 'node:fs/promises'

const url = '${url}'
const headers = {
  Authorization: \`Bearer \${process.env.NEW_API_KEY}\`,
  'Content-Type': 'application/json',
}

let response = await fetch(url, {
  method: 'POST',
  headers,
  body: JSON.stringify({
    model: 'example-model',
    prompt: 'A paper boat drifts down a rainy street at dusk.',
    seconds: '8',
  }),
})
let video = await response.json()

while (video.status && !['completed', 'failed'].includes(video.status)) {
  await new Promise((resolve) => setTimeout(resolve, 5000))
  response = await fetch(\`\${url}/\${video.id}\`, { headers })
  video = await response.json()
}

if (video.status !== 'completed') {
  throw new Error(JSON.stringify(video.error ?? video))
}

response = await fetch(\`\${url}/\${video.id}/content\`, { headers })
if (!response.ok) throw new Error(await response.text())
await writeFile('video.mp4', Buffer.from(await response.arrayBuffer()))`,
    ],
  ])(
    'sends the request, asks for its status and saves the file in %s',
    async (language, expected) => {
      expect(await copiedSample(row(), language)).toBe(expected)
    }
  )

  it.each(resolutionRows)(
    'names the first resolution of the price tiers for %s',
    async (_reader, model) => {
      const user = userEvent.setup()
      renderApiTab(model)
      for (const [language, member] of [
        ['cURL', '"seconds": "8",\n       "resolution": "720P"\n     }'],
        [
          'Python',
          '"seconds": "8",\n        "resolution": "720P",\n    },\n).json()',
        ],
        ['TypeScript', "seconds: '8',\n    resolution: '720P',\n  }),"],
        ['JavaScript', "seconds: '8',\n    resolution: '720P',\n  }),"],
      ]) {
        await user.click(screen.getByRole('tab', { name: language }))
        await user.click(
          screen.getByRole('button', { name: /^(Copy code|Copied!)$/ })
        )
        expect(await navigator.clipboard.readText()).toContain(member)
      }
    }
  )

  it.each([
    [
      'cURL',
      `"prompt": "A paper boat drifts down a rainy street at dusk.",
       "duration": 5,
       "audio": true,
       "style": "it'\\''s a \\"noir\\" \\\\ film"
     }')`,
    ],
    [
      'Python',
      `"prompt": "A paper boat drifts down a rainy street at dusk.",
        "duration": 5,
        "audio": True,
        "style": "it's a \\"noir\\" \\\\ film",
    },`,
    ],
    [
      'TypeScript',
      `prompt: 'A paper boat drifts down a rainy street at dusk.',
    duration: 5,
    audio: true,
    style: 'it\\'s a "noir" \\\\ film',
  }),`,
    ],
    [
      'JavaScript',
      `prompt: 'A paper boat drifts down a rainy street at dusk.',
    duration: 5,
    audio: true,
    style: 'it\\'s a "noir" \\\\ film',
  }),`,
    ],
  ])(
    'shows the example of the row in place of its own members in %s',
    async (language, expected) => {
      const model = {
        ...resolutionRows[0][1],
        endpoint_examples: {
          'openai-video': {
            duration: 5,
            audio: true,
            style: 'it\'s a "noir" \\ film',
          },
        },
      }

      const sample = await copiedSample(model, language)

      expect(sample).toContain(expected)
      expect(sample).not.toMatch(/seconds|resolution/)
    }
  )

  it('keeps the name of the model and takes the prompt of the example', async () => {
    const sample = await copiedSample(
      example('openai-video', {
        model: 'other',
        prompt: 'Waves.',
        seconds: '4',
      }),
      'cURL'
    )

    expect(sample).toContain(`-d '{
       "model": "example-model",
       "prompt": "Waves.",
       "seconds": "4"
     }'`)
  })
})

describe('the sample of an image model', () => {
  it.each([
    [
      'cURL',
      `image=$(curl -sS ${imageUrl} \\
  -H "Authorization: Bearer $NEW_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
       "model": "example-model",
       "prompt": "A serene koi pond at sunset, ukiyo-e style.",
       "size": "1024x1024",
       "n": 1
     }')
data=$(printf '%s' "$image" | jq -r '.data[0].b64_json // empty')
url=$(printf '%s' "$image" | jq -r '.data[0].url // empty')

if [ -n "$data" ]; then
  printf '%s' "$data" | base64 --decode > image.png
elif [ -n "$url" ]; then
  curl -fsSL "$url" -o image.png
else
  printf '%s' "$image" | jq '.error // .' >&2
  false
fi`,
    ],
    [
      'Python',
      `import base64

import requests
from openai import OpenAI

client = OpenAI(base_url="${window.location.origin}/v1", api_key="<YOUR_API_KEY>")

response = client.images.generate(
    model="example-model",
    prompt="A serene koi pond at sunset, ukiyo-e style.",
    size="1024x1024",
    n=1,
)

image = response.data[0]
if image.b64_json:
    content = base64.b64decode(image.b64_json)
elif image.url:
    download = requests.get(image.url)
    download.raise_for_status()
    content = download.content
else:
    raise RuntimeError(response)

with open("image.png", "wb") as file:
    file.write(content)`,
    ],
    [
      'TypeScript',
      `import { writeFile } from 'node:fs/promises'
import OpenAI from 'openai'

const client = new OpenAI({
  baseURL: '${window.location.origin}/v1',
  apiKey: process.env.NEW_API_KEY,
})

const response = await client.images.generate({
  model: 'example-model',
  prompt: 'A serene koi pond at sunset, ukiyo-e style.',
  size: '1024x1024',
  n: 1,
})

const image = response.data?.[0]
if (image?.b64_json) {
  await writeFile('image.png', Buffer.from(image.b64_json, 'base64'))
} else if (image?.url) {
  const download = await fetch(image.url)
  if (!download.ok) throw new Error(await download.text())
  await writeFile('image.png', Buffer.from(await download.arrayBuffer()))
} else {
  throw new Error(JSON.stringify(response))
}`,
    ],
    [
      'JavaScript',
      `import { writeFile } from 'node:fs/promises'

const response = await fetch('${imageUrl}', {
  method: 'POST',
  headers: {
    Authorization: \`Bearer \${process.env.NEW_API_KEY}\`,
    'Content-Type': 'application/json',
  },
  body: JSON.stringify({
    model: 'example-model',
    prompt: 'A serene koi pond at sunset, ukiyo-e style.',
    size: '1024x1024',
    n: 1,
  }),
})

const data = await response.json()
const image = data.data?.[0]
if (image?.b64_json) {
  await writeFile('image.png', Buffer.from(image.b64_json, 'base64'))
} else if (image?.url) {
  const download = await fetch(image.url)
  if (!download.ok) throw new Error(await download.text())
  await writeFile('image.png', Buffer.from(await download.arrayBuffer()))
} else {
  throw new Error(JSON.stringify(data.error ?? data))
}`,
    ],
  ])(
    'saves the image, sent in the answer or behind its address, in %s',
    async (language, expected) => {
      const model = row({ supported_endpoint_types: ['image-generation'] })

      expect(await copiedSample(model, language)).toBe(expected)
    }
  )
})

describe('the example of another endpoint type', () => {
  it.each([
    [
      'cURL',
      `"prompt": "A serene koi pond at sunset, ukiyo-e style.",
       "size": "1536x1024",
       "aspect_ratio": "3:2"
     }'`,
    ],
    [
      'Python',
      `    prompt="A serene koi pond at sunset, ukiyo-e style.",
    size="1536x1024",
    extra_body={"aspect_ratio": "3:2"},
)`,
    ],
    [
      'TypeScript',
      `  prompt: 'A serene koi pond at sunset, ukiyo-e style.',
  size: '1536x1024',
  aspect_ratio: '3:2',
})`,
    ],
    [
      'JavaScript',
      `    prompt: 'A serene koi pond at sunset, ukiyo-e style.',
    size: '1536x1024',
    aspect_ratio: '3:2',
  }),`,
    ],
  ])('follows the prompt of an image in %s', async (language, expected) => {
    const model = example('image-generation', {
      size: '1536x1024',
      aspect_ratio: '3:2',
    })

    expect(await copiedSample(model, language)).toContain(expected)
  })

  it.each([
    ['cURL', 'waiter…",\n       "dimensions": 1024\n     }'],
    ['Python', 'waiter…",\n    dimensions=1024,\n)'],
    ['TypeScript', "waiter…',\n  dimensions: 1024,\n})"],
    ['JavaScript', "waiter…',\n    dimensions: 1024,\n  }),"],
  ])('follows the input of an embedding in %s', async (language, expected) => {
    const model = example('embeddings', { dimensions: 1024 })

    expect(await copiedSample(model, language)).toContain(expected)
  })

  it.each([
    ['openai', 'cURL', '],\n       "temperature": 0.2\n     }'],
    ['openai', 'Python', '],\n    temperature=0.2,\n)'],
    ['openai', 'TypeScript', '}],\n  temperature: 0.2,\n})'],
    ['openai', 'JavaScript', '],\n  "temperature": 0.2\n}),'],
    ['openai-response', 'cURL', 'paragraph.",\n       "temperature": 0.2\n'],
    ['openai-response', 'Python', 'paragraph.",\n    temperature=0.2,\n)'],
    ['openai-response', 'TypeScript', "paragraph.',\n  temperature: 0.2,\n})"],
    ['anthropic', 'cURL', '],\n       "temperature": 0.2\n     }'],
    ['anthropic', 'Python', '}],\n    temperature=0.2,\n)'],
    ['anthropic', 'TypeScript', '}],\n  temperature: 0.2,\n})'],
    ['anthropic', 'JavaScript', '}],\n    temperature: 0.2,\n  }),'],
    ['gemini', 'cURL', '],\n       "temperature": 0.2\n     }'],
    ['gemini', 'Python', '],\n        "temperature": 0.2,\n    },\n)'],
    ['gemini', 'TypeScript', '}],\n    temperature: 0.2,\n  }),'],
    ['gemini', 'JavaScript', '}],\n    temperature: 0.2,\n  }),'],
  ])('follows the text of a %s request in %s', async (type, language, end) => {
    const model = example(type, { temperature: 0.2 })

    const sample = await copiedSample(model, language)

    expect(sample).toContain(end)
    expect(sample.match(/temperature/g)).toHaveLength(1)
  })

  it('leaves a type without one its own members', async () => {
    const model = {
      ...example('image-generation', { size: '1536x1024' }),
      supported_endpoint_types: ['openai', 'image-generation'],
    }

    expect(await copiedSample(model, 'cURL')).toContain('"temperature": 0.7')
  })
})

describe('the endpoint types with a sample', () => {
  function sampleTypes(types: string[]) {
    renderApiTab(row({ supported_endpoint_types: types }))
    return screen
      .getAllByRole('tab')
      .map((tab) => tab.textContent)
      .filter((name) => name && name in endpointMap)
  }

  it('leave out the chat question a video model refuses', () => {
    expect(sampleTypes(['openai-response', 'openai-video', 'openai'])).toEqual([
      'openai-video',
      'openai',
    ])
    expect(screen.getByRole('tab', { name: 'openai-video' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  })

  it('hold it for any other model', () => {
    expect(sampleTypes(['openai-response', 'image-generation'])).toEqual([
      'openai-response',
      'image-generation',
    ])
  })
})

describe('the supported parameters', () => {
  it.each(resolutionRows)(
    'are those of a video request, with the priced resolutions for %s',
    (_reader, model) => {
      expect(parameters(model)).toMatchObject({
        promptrequired: '',
        seconds: '',
        size: '',
        resolution: expect.stringMatching(/^720P 1080P/),
      })
    }
  )

  it.each([
    ['the price names none', row()],
    [
      'the plugins that serve the model have prices of their own',
      row({
        model_ratio: 0,
        billing_plugin_variants: ['first', 'second'].map((plugin) => ({
          plugin_key: plugin,
          plugin_name: plugin,
          billing_expr: resolutionExpr,
          billing_usage_schema: resolutionSchema,
        })),
      }),
    ],
  ])('name no resolution when %s', (_case, model) => {
    expect(Object.keys(parameters(model))).toEqual([
      'promptrequired',
      'seconds',
      'size',
    ])
  })

  it.each([
    ['endpoint type', { supported_endpoint_types: ['image-generation'] }],
    [
      'name',
      { model_name: 'example-image', supported_endpoint_types: ['openai'] },
    ],
  ])(
    'are the prompt and any size for an image model known by its %s',
    (_known, known) => {
      renderApiTab(row(known))

      const [, ...rows] = screen.getAllByRole('row')
      expect(
        rows.map((item) =>
          within(item)
            .getAllByRole('cell')
            .map((cell) => cell.textContent)
        )
      ).toEqual([
        [
          'promptrequired',
          'string',
          '—',
          'Text description of the desired image',
        ],
        ['size', 'string', '—', 'Output image size'],
      ])
    }
  )

  it('follow the first endpoint type, not the name', () => {
    const model = row({ supported_endpoint_types: ['embeddings', 'openai'] })

    expect(Object.keys(parameters(model))).toContain('dimensions')
  })

  it('follow the name behind any other first endpoint type', () => {
    const model = row({
      model_name: 'text-embedding-example',
      supported_endpoint_types: ['openai', 'embeddings'],
    })

    expect(Object.keys(parameters(model))).toContain('dimensions')
  })
})
