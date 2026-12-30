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
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  createChallenge,
  pbkdf2,
  solveChallenge,
  verifySolution,
  type Challenge,
  type Payload,
} from 'altcha/lib'
import type { InternalAxiosRequestConfig } from 'axios'
import i18next from 'i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { Toaster } from '@/components/ui/sonner'
import fa from '@/i18n/locales/fa.json'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { ForgotPasswordForm } from '../forgot-password/components/forgot-password-form'
import { UserAuthForm } from '../sign-in/components/user-auth-form'
import { SignUpForm } from '../sign-up/components/sign-up-form'

const REFUSAL =
  'The automatic check against bots did not finish. Try again; if it happens again, reload the page.'
const secrets = {
  hmacSignatureSecret: 'puzzle-secret',
  hmacKeySignatureSecret: 'key-secret',
}

/** What a request of an account form brought to the server. */
interface SentRequest {
  path: string
  turnstile: unknown
  /** The number of the puzzle it answers, or why the answer is none. */
  answer: number | 'none' | 'wrong'
}

/**
 * The gateway as the forms see it: it hands out signed puzzles, reads the
 * answers and refuses a request without a fresh one while `asks` says so.
 */
class Gateway {
  puzzleRequests = 0
  /** Puzzles are handed out from here on. */
  opening = Promise.resolve()
  puzzles: string[] = []
  requests: SentRequest[] = []
  asks = true
  /** What passes when it asks; the tests of a second refusal turn it off. */
  accepts = true
  puzzle: (challenge: Challenge) => unknown = (challenge) => challenge
  reply: object = { success: true, message: '' }
  private used = new Set<number>()

  adapter = async (config: InternalAxiosRequestConfig) => {
    const [path, query] = (config.url ?? '').split('?')
    let data: unknown = { success: true, data: null }
    if (path === '/api/altcha/challenge') {
      this.puzzleRequests++
      await this.opening
      const challenge = await createChallenge({
        algorithm: 'PBKDF2/SHA-256',
        cost: 10,
        counter: 3,
        deriveKey: pbkdf2.deriveKey,
        ...secrets,
      })
      this.puzzles.push(challenge.signature ?? '')
      data = this.puzzle(challenge)
    } else if (path !== '/api/status') {
      const answer = await this.read(config.headers.get('X-Altcha-Payload'))
      this.requests.push({
        path,
        turnstile:
          config.params?.turnstile ??
          new URLSearchParams(query).get('turnstile'),
        answer,
      })
      const fresh = typeof answer === 'number' && !this.used.has(answer)
      if (typeof answer === 'number') this.used.add(answer)
      data = this.reply
      if (this.asks && !(this.accepts && fresh)) {
        data = {
          success: false,
          message: REFUSAL,
          message_key: REFUSAL,
          code: 'altcha_required',
        }
      }
    }
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }

  private async read(header: unknown): Promise<SentRequest['answer']> {
    if (typeof header !== 'string') return 'none'
    const { challenge, solution } = JSON.parse(atob(header)) as Payload
    const { verified } = await verifySolution({
      challenge,
      solution,
      deriveKey: pbkdf2.deriveKey,
      ...secrets,
    })
    const puzzle = this.puzzles.indexOf(challenge.signature ?? '')
    return verified && puzzle >= 0 ? puzzle + 1 : 'wrong'
  }
}

/** jsdom has no workers: this one solves when the test lets it. */
class PuzzleWorker extends EventTarget {
  static running = new Set<PuzzleWorker>()
  static free = Promise.resolve()

  constructor() {
    super()
    PuzzleWorker.running.add(this)
  }

  terminate() {
    PuzzleWorker.running.delete(this)
  }

  async postMessage(message: { type: string; challenge: Challenge }) {
    if (message.type !== 'work') return
    await PuzzleWorker.free
    const data = await solveChallenge({
      challenge: message.challenge,
      deriveKey: pbkdf2.deriveKey,
    }).catch((error: unknown) => ({ error }))
    if (PuzzleWorker.running.has(this)) {
      this.dispatchEvent(new MessageEvent('message', { data }))
    }
  }
}

/** Keeps every worker busy until the returned function is called. */
function holdWorkers() {
  let release = () => {}
  PuzzleWorker.free = new Promise((resolve) => {
    release = resolve
  })
  return () => release()
}

const pages = {
  '/sign-up': SignUpForm,
  '/sign-in': UserAuthForm,
  '/forgot-password': ForgotPasswordForm,
  '/about': () => <p>Elsewhere</p>,
}
type PagePath = keyof typeof pages
type User = ReturnType<typeof userEvent.setup>

