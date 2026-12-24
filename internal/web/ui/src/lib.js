// Shared helpers: the htm binding, icons, SQL colouring and small utilities
import { h } from 'preact'
import { useEffect, useRef, useState } from 'preact/hooks'
import htm from 'htm'

export const html = htm.bind(h)
// and lists names: a, b and c
export const and = (names) => (names.length < 2 ? names.join('') : names.slice(0, -1).join(', ') + ' and ' + names[names.length - 1])
export const cx = (...names) => names.filter(Boolean).join(' ')
export const same = (a, b) => JSON.stringify(a) === JSON.stringify(b)
export const plural = (n, one, many = one + 's') => `${n.toLocaleString()} ${n === 1 ? one : many}`
export const isMac = /Mac|iPhone|iPad/.test(navigator.platform)
export const mod = isMac ? '⌘' : 'Ctrl'

export function bytes(n) {
  if (n < 1024) return n + '\u00a0B'
  const units = ['KB', 'MB', 'GB', 'TB']
  let i = -1
  do { n /= 1024; i++ } while (n >= 1024 && i < 3)
  return (n < 10 ? n.toFixed(1) : Math.round(n)) + '\u00a0' + units[i]
}

export const clock = (at) => new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })

export function day(at) {
  const d = new Date(at), today = new Date()
  const days = Math.round((new Date(today.toDateString()) - new Date(d.toDateString())) / 864e5)
  if (days === 0) return 'Today'
  if (days === 1) return 'Yesterday'
  return d.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long', ...(d.getFullYear() === today.getFullYear() ? {} : { year: 'numeric' }) })
}

// ago says when something was, in a word or two
export function ago(at) {
  const min = Math.round((Date.now() - new Date(at)) / 6e4)
  if (min < 1) return 'just now'
  if (min < 60) return min + ' min ago'
  if (min < 24 * 60) return plural(Math.round(min / 60), 'hour') + ' ago'
  const days = Math.round(min / 1440)
  return days < 30 ? plural(days, 'day') + ' ago' : new Date(at).toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' })
}

export async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const t = document.createElement('textarea')
    t.value = text
    t.className = 'offscreen'
    document.body.append(t)
    t.select()
    const ok = document.execCommand('copy')
    t.remove()
    return ok
  }
}

// useLoad runs an async function when deps change and drops answers that
// arrive too late
export function useLoad(fn, deps) {
  const [s, set] = useState({ loading: true })
  const n = useRef(0)
  const run = () => {
    const mine = ++n.current
    const stop = new AbortController()
    set((o) => ({ ...o, loading: true }))
    Promise.resolve(fn(stop.signal)).then(
      (data) => mine === n.current && set({ data, loading: false }),
      (error) => mine === n.current && error.name !== 'AbortError' && set({ error, loading: false }),
    )
    return () => stop.abort()
  }
  useEffect(run, deps)
  return { ...s, reload: run }
}

// ---------- icons (24px, stroke) ----------

const P = {
  home: 'M4 11l8-7 8 7M6 9.500V20h12V9.500M10 20v-6h4v6', folder: 'M3 6h7l2 2h9v11H3z', back: 'M12 19V5M6 11l6-6 6 6',
  db: 'M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3zM4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3',
  table: 'M4 5h16v14H4zM4 10h16M10 10v9', view: 'M3 12s3.5-6 9-6 9 6 9 6-3.5 6-9 6-9-6-9-6zM12 9.500a2.500 2.500 0 1 0 0 5 2.500 2.500 0 0 0 0-5z',
  sql: 'M5 7l5 5-5 5M12 18h7', dia: 'M4 4h6v5H4zM14 15h6v5h-6zM7 9v8h7', hist: 'M4 12a8 8 0 1 0 3-6.2L4 8M4 4v4h4M12 8v4l3 2',
  plug: 'M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0zM12 17v4', gear: 'M4 7h9M17 7h3M15 5v4M4 17h3M11 17h9M9 15v4', plus: 'M12 5v14M5 12h14', x: 'M6 6l12 12M18 6L6 18',
  key: 'M8 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM12 12h9M17 12v4M21 12v3', link: 'M9 15l6-6M11 6l1-1a4 4 0 0 1 6 6l-1 1M13 18l-1 1a4 4 0 0 1-6-6l1-1',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM16 16l4 4', trash: 'M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3', open: 'M9 4H4v16h16v-5M13 4h7v7M20 4l-9 9',
  row: 'M5 4h14v16H5zM9 9h6M9 13h6', down: 'M12 4v11M7 11l5 5 5-5M5 20h14', up: 'M12 16V5M7 9l5-5 5 5M5 20h14', filter: 'M4 5h16l-6 8v6l-4-2v-4z',
  lock: 'M6 11h12v9H6zM8.500 11V8a3.500 3.500 0 0 1 7 0v3', check: 'M5 12l5 5 9-10', undo: 'M8 5L4 9l4 4M4 9h10a5 5 0 0 1 0 10h-3', play: 'M7 5l11 7-11 7z',
  caret: 'M7 10l5 5 5-5', prev: 'M14 6l-6 6 6 6', next: 'M10 6l6 6-6 6', menu: 'M4 7h16M4 12h16M4 17h16', copy: 'M9 9h11v11H9zM5 15H4V4h11v1',
  hide: 'M4 4l16 16M10 6.300A9.500 9.500 0 0 1 12 6c5.500 0 9 6 9 6a16 16 0 0 1-3 3.600M6.500 8A15 15 0 0 0 3 12s3.500 6 9 6a9 9 0 0 0 4-1', pen: 'M4 20l1-4L16 5l3 3L8 19zM14 7l3 3',
  alert: 'M12 4l9 16H3zM12 10v4M12 17h.01', chart: 'M5 20V10M12 20V4M19 20v-7', more: 'M6 12h.01M12 12h.01M18 12h.01', file: 'M6 3h8l4 4v14H6zM14 3v4h4', info: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 11v5M12 8h.01',
  branch: 'M7 4v11M7 15a2.500 2.500 0 1 0 0 5 2.500 2.500 0 0 0 0-5zM17 4a2.500 2.500 0 1 0 0 5 2.500 2.500 0 0 0 0-5zM17 9c0 5-10 3-10 7', minus: 'M5 12h14', refresh: 'M20 11a8 8 0 1 0-2.300 5.700M20 4v7h-7', save: 'M5 4h11l3 3v13H5zM8 4v5h7V4M8 20v-6h8v6',
}
export const Icon = ({ name }) => html`<svg class=${"i i-" + name} viewBox="0 0 24 24" aria-hidden="true"><path d=${P[name]} /></svg>`

