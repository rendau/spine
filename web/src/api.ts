import { ApiError } from './types'

type UnauthorizedListener = () => void
let onUnauthorized: UnauthorizedListener | null = null

export function setUnauthorizedListener(fn: UnauthorizedListener) {
  onUnauthorized = fn
}

export async function apiFetch<T>(
  path: string,
  options: RequestInit = {},
  suppressAuthRedirect = false,
): Promise<T> {
  const headers = new Headers(options.headers || {})
  if (options.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  headers.set('Accept', 'application/json')

  const resp = await fetch(`/api${path}`, {
    ...options,
    headers,
    credentials: 'same-origin',
  })

  const text = await resp.text()
  let parsed: unknown = {}
  if (text) {
    try {
      parsed = JSON.parse(text)
    } catch {
      parsed = { message: text }
    }
  }

  if (!resp.ok) {
    if (resp.status === 401 && !suppressAuthRedirect && onUnauthorized) {
      onUnauthorized()
    }
    throw new ApiError(resp.status, (parsed as Record<string, unknown>) || {})
  }

  return parsed as T
}