/** The requests that need an answer whenever the option is on. */
const checkedRequests: {
  name: string
  page: PagePath
  status?: Record<string, unknown>
  path: string
  button: string
  fill: (user: User) => Promise<void>
}[] = [
  {
    name: 'the mailed code',
    page: '/sign-up',
    status: { email_verification: true },
    path: '/api/verification',
    button: 'Send code',
    fill: (user) => user.type(field('Email'), 'new@example.org'),
  },
  {
    name: 'the phone code',
    page: '/sign-up',
    status: {
      register_phone_required: true,
      register_phone_verification: true,
    },
    path: '/api/verification/phone',
    button: 'Send code',
    fill: (user) => user.type(field('Mobile number'), '07911 123456'),
  },
  {
    name: 'the sign-up',
    page: '/sign-up',
    path: '/api/user/register',
    button: 'Create account',
    fill: async (user) => {
      await user.type(field('Username'), 'new-user')
      await user.type(field('Password'), 'new-password')
      await user.type(field('Confirm password'), 'new-password')
    },
  },
  {
    name: 'the reset link',
    page: '/forgot-password',
    path: '/api/reset_password',
    button: 'Send reset email',
    fill: (user) => user.type(field('Email'), 'known@example.org'),
  },
]
const mailedCode = checkedRequests[0]
const resetLink = checkedRequests[3]
const signIn = {
  page: '/sign-in' as const,
  path: '/api/user/login',
  button: 'Sign in',
  fill: async (user: User) => {
    await user.type(field('Username or Email'), 'known')
    await user.type(field('Password'), 'some-password')
  },
}

const field = (label: string) => screen.getByLabelText(i18next.t(label))
const button = (name: string) =>
  screen.getByRole('button', { name: i18next.t(name) })

const networkAdapter = api.defaults.adapter
const clients: QueryClient[] = []
let gateway: Gateway