// Mark is the logo: the tile is a database, and its top layer has an undo arrow.
// It takes the accent colour.
export const Mark = () => html`<svg class="mark" viewBox="0 0 32 32" aria-hidden="true"><path class="mid" d="M0 14.9Q16 23.8 32 14.9V32H0z" /><path class="mid" d="M0 22.3Q16 31.2 32 22.3V32H0z" /><path class="arc" d="M-2 13.9Q16 23.8 34 13.9M-2 21.3Q16 31.2 34 21.3" /><path d="M13.1 2.5L6.7 7.5 15.5 9.8z" /><path class="arc bold" d="M11 6.4C14.7 4.2 25.2 3.7 25.2 9.3 25.2 14.7 13.7 15 9 11.8" /></svg>`

// ---------- SQL ----------

const words = 'SELECT FROM WHERE JOIN LEFT RIGHT INNER OUTER CROSS ON USING GROUP ORDER BY HAVING LIMIT OFFSET ASC DESC AS DISTINCT UNION ALL EXCEPT INTERSECT WITH RECURSIVE CASE WHEN THEN ELSE END INSERT INTO VALUES UPDATE SET DELETE CREATE ALTER DROP TRUNCATE RENAME ADD COLUMN TO TABLE VIEW INDEX TRIGGER BEFORE AFTER BEGIN FOR EACH ROW IF NOT NULL EXISTS PRIMARY KEY UNIQUE DEFAULT FOREIGN REFERENCES CASCADE RESTRICT CONSTRAINT CHECK AND OR IN IS LIKE ILIKE BETWEEN RETURNING IDENTITY GENERATED ALWAYS AUTOINCREMENT AUTO_INCREMENT TRUE FALSE PRAGMA'
const isWord = new Set(words.split(' '))
const token = /('(?:[^']|'')*'?)|("(?:[^"]|"")*"?|`(?:[^`]|``)*`?)|(--[^\n]*|\/\*[\s\S]*?(?:\*\/|$))|([A-Za-z_][\w$]*)|(\d[\w.]*)/g

// Sql colours a statement. With hide, everything in quotes is masked: it may
// hold what someone asked not to show.
export function Sql({ text, hide }) {
  const out = []
  let at = 0
  for (const m of text.matchAll(token)) {
    if (m.index > at) out.push(text.slice(at, m.index))
    at = m.index + m[0].length
    if (m[1]) out.push(html`<span class="st">${hide ? "'••••'" : m[1]}</span>`)
    else if (m[3]) out.push(html`<span class="cm">${m[3]}</span>`)
    else if (m[4] && isWord.has(m[4].toUpperCase())) out.push(html`<span class="k">${m[4]}</span>`)
    else if (m[5]) out.push(html`<span class="nu">${m[5]}</span>`)
    else out.push(m[0])
  }
  out.push(text.slice(at))
  return out
}

export const maskSql = (s) => s.replace(/'(?:[^']|'')*'?/g, "'••••'")

// indentJSON lays JSON out over lines without reading its numbers: JavaScript
// would round long ones, and turn 1.10 into 1.1
export function indentJSON(s) {
  JSON.parse(s) // says what is wrong with it
  const parts = s.match(/"(?:[^"\\]|\\.)*"|[[\]{},:]|[^\s[\]{},:"]+/g)
  let out = '', deep = 0
  const line = () => '\n' + '  '.repeat(deep)
  parts.forEach((p, i) => {
    if (p === '{' || p === '[') { out += p; if (!/^[}\]]$/.test(parts[i + 1])) { deep++; out += line() } }
    else if (p === '}' || p === ']') { if (!/^[{[]$/.test(parts[i - 1])) { deep--; out += line() } out += p }
    else out += p === ',' ? p + line() : p === ':' ? ': ' : p
  })
  return out
}
