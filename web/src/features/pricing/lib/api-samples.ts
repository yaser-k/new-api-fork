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
import type { EndpointExample } from '../types'

export type Lang = 'curl' | 'python' | 'typescript' | 'javascript'

export type SampleContext = {
  baseUrl: string
  apiKeyEnv: string
  modelName: string
  endpointType: string
  endpointPath: string
  /**
   * The model row's example for the endpoint type. Its members stand in for
   * the optional ones a sample shows of its own.
   */
  example?: EndpointExample
  /** The resolutions the model's price tiers name, in tier order. */
  resolutions: string[]
}

type SampleMember = [name: string, value: string | number | boolean]

/**
 * The example's members that follow the ones a sample writes itself, which
 * `own` names. The model is always the one of the page.
 */
export function exampleMembers(
  ctx: SampleContext,
  ...own: string[]
): SampleMember[] {
  return Object.entries(ctx.example ?? {}).filter(
    ([name]) => name !== 'model' && !own.includes(name)
  )
}

/** The text a sample sends as `name`: the example's when it holds one. */
export function sampleText(
  ctx: SampleContext,
  name: string,
  fallback: string
): string {
  return String(ctx.example?.[name] ?? fallback)
}

export function pythonLiteral(value: SampleMember[1]): string {
  if (typeof value === 'boolean') return value ? 'True' : 'False'
  return JSON.stringify(value)
}

export function scriptLiteral(value: SampleMember[1]): string {
  if (typeof value !== 'string') return String(value)
  const escaped = JSON.stringify(value)
    .slice(1, -1)
    .replaceAll(String.raw`\"`, '"')
    .replaceAll("'", String.raw`\'`)
  return `'${escaped}'`
}

/** Members as the lines of a Python dictionary. */
export function pythonItems(members: SampleMember[], indent: string): string[] {
  return members.map(
    ([name, value]) =>
      `${indent}${pythonLiteral(name)}: ${pythonLiteral(value)},`
  )
}

/** Members as the lines of a JavaScript object. */
export function scriptMembers(
  members: SampleMember[],
  indent: string
): string[] {
  return members.map(([name, value]) => {
    const key = /^[A-Za-z_$][\w$]*$/.test(name) ? name : scriptLiteral(name)
    return `${indent}${key}: ${scriptLiteral(value)},`
  })
}

/** A request body as the quoted argument of a curl command's -d. */
export function curlBody(body: Record<string, unknown>): string {
  const text = JSON.stringify(body, null, 2)
    .replaceAll('\n', '\n     ')
    .replaceAll("'", String.raw`'\''`)
  return `'${text}'`
}

/**
 * A video request from start to end: it is sent, its status is asked for
 * every five seconds until it is completed or failed, and the file is saved.
 * An answer without a status is a refusal and ends the sample as a failed
 * video does. The bodies hold members that the types of OpenAI's SDKs do not
 * know, so no language uses one.
 */
export function buildVideoSample(lang: Lang, ctx: SampleContext): string {
  const url = `${ctx.baseUrl}${ctx.endpointPath}`
  const prompt = sampleText(
    ctx,
    'prompt',
    'A paper boat drifts down a rainy street at dusk.'
  )
  const members: SampleMember[] = [
    ['model', ctx.modelName],
    ['prompt', prompt],
  ]
  if (ctx.example) {
    members.push(...exampleMembers(ctx, 'prompt'))
  } else {
    members.push(['seconds', '8'])
    if (ctx.resolutions.length > 0) {
      members.push(['resolution', ctx.resolutions[0]])
    }
  }

  if (lang === 'curl') {
    const authorization = `-H "Authorization: Bearer $${ctx.apiKeyEnv}"`
    return [
      `video=$(curl -sS ${url} \\`,
      `  ${authorization} \\`,
      `  -H "Content-Type: application/json" \\`,
      `  -d ${curlBody(Object.fromEntries(members))})`,
      `url="${url}/$(printf '%s' "$video" | jq -r '.id')"`,
      '',
      `while printf '%s' "$video" |`,
      `  jq -e '.status | . != null and . != "completed" and . != "failed"' > /dev/null`,
      `do`,
      `  sleep 5`,
      `  video=$(curl -sS "$url" ${authorization})`,
      `done`,
      '',
      `if [ "$(printf '%s' "$video" | jq -r '.status')" = "completed" ]; then`,
      `  curl -fsS "$url/content" \\`,
      `    ${authorization} \\`,
      `    -o video.mp4`,
      `else`,
      `  printf '%s' "$video" | jq '.error // .' >&2`,
      `  false`,
      `fi`,
    ].join('\n')
  }

  if (lang === 'python') {
    return [
      'import time',
      '',
      'import requests',
      '',
      `url = "${url}"`,
      `headers = {"Authorization": "Bearer <YOUR_API_KEY>"}`,
      '',
      'video = requests.post(',
      '    url,',
      '    headers=headers,',
      '    json={',
      ...pythonItems(members, '        '),
      '    },',
      ').json()',
      '',
      `while video.get("status") not in (None, "completed", "failed"):`,
      '    time.sleep(5)',
      `    video = requests.get(f"{url}/{video['id']}", headers=headers).json()`,
      '',
      `if video.get("status") != "completed":`,
      `    raise RuntimeError(video.get("error") or video)`,
      '',
      `content = requests.get(f"{url}/{video['id']}/content", headers=headers)`,
      'content.raise_for_status()',
      `with open("video.mp4", "wb") as file:`,
      '    file.write(content.content)',
    ].join('\n')
  }

  const typed = lang === 'typescript'
  const answer = typed
    ? '(await response.json()) as Video'
    : 'await response.json()'
  return [
    `import { writeFile } from 'node:fs/promises'`,
    '',
    ...(typed
      ? ['type Video = { id: string; status?: string; error?: unknown }', '']
      : []),
    `const url = '${url}'`,
    'const headers = {',
    `  Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
    `  'Content-Type': 'application/json',`,
    '}',
    '',
    'let response = await fetch(url, {',
    `  method: 'POST',`,
    '  headers,',
    '  body: JSON.stringify({',
    ...scriptMembers(members, '    '),
    '  }),',
    '})',
    `let video = ${answer}`,
    '',
    `while (video.status && !['completed', 'failed'].includes(video.status)) {`,
    '  await new Promise((resolve) => setTimeout(resolve, 5000))',
    '  response = await fetch(`${url}/${video.id}`, { headers })',
    `  video = ${answer}`,
    '}',
    '',
    `if (video.status !== 'completed') {`,
    '  throw new Error(JSON.stringify(video.error ?? video))',
    '}',
    '',
    'response = await fetch(`${url}/${video.id}/content`, { headers })',
    'if (!response.ok) throw new Error(await response.text())',
    `await writeFile('video.mp4', Buffer.from(await response.arrayBuffer()))`,
  ].join('\n')
}