async function open(page: PagePath, status: Record<string, unknown> = {}) {
  const root = createRootRoute({ component: Outlet })
  const router = createRouter({
    routeTree: root.addChildren(
      Object.entries(pages).map(([path, component]) =>
        createRoute({
          getParentRoute: () => root,
          path,
          component: () => {
            const Page = component
            return <Page />
          },
        })
      )
    ),
    history: createMemoryHistory({ initialEntries: [page] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(STATUS_QUERY_KEY, status)
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  await screen.findAllByRole('button')
  return router
}

const answers = () => gateway.requests.map((request) => request.answer)

beforeEach(() => {
  gateway = new Gateway()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  api.defaults.adapter = gateway.adapter
  vi.stubGlobal('Worker', PuzzleWorker)
  PuzzleWorker.running.clear()
  PuzzleWorker.free = Promise.resolve()
  localStorage.clear()
})

afterEach(() => {
  toast.dismiss()
  clients.splice(0).forEach((client) => client.clear())
  api.defaults.adapter = networkAdapter
  vi.useRealTimers()
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe.each(checkedRequests)('$name with the option on', (request) => {
  const status = { ...request.status, altcha_check: true }

  it('gets its answer from the first touch of the form on, and asks for one puzzle', async () => {
    const user = userEvent.setup()
    await open(request.page, status)
    expect(gateway.puzzles).toHaveLength(0)

    await request.fill(user)
    await waitFor(() => expect(gateway.puzzles).toHaveLength(1))
    expect(gateway.requests).toHaveLength(0)
    await user.click(button(request.button))

    await waitFor(() => expect(answers()).toEqual([1]))
    expect(gateway.requests[0].path).toBe(request.path)
  })
})

describe.each([...checkedRequests, { ...signIn, name: 'the sign-in' }])(
  '$name on a page that believes the options off',
  (request) => {
    it('is sent once more with an answer when the server asks for one, unseen', async () => {
      const user = userEvent.setup()
      await open(request.page, request.status)
      await request.fill(user)
      expect(gateway.puzzles).toHaveLength(0)
      gateway.reply = { success: false, message: 'Refused by the handler' }

      await user.click(button(request.button))

      expect(await screen.findByText('Refused by the handler')).toBeVisible()
      expect(answers()).toEqual(['none', 1])
      expect(screen.queryByText(REFUSAL)).toBeNull()
    })

    it('shows the message of a second refusal and is not sent a third time', async () => {
      const user = userEvent.setup()
      gateway.accepts = false
      await open(request.page, request.status)
      await request.fill(user)

      await user.click(button(request.button))

      expect(await screen.findByText(REFUSAL)).toBeVisible()
      expect(answers()).toEqual(['none', 1])
      expect(button(request.button)).toBeEnabled()
    })
  }
)

it('uses an answer once: the sign-up after a mailed code takes the next one, prepared by then', async () => {
  const user = userEvent.setup()
  await open('/sign-up', { ...mailedCode.status, altcha_check: true })
  await mailedCode.fill(user)
  await user.click(button('Send code'))
  await waitFor(() => expect(answers()).toEqual([1]))
  await waitFor(() => expect(gateway.puzzles).toHaveLength(2))

  await checkedRequests[2].fill(user)
  await user.type(
    screen.getByPlaceholderText('Email verification code'),
    '123456'
  )
  gateway.reply = { success: false, message: 'Refused by the handler' }
  await user.click(button('Create account'))

  await waitFor(() => expect(answers()).toEqual([1, 2]))
})

it('prepares no other answer once the sign-up has succeeded', async () => {
  const user = userEvent.setup()
  await open('/sign-up', { altcha_check: true })
  await checkedRequests[2].fill(user)
  await user.click(button('Create account'))

  expect(await screen.findByLabelText('Username or Email')).toBeVisible()
  expect(answers()).toEqual([1])
  expect(gateway.puzzleRequests).toBe(1)
})

it('gives two code requests sent at the same time an answer each', async () => {
  const user = userEvent.setup()
  let release = () => {}
  gateway.opening = new Promise((resolve) => {
    release = resolve
  })
  await open('/sign-up', {
    ...mailedCode.status,
    ...checkedRequests[1].status,
    altcha_check: true,
  })
  await mailedCode.fill(user)
  await checkedRequests[1].fill(user)
  const [email, phone] = screen.getAllByRole('button', { name: 'Send code' })
  await user.click(email)
  await user.click(phone)
  expect(gateway.requests).toHaveLength(0)

  await act(async () => release())

  await waitFor(() => expect(answers()).toHaveLength(2))
  expect(new Set(answers())).toEqual(new Set([1, 2]))
})

it('replaces an answer that waited longer than 8 minutes', async () => {
  const user = userEvent.setup()
  vi.useFakeTimers({ toFake: ['Date'] })
  await open('/forgot-password', { altcha_check: true })
  await resetLink.fill(user)
  await waitFor(() => expect(gateway.puzzles).toHaveLength(1))

  vi.setSystemTime(Date.now() + 8 * 60 * 1000 + 1)
  await user.click(button(resetLink.button))

  await waitFor(() => expect(answers()).toEqual([2]))
})

describe('without an answer', () => {
  it.each<[string, number, () => void]>([
    [
      'the request for the puzzle fails',
      1,
      () => {
        gateway.puzzle = () => {
          throw new Error('Not found')
        }
      },
    ],
    [
      'the puzzle cannot be solved',
      1,
      () => {
        gateway.puzzle = () => ({ parameters: {} })
      },
    ],
    [
      'the browser has no crypto.subtle',
      0,
      () => vi.stubGlobal('crypto', { getRandomValues: () => undefined }),
    ],
  ])(
    'the request is sent when %s, tried once however often the form is touched',
    async (_, puzzleRequests, breakIt) => {
      const user = userEvent.setup()
      breakIt()
      await open('/forgot-password', { altcha_check: true })
      await resetLink.fill(user)
      await user.click(field('Email'))
      expect(gateway.puzzleRequests).toBe(puzzleRequests)
      await user.click(button(resetLink.button))

      // The server decides, and its refusal brings no answer either.
      expect(await screen.findByText(REFUSAL)).toBeVisible()
      expect(answers()).toEqual(['none'])
    }
  )

  it('the request is sent when 45 seconds pass, and its worker ends', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
    holdWorkers()
    gateway.asks = false
    await open('/forgot-password', { altcha_check: true })
    await resetLink.fill(user)
    await waitFor(() => expect(PuzzleWorker.running.size).toBe(1))
    const [worker] = PuzzleWorker.running
    await user.click(button(resetLink.button))
    await act(() => vi.advanceTimersByTimeAsync(40_000))
    expect(gateway.requests).toHaveLength(0)

    await act(() => vi.advanceTimersByTimeAsync(5_000))

    await waitFor(() => expect(answers()).toEqual(['none']))
    expect(PuzzleWorker.running).not.toContain(worker)
  })
})

it.each([
  [
    'its constructor throws',
    () => {
      throw new Error('No workers here')
    },
  ],
  [
    'its script does not load',
    class extends PuzzleWorker {
      override async postMessage() {
        this.dispatchEvent(new Event('error'))
      }
    },
  ],
])(
  "solves the puzzle on the page's own thread when no worker starts: %s",
  async (_, worker) => {
    const user = userEvent.setup()
    vi.stubGlobal('Worker', worker)
    await open('/forgot-password', { altcha_check: true })
    await resetLink.fill(user)
    await user.click(button(resetLink.button))

    await waitFor(() => expect(answers()).toEqual([1]))
  }
)

it('ends its worker and drops the waiting request when the form is left', async () => {
  const user = userEvent.setup()
  const release = holdWorkers()
  const router = await open('/forgot-password', { altcha_check: true })
  await resetLink.fill(user)
  await user.click(button(resetLink.button))
  await waitFor(() => expect(PuzzleWorker.running.size).toBe(1))

  await act(() => router.navigate({ to: '/about' }))

  expect(await screen.findByText('Elsewhere')).toBeVisible()
  expect(PuzzleWorker.running.size).toBe(0)
  await act(async () => release())
  expect(gateway.requests).toHaveLength(0)
  expect(screen.queryByRole('listitem')).toBeNull()
})

it('keeps the sign-in form silent until a failed sign-in says that the next one needs an answer', async () => {
  const user = userEvent.setup()
  gateway.asks = false
  gateway.reply = { success: false, message: 'Wrong once' }
  await open('/sign-in', { altcha_check: true, altcha_login_check: true })
  await signIn.fill(user)
  await user.click(button('Sign in'))
  expect(await screen.findByText('Wrong once')).toBeVisible()
  expect(gateway.puzzles).toHaveLength(0)

  gateway.reply = {
    success: false,
    message: 'Wrong again',
    data: { altcha_required: true },
  }
  await user.click(button('Sign in'))
  expect(await screen.findByText('Wrong again')).toBeVisible()
  await waitFor(() => expect(gateway.puzzles).toHaveLength(1))

  gateway.reply = { success: false, message: 'Wrong, and no longer asked' }
  await user.click(button('Sign in'))
  expect(await screen.findByText('Wrong, and no longer asked')).toBeVisible()
  expect(answers()).toEqual(['none', 'none', 1])
  expect(gateway.puzzles).toHaveLength(1)
})

describe('beside Turnstile', () => {
  const both = { turnstile_check: true, turnstile_site_key: 'test-site' }

  /** Each drawing of the widget brings a token of its own. */
  function stubTurnstile() {
    let drawn = 0
    vi.stubGlobal('turnstile', {
      render: (_: HTMLElement, options: { callback: (t: string) => void }) => {
        drawn++
        options.callback(`token-${drawn}`)
      },
      remove: () => undefined,
    })
  }

  it.each([
    // These routes ask for the answer before they spend the token.
    { ...mailedCode, tokens: ['token-1', 'token-1'] },
    // The sign-in route has spent it by then.
    { ...signIn, status: {}, tokens: ['token-1', 'token-2'] },
  ])(
    'the request sent again to $path carries a token the server has not spent',
    async (request) => {
      const user = userEvent.setup()
      stubTurnstile()
      gateway.reply = { success: false, message: 'Refused by the handler' }
      await open(request.page, { ...request.status, ...both })
      await request.fill(user)
      await user.click(button(request.button))

      expect(await screen.findByText('Refused by the handler')).toBeVisible()
      expect(answers()).toEqual(['none', 1])
      expect(gateway.requests.map((sent) => sent.turnstile)).toEqual(
        request.tokens
      )
    }
  )
})

describe.each([
  ['en', 'ltr'],
  ['fa', 'rtl'],
])('in the %s interface', (language, direction) => {
  beforeEach(async () => {
    i18next.addResourceBundle('fa', 'translation', fa.translation)
    await i18next.changeLanguage(language)
    document.documentElement.dir = direction
  })
  afterEach(async () => {
    await i18next.changeLanguage('en')
    document.documentElement.removeAttribute('dir')
  })

  it('holds the button while the request waits for its answer, then says what the server said', async () => {
    const user = userEvent.setup()
    const release = holdWorkers()
    gateway.accepts = false
    await open('/forgot-password', { altcha_check: true })
    await resetLink.fill(user)
    await user.click(button(resetLink.button))
    await waitFor(() => expect(PuzzleWorker.running.size).toBe(1))
    expect(button(resetLink.button)).toBeDisabled()
    expect(gateway.requests).toHaveLength(0)

    await act(async () => release())

    expect(await screen.findByText(i18next.t(REFUSAL))).toBeVisible()
    expect(button(resetLink.button)).toBeEnabled()
    expect(answers()).toEqual([1, 2])
  })
})

it('has the message of a refusal in Persian', () => {
  expect((fa.translation as Record<string, string>)[REFUSAL]).toBe(
    'بررسی خودکار ضد ربات کامل نشد. دوباره امتحان کنید؛ اگر تکرار شد، صفحه را دوباره باز کنید.'
  )
})
