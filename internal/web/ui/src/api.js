// API client. The token arrives in the URL fragment, which browsers never send
// to servers or log, and stays in this tab only.
const KEY = 'dbman-token'

// base is this window's project, or '' on the home screen
export const base = location.pathname.match(/^\/p\/[^/]+(?=\/)/)?.[0] || ''
export const project = base.slice(3)

export class ApiError extends Error {
  constructor(status, body) {
    super(body?.message || (status ? `HTTP ${status}` : 'dbman isn’t running'))
    this.status = status
    this.code = body?.error || (status ? 'failed' : 'offline')
  }
}

const token = () => sessionStorage.getItem(KEY)
export const hasToken = () => !!token()

// Pages of dbman tell each other the token. One that was left open while dbman
// was stopped goes on when it is opened again, and an address that is typed by
// hand works while another page is open.
const others = 'BroadcastChannel' in window ? new BroadcastChannel('dbman') : null
let news = () => {}
export const onToken = (f) => { news = f }
if (others) {
  others.onmessage = ({ data }) => {
    if (data?.ask && hasToken() && !stale) others.postMessage({ token: token() })
    if (!data?.token || data.token === token()) return
    if (hasToken() && !stale) return
    take(data.token)
    news()
  }
}
let stale = false // the server didn't take it
const take = (t) => { sessionStorage.setItem(KEY, t); stale = false }

const askOthers = () => new Promise((done) => {
  if (!others) return done()
  const end = setTimeout(done, 400), was = news
  news = () => { clearTimeout(end); news = was; done() }
  others.postMessage({ ask: true })
})

// signIn trades the one-time #code=… for the token, or reads #token=…, then
// takes it out of the address bar
export async function signIn() {
  const m = location.hash.match(/^#(token|code)=([0-9a-f]+)&?(.*)$/)
  if (!m) return hasToken() ? null : askOthers()
  history.replaceState(null, '', location.pathname + (m[3] ? '#' + m[3] : ''))
  if (m[1] === 'token') take(m[2])
  else await trade(m[2])
}

export async function trade(code) {
  try {
    take((await top('/session', { method: 'POST', body: { code } })).token)
    others?.postMessage({ token: token() })
  } catch (e) {
    if (!hasToken()) throw e // a reload of a page that already has it
  }
}

// linkTo is an address another window of this browser can open
export const linkTo = (route, path = location.pathname) => location.origin + path + '#token=' + token() + (route ? '&' + route.replace(/^#/, '') : '')

// copyable is a link for any browser on this computer. It works once.
export const copyable = async () => (await top('/link', { method: 'POST', body: { path: base + '/' } })).link + '&' + location.hash.replace(/^#/, '')

let opening = null
// again opens this window's project after dbman was started again
const again = () => (opening ||= top('/open', { method: 'POST', body: { id: project } }).finally(() => { opening = null }))

async function call(url, init, retried) {
  let res
  try {
    res = await fetch(url, { ...init, headers: { 'X-Dbman-Token': token() || '', ...init.headers } })
  } catch (e) {
    if (e.name === 'AbortError') throw e
    throw new ApiError(0)
  }
  if (res.status === 204) return null
  const body = await res.json().catch(() => null)
  if (res.ok) return body
  if (body?.error === 'closed' && project && !retried && url.startsWith(base)) {
    await again()
    return call(url, init, true)
  }
  if (res.status === 401) stale = true
  throw new ApiError(res.status, body)
}

const request = ({ method = 'GET', body, signal } = {}) =>
  ({ method, signal, ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) })

// top is dbman's own API, for the home screen and what all projects share
export const top = (path, more) => call('/api' + path, request(more))

// api is this window's project's
export const api = (path, more) => call(base + '/api' + path, request(more))

export const post = (path, body = {}, signal) => api(path, { method: 'POST', body, signal })

export const upload = (path, file) => call(base + '/api' + path, { method: 'POST', headers: { 'Content-Type': 'application/octet-stream' }, body: file })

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
