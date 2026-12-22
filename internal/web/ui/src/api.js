// API client. The token of this run arrives in the URL fragment, which
// browsers never send to servers or log, and stays in this tab only.
const KEY = 'dbman-token'

export class ApiError extends Error {
  constructor(status, body) {
    super(body?.message || (status ? `HTTP ${status}` : 'dbman isn’t answering. Is it still running in the terminal?'))
    this.status = status
    this.code = body?.error || (status ? 'failed' : 'offline')
  }
}

// signIn reads #token=… or trades the one-time #code=… for the token, then
// takes it out of the address bar
export async function signIn() {
  const m = location.hash.match(/^#(token|code)=([0-9a-f]+)&?(.*)$/)
  if (!m) return
  history.replaceState(null, '', location.pathname + (m[3] ? '#' + m[3] : ''))
  if (m[1] === 'token') return sessionStorage.setItem(KEY, m[2])
  try {
    sessionStorage.setItem(KEY, (await api('/session', { method: 'POST', body: { code: m[2] } })).token)
  } catch (e) {
    if (!sessionStorage.getItem(KEY)) throw e // a reload of a page that already has it
  }
}

export const hasToken = () => !!sessionStorage.getItem(KEY)

// linkTo is an address another window of this browser can open
export const linkTo = (route) => location.origin + '/#token=' + sessionStorage.getItem(KEY) + '&' + route.replace(/^#/, '')

async function call(path, init) {
  let res
  try {
    res = await fetch('/api' + path, { ...init, headers: { 'X-Dbman-Token': sessionStorage.getItem(KEY) || '', ...init.headers } })
  } catch (e) {
    if (e.name === 'AbortError') throw e
    throw new ApiError(0)
  }
  if (res.status === 204) return null
  const body = await res.json().catch(() => null)
  if (!res.ok) throw new ApiError(res.status, body)
  return body
}

export const api = (path, { method = 'GET', body, signal } = {}) =>
  call(path, { method, signal, ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) })

export const post = (path, body = {}, signal) => api(path, { method: 'POST', body, signal })

export const upload = (path, file) => call(path, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: file })

export const dbPath = (db, rest) => '/db/' + encodeURIComponent(db) + '/' + rest

// download asks for a link that works once, then lets the browser save it
export async function download(db, body) {
  const { url } = await post(dbPath(db, 'download'), body)
  const a = document.createElement('a')
  a.href = url
  a.download = ''
  document.body.append(a)
  a.click()
  a.remove()
}
