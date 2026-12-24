// Everything the UI knows, in one object. Changing it and calling draw()
// updates the page. Which screen is open comes from the address (see route).
import { useEffect } from 'preact/hooks'
import { api, top, post, dbPath, linkTo, base } from './api.js'
import { native, ask } from './native.js'
import { same, plural, maskSql } from './lib.js'
import { looksPrivate, typed, isObj } from './values.js'

export const S = {
  info: null, // the server's /info
  dbs: [], // every database, as /dbs describes them
  schemas: {}, // db -> { data, error, loading }
  version: {}, // db -> a number that grows whenever its data may have changed
  settings: {}, // the person's own, kept by the server
  tabs: [],
  tab: null, // the open tab, when a table or query is shown
  view: 'home',
  db: null,
  pending: {}, // db -> table -> { up: { key: change }, ins: [row] }
  over: null, // the open dialog, { kind, ... }
  menu: null, // the open menu, { x, y, items }
  toast: null,
  side: false, // the sidebar, on narrow screens
  fatal: null,
  offline: false,
  signedOut: false, // dbman was started again, with another key
  gone: false, // the project was taken off dbman's list
  saving: {}, // db -> how many saves are waiting or running
}

let tick = () => {}
export const onDraw = (f) => { tick = f }
export const draw = () => tick()

// ---------- small things ----------

let timer
export function say(text, more = {}) {
  S.toast = { text, ...more }
  holdToast(false)
  draw()
}

// holdToast keeps a message up while it is being read or reached for
export function holdToast(on) {
  clearTimeout(timer)
  const t = S.toast
  if (!on && t) timer = setTimeout(() => { S.toast = null; draw() }, t.undo ? 12000 : t.bad ? 8000 : 3200)
}

export function fail(e) {
  if (e?.name === 'AbortError') return
  if (e?.status === 401) { S.info ? (S.signedOut = true) : (S.fatal = e); return draw() } // unsaved changes stay on the page
  if (e?.code === 'closed') { S.info ? (S.gone = true) : (S.fatal = e); return draw() }
  if (e?.code === 'offline') { S.offline = true; return draw() }
  if (!e?.status) console.error(e)
  say(e?.message || String(e), { bad: true })
}

// act runs something that may fail and tells about it if it does
export const act = (f) => (...a) => Promise.resolve().then(() => f(...a)).catch(fail)

export const open = (kind, more = {}) => { S.over = { kind, ...more }; S.menu = null; draw() }
export const shut = () => { S.over = null; draw() }
export const menu = (e, items) => {
  e.preventDefault()
  const at = e.type === 'contextmenu' ? { x: e.clientX, y: e.clientY } : (({ left, bottom }) => ({ x: left, y: bottom + 4 }))(e.currentTarget.getBoundingClientRect())
  S.menu = { ...at, items: items.filter(Boolean), from: e.currentTarget }
  draw()
}

const colors = ['#2fa37c', '#d98a1f', '#3f7fe0', '#8b62e0', '#0c9db0', '#c9559b', '#84923a', '#6b7b8f']
export const colorOf = (name) => {
  const i = S.dbs.findIndex((d) => d.name === name)
  return S.dbs[i]?.production ? '#e0405a' : colors[Math.max(0, i) % colors.length]
}
export const products = { sqlite: 'SQLite', pgsql: 'PostgreSQL', mysql: 'MySQL' }
export const dbOf = (name = S.db) => S.dbs.find((d) => d.name === name)
export const productOf = (d) => (/mariadb/i.test(d?.version || '') ? 'MariaDB' : products[d?.type] || '')

// locked says why a database can't be changed right now, or ''
export function locked(name = S.db) {
  const d = dbOf(name)
  if (!d) return 'closed'
  if (d.readOnly) return 'readOnly'
  return d.production && !(d.unlocked > Date.now()) ? 'production' : ''
}

export function guard(name = S.db) {
  const why = locked(name)
  if (why === 'production') open('unlock', { db: name })
  else if (why) say(`${name} is read-only: dbman.yaml says so`)
  return !why
}

// Auto-sync never applies to production, whatever the switch says
export const auto = (name = S.db) => !!S.settings.autoSync && !dbOf(name)?.production

// ---------- settings ----------

export async function set(change) {
  Object.assign(S.settings, change)
  look()
  draw()
  await top('/settings', { method: 'PUT', body: change })
}

export function look() {
  const r = document.documentElement
  if (['light', 'dark'].includes(S.settings.theme)) r.dataset.theme = S.settings.theme
  else delete r.dataset.theme
  r.dataset.accent = S.settings.accent || 'cobalt'
}

// Settings about one database are kept per project, since names repeat
const own = (name) => `${S.info?.dir}|${name}`

// ---------- private columns ----------

export function isPrivate(db, table, column) {
  const mine = S.settings.private?.[own(db)]?.[`${table}.${column}`]
  if (mine !== undefined) return mine
  const said = dbOf(db)?.private || []
  return said.includes(`${table}.${column}`) || said.includes(column) || said.includes(`*.${column}`) || looksPrivate(column)
}
export const hidden = (db, table, column) => !!S.settings.hide && isPrivate(db, table, column)

export const setPrivate = act((db, table, column, on) => {
  const all = { ...S.settings.private }
  all[own(db)] = { ...all[own(db)], [`${table}.${column}`]: on }
  return set({ private: all })
})

const privateColumns = (db) => {
  if (!S.settings.hide) return []
  return (S.schemas[db]?.data?.tables || []).flatMap((t) => t.columns.filter((c) => isPrivate(db, t.name, c.name)).map((c) => `${t.name}.${c.name}`))
}
export const sqlFor = (s) => (S.settings.hide ? maskSql(s) : s)

// ---------- schemas ----------

export async function loadSchema(db) {
  const s = (S.schemas[db] ||= {})
  const n = (s.n = (s.n || 0) + 1)
  s.loading = true
  draw()
  try {
    const data = await api(dbPath(db, 'schema?counts=1'))
    if (s.n !== n) return
    Object.assign(s, { data, error: null, loading: false })
  } catch (e) {
    if (s.n !== n) return
    if (e.status === 401 || e.code === 'offline') fail(e)
    Object.assign(s, { error: e, loading: false })
  }
  draw()
}
export const schemaOf = (db = S.db) => S.schemas[db]?.data
export const tableOf = (db, name) => schemaOf(db)?.tables.find((t) => t.name === name)
export const linkOf = (t, column) => t?.foreignKeys.find((f) => f.columns.length === 1 && f.columns[0] === column)

// ---------- where we are ----------

const enc = encodeURIComponent
export const routes = {
  table: (db, t, view) => `#/t/${enc(db)}/${enc(t)}${view === 'structure' ? '/structure' : ''}`,
  sql: (db, id) => `#/q/${enc(db)}/${enc(id)}`,
  page: (view, db) => `#/${view}` + (db ? '/' + enc(db) : ''),
}
export const go = (route) => {
  if (location.hash === route) route_()
  else location.hash = route
}

let seq = Date.now()
export const newId = () => (++seq).toString(36)

export function newTable(db, table) {
  return { kind: 'table', id: newId(), db, table, view: 'rows', q: '', filters: [], sort: '', desc: false, page: 0, picked: {}, sel: null }
}
const sqlTab = (db, id, more = {}) => ({ kind: 'sql', id, db, name: '', file: '', sql: '', saved: '', ...more })

export function openTable(db, table, change) {
  let t = S.tabs.find((x) => x.kind === 'table' && x.db === db && x.table === table)
  if (!t) S.tabs.push((t = newTable(db, table)))
  if (change) Object.assign(t, { view: 'rows', q: '', filters: [], page: 0, sel: null, picked: {}, data: null }, change)
  go(routes.table(db, table, t.view))
}

export function openSql(db, more = {}) {
  const have = more.file && S.tabs.find((x) => x.kind === 'sql' && x.file === more.file && x.db === db)
  if (have) return go(routes.sql(db, have.id))
  const t = sqlTab(db, newId(), more)
  t.saved = more.file ? t.sql : ''
  // a query tab nothing was typed in gives up its place
  const empty = more.sql && S.tab?.kind === 'sql' && S.tab.db === db && !S.tab.file && !S.tab.sql.trim() ? S.tabs.indexOf(S.tab) : -1
  empty >= 0 ? S.tabs.splice(empty, 1, t) : S.tabs.push(t)
  go(routes.sql(db, t.id))
}

// showSql goes to the newest query tab of a database, or a new one
export function showSql(db = S.db) {
  const t = S.tabs.findLast((x) => x.kind === 'sql' && x.db === db)
  t ? go(routes.sql(db, t.id)) : openSql(db)
}

export function closeTab(t) {
  const really = () => {
    const i = S.tabs.indexOf(t)
    if (i < 0) return
    S.tabs.splice(i, 1)
    S.over = null
    if (S.tab === t) {
      const next = S.tabs[Math.max(0, i - 1)]
      next ? showTab(next) : go(routes.page('databases'))
    } else draw()
    keep()
  }
  if (t.kind === 'sql' && t.sql.trim() && t.sql !== t.saved) {
    return open('confirm', { title: 'Close this query?', text: t.file ? 'Your changes to it aren’t saved.' : 'It isn’t saved. What you ran stays under Recent.', yes: 'Close it', run: really })
  }
  really()
}
export const showTab = (t) => go(t.kind === 'sql' ? routes.sql(t.db, t.id) : routes.table(t.db, t.table, t.view))

const views = ['databases', 'settings', 'diagram', 'snapshots']

function route_() {
  let p = location.hash.slice(1).split('/').filter(Boolean).map(decodeURIComponent)
  if (p[0] === 'new') { // a new window starts with this one tab
    S.tabs = []
    p = p.slice(1)
    history.replaceState(null, '', '#/' + p.map(enc).join('/'))
  }
  const [kind, db, name, sub] = p
  S.side = false
  S.menu = null
  if (S.over && !S.over.stay) S.over = null
  if (kind === 't' && db && name) {
    let t = S.tabs.find((x) => x.kind === 'table' && x.db === db && x.table === name)
    if (!t) S.tabs.push((t = newTable(db, name)))
    t.view = sub === 'structure' ? 'structure' : 'rows'
    Object.assign(S, { view: 'tab', db, tab: t })
  } else if (kind === 'q' && db) {
    let t = S.tabs.find((x) => x.kind === 'sql' && x.id === name)
    if (!t) S.tabs.push((t = sqlTab(db, name || newId())))
    Object.assign(S, { view: 'tab', db: t.db, tab: t })
  } else if (views.includes(kind)) {
    Object.assign(S, { view: kind, tab: null, db: db && dbOf(db) ? db : S.db })
  } else return home()
  if (!dbOf(S.db) && S.view !== 'databases' && S.view !== 'settings') {
    S.tabs = S.tabs.filter((t) => dbOf(t.db))
    S.db = null
    return go(routes.page('databases'))
  }
  if (S.db && !S.schemas[S.db]) loadSchema(S.db)
  keep()
  draw()
  pulse()
}

// home opens the first table of the first database
async function home() {
  const d = dbOf() || S.dbs[0]
  if (!d) return go(routes.page('databases'))
  S.db = d.name
  if (!S.schemas[d.name]?.data) await loadSchema(d.name)
  if (location.hash.length > 2) return
  openDb(d.name)
}

// openDb shows a database: its tab that was open last, or its first table
export async function openDb(name) {
  const last = S.tabs.findLast((t) => t.db === name)
  if (last) return showTab(last)
  if (!S.schemas[name]?.data) await loadSchema(name)
  const first = schemaOf(name)?.tables[0]
  if (first) return openTable(name, first.name)
  S.db = name
  if (S.schemas[name]?.error) return go(routes.page('databases'))
  openSql(name)
}

// openWindow opens a screen of this project in a window of its own, or another
// project when path says which
export const openWindow = (route, path) => {
  const w = window.open(path ? linkTo('', path) : linkTo(route.replace(/^#/, '#/new')), '_blank', 'popup,width=1280,height=860')
  if (!w) say('Your browser blocked the new window')
}

const TABS = 'dbman-tabs' + base // each project has its own

// visit shows another project, or the home screen, in this window. The Mac app
// may have a window for it already.
export async function visit(path) {
  if (native && await ask('show ' + path) === 'shown') return
  const n = S.dbs.reduce((n, d) => n + countChanges(d.name), 0)
  const leave = async () => {
    S.pending = {}
    if (native) await ask('unsaved 0')
    location.href = path
  }
  if (!n) return leave()
  open('confirm', { title: 'Leave with unsaved changes?', text: `${plural(n, 'change')} in ${S.info.project} ${n === 1 ? 'isn’t' : 'aren’t'} saved. Leaving discards ${n === 1 ? 'it' : 'them'}.`, yes: 'Discard and leave', danger: true, run: leave })
}

// keep remembers the open tabs, so a reload doesn't lose them
export function keep() {
  const tabs = S.tabs.map(({ kind, id, db, table, view, q, filters, sort, desc, name, file, sql, saved }) => ({ kind, id, db, table, view, q, filters, sort, desc, name, file, sql, saved }))
  try {
    sessionStorage.setItem(TABS, JSON.stringify(tabs))
    if (native) localStorage.setItem(TABS, JSON.stringify(tabs)) // a new window of the app goes on with them
  } catch { /* full: the tabs just aren't remembered */ }
}

export async function start() {
  const [info, settings] = await Promise.all([api('/info'), top('/settings')])
  Object.assign(S, { info, settings: settings || {}, dbs: info.dbs })
  look()
  try {
    S.tabs = JSON.parse(sessionStorage.getItem(TABS) || (native && localStorage.getItem(TABS)) || '[]').filter((t) => dbOf(t.db)).map((t) => (t.kind === 'sql' ? sqlTab(t.db, t.id, t) : { ...newTable(t.db, t.table), ...t }))
  } catch { S.tabs = [] }
  addEventListener('hashchange', (e) => /#(token|code)=/.test(e.newURL) || route_()) // main.js signs in again
  addEventListener('beforeunload', (e) => { if (S.dbs.some((d) => countChanges(d.name))) e.preventDefault() })
  setInterval(() => document.visibilityState === 'visible' && pulse(), 4000)
  document.addEventListener('visibilitychange', () => document.visibilityState === 'visible' && pulse())
  route_()
}

// resume carries on after signing in to a dbman that was started again
export async function resume() {
  const [info, settings] = await Promise.all([api('/info'), top('/settings')])
  Object.assign(S, { info, settings: settings || {}, dbs: merge(info.dbs), signedOut: false, offline: false, gone: false })
  S.tab ? showTab(S.tab) : go(routes.page(S.view === 'home' ? 'databases' : S.view, S.db))
  for (const db of Object.keys(S.schemas)) if (dbOf(db)) changed(db)
}

// ---------- keeping up with what happens elsewhere ----------

const revisions = {}
let asking

export async function pulse() {
  if (S.fatal || S.signedOut || S.gone) return // the page is no longer signed in
  if (asking) return asking.then(() => {})
  const db = S.db
  asking = api('/pulse' + (db ? '?db=' + enc(db) : ''))
  try {
    const p = await asking
    const back = S.offline
    S.offline = false
    const news = back || !same([S.dbs, S.info.configError, S.info.branch, S.info.switched], [merge(p.dbs), p.configError, p.branch, p.switched])
    S.dbs = merge(p.dbs)
    Object.assign(S.info, { configError: p.configError, branch: p.branch, switched: p.switched })
    if (p.revision && revisions[db] !== p.revision) {
      const known = revisions[db]
      revisions[db] = p.revision
      if (known) changed(db)
    }
    if (news) draw()
  } catch (e) {
    if (e.code === 'offline' || e.code === 'closed' || e.status === 401) fail(e)
  } finally {
    asking = null
  }
}

// The pulse doesn't connect, so what connecting found out is kept
const merge = (dbs) => dbs.map((d) => {
  const o = S.dbs.find((x) => x.name === d.name) || {}
  return { ...d, connected: o.connected, error: o.error, missing: o.missing, tables: o.tables, version: o.version, size: o.size, ms: o.ms }
})

export async function loadDbs() {
  S.dbs = await api('/dbs')
  draw()
}

function changed(db) {
  S.version[db] = (S.version[db] || 0) + 1
  loadSchema(db)
}

// after a change made here, everything that shows this database reloads
export async function refresh(db) {
  if (asking) await asking.catch(() => {})
  const before = S.version[db]
  await pulse()
  if (S.version[db] === before) changed(db)
}

// ---------- rows ----------

export const sizes = [50, 100, 250, 500]
export const pageSize = () => (sizes.includes(S.settings.pageSize) ? S.settings.pageSize : 100)
export const rowsQuery = (t) => ({ table: t.table, sort: t.sort, desc: t.desc, filters: t.filters, search: t.q, limit: pageSize(), offset: t.page * pageSize() })

export async function loadRows(t) {
  const n = (t.n = (t.n || 0) + 1)
  t.stop?.abort()
  t.stop = new AbortController()
  t.loading = true
  draw()
  try {
    const data = await post(dbPath(t.db, 'rows'), rowsQuery(t), t.stop.signal)
    if (t.n !== n) return
    if (!data.rows.length && t.page > 0) { t.page = 0; return loadRows(t) } // the page is gone
    Object.assign(t, { data, error: null, loading: false })
    const keys = new Set(data.rows.map((r) => keyOf(r.key)))
    for (const k of Object.keys(t.picked)) if (!keys.has(k)) delete t.picked[k]
    const ed = t.edit
    if (ed && !ed.from.isNew && !keys.has(ed.row)) { // its row isn't on the page any more
      t.edit = null
      if (ed.text !== undefined) stage(t, ed.from, data.columns[ed.i], ed.text)
    }
  } catch (e) {
    if (t.n !== n || e.name === 'AbortError') return
    const away = e.status === 401 || e.code === 'offline'
    if (away) fail(e)
    Object.assign(t, { error: away && t.data ? null : e, loading: false })
  }
  draw()
}
export const keyOf = (key) => (key ? JSON.stringify(key) : '')

// ---------- unsaved changes ----------

const pend = (db, table) => ((S.pending[db] ||= {})[table] ||= { up: {}, ins: [] })
const peek = (db, table) => S.pending[db]?.[table]
export const changesIn = (db, table) => { const p = peek(db, table); return p ? Object.keys(p.up).length + p.ins.length : 0 }
export const countChanges = (db) => Object.keys(S.pending[db] || {}).reduce((n, t) => n + changesIn(db, t), 0)
export const changeOf = (db, table, key) => peek(db, table)?.up[keyOf(key)]
export const newRows = (db, table) => peek(db, table)?.ins || []

const wasOf = (columns, row) => Object.fromEntries(columns.map((c, i) => [c, row.cells[i]]))

// stage records a new value for a cell. row is a loaded row or a new one.
export function stage(t, row, column, value) {
  if (row.isNew) {
    if (row.sent) return say('This row is being saved')
    if (value === undefined) delete row.set[column]
    else row.set[column] = value
    return draw()
  }
  const p = pend(t.db, t.table), k = keyOf(row.key)
  if (p.up[k]?.sent?.key) return say('This row is being saved') // under a new key
  const c = (p.up[k] ||= { key: row.key, was: wasOf(t.data.columns, row), set: {} })
  if (typeof value === 'string') value = typed(value, c.was[column])
  // while a value is on its way to the database, going back to the old one is a change too
  if (same(value, c.was[column]) && !(c.sent && column in c.sent.set)) delete c.set[column]
  else c.set[column] = value
  tidy(p, k)
  auto(t.db) ? sync(t.db) : draw()
}

// tidy forgets a change that changes nothing
const tidy = (p, k) => { const c = p.up[k]; if (c && !c.del && !Object.keys(c.set).length) delete p.up[k] }

export function removeRows(t, rows) {
  const p = pend(t.db, t.table)
  for (const r of rows) {
    if (r.sent || (!r.isNew && p.up[keyOf(r.key)]?.sent?.key)) say('This row is being saved')
    else if (r.isNew) p.ins = p.ins.filter((x) => x !== r)
    else (p.up[keyOf(r.key)] ||= { key: r.key, was: wasOf(t.data.columns, r), set: {} }).del = true
  }
  t.picked = {}
  auto(t.db) && rows.some((r) => !r.isNew) ? sync(t.db) : draw()
}

export function keepRow(t, key) {
  const p = pend(t.db, t.table), c = p.up[keyOf(key)]
  if (!c) return
  delete c.del
  tidy(p, keyOf(key))
  draw()
}

export function addRow(t, set = {}) {
  const row = { isNew: true, id: newId(), set }
  pend(t.db, t.table).ins.unshift(row)
  draw()
  return row
}

export function discard(db) {
  delete S.pending[db]
  draw()
}

function edits(db, news = true) {
  const out = []
  for (const [table, p] of Object.entries(S.pending[db] || {})) {
    for (const c of Object.values(p.up)) out.push({ table, kind: c.del ? 'delete' : 'update', key: c.key, was: c.was, ...(c.del ? {} : { set: c.set }) })
    if (news) for (const r of [...p.ins].reverse()) out.push({ table, kind: 'insert', set: r.set })
  }
  return out
}

// send saves the unsaved changes. They stay where they are until the database
// has them, and what is edited meanwhile is kept for the next save.
async function send(db, { news = true, expect } = {}) {
  const list = edits(db, news)
  if (!list.length) return
  const body = JSON.parse(JSON.stringify(list)), ups = [], ins = []
  for (const [table, p] of Object.entries(S.pending[db])) {
    const keys = (tableOf(db, table)?.columns || []).filter((c) => c.pk || c.unique).map((c) => c.name)
    for (const [k, c] of Object.entries(p.up)) { c.sent = { del: c.del, set: { ...c.set }, key: keys.some((n) => n in c.set) }; ups.push([table, p, k, c]) }
    if (news) for (const r of p.ins) { r.sent = true; ins.push([p, r]) }
  }
  let saved
  try {
    saved = await post(dbPath(db, 'save'), { edits: body, expect })
  } catch (e) {
    for (const [, r] of ins) delete r.sent
    for (const [, p, k, c] of ups) {
      delete c.sent
      for (const n of Object.keys(c.set)) if (same(c.set[n], c.was[n])) delete c.set[n]
      if (p.up[k] === c) tidy(p, k)
    }
    throw e
  }
  for (const [p, r] of ins) p.ins = p.ins.filter((x) => x !== r)
  const more = {}
  for (const [table, p, k, c] of ups) {
    const { sent } = c
    delete c.sent
    settle(db, table, k, sent)
    if (sent.del) { if (p.up[k] === c) delete p.up[k]; continue }
    Object.assign(c.was, sent.set)
    for (const [n, v] of Object.entries(sent.set)) if (n in c.set && same(c.set[n], v)) delete c.set[n]
    if (p.up[k] === c) tidy(p, k)
    // a change made meanwhile, and a row someone is typing in, go on from here
    for (const x of [...(p.up[k] === c ? [c] : []), ...typing(db, table, k)]) (more[table] ||= []).push(x)
  }
  // edited again while it was saved: the database may have stored something
  // else than what was sent, such as 1.50 for 1.5 or a new updated_at
  for (const [table, list] of Object.entries(more)) await renew(db, table, list, true).catch(() => {})
  done(db, saved)
  await refresh(db)
}

// typing lists the rows someone is typing in, as they were when that began,
// in the shape of a change
function typing(db, table, k) {
  const out = []
  const add = (t, x, i) => {
    if (!x?.from || x.from.isNew || t.db !== db || t.table !== table || keyOf(x.from.key) !== k) return
    const { columns } = t.data
    out.push({
      key: x.from.key,
      set: { [columns[i]]: undefined },
      get was() { return wasOf(columns, x.from) },
      set was(v) { x.from = { ...x.from, cells: columns.map((c) => v[c]) } },
    })
  }
  for (const t of S.tabs) if (t.kind === 'table') add(t, t.edit, t.edit?.i)
  if (S.drawer) add(S.drawer.t, S.drawer, S.drawer.i)
  return out
}

// settle puts what was saved in the rows on the page, until they load again
function settle(db, table, k, { del, set }) {
  if (!del) for (const x of typing(db, table, k)) x.was = { ...x.was, ...set }
  for (const { kind, db: d, table: n, data } of S.tabs) {
    const i = kind === 'table' && d === db && n === table && data ? data.rows.findIndex((r) => keyOf(r.key) === k) : -1
    if (i < 0) continue
    if (del) data.rows.splice(i, 1)
    else data.rows[i] = { ...data.rows[i], cells: data.rows[i].cells.map((v, j) => (data.columns[j] in set ? set[data.columns[j]] : v)) }
  }
}

// alike reports whether two values are the same number, such as 1.5 and 1.50
const alike = (a, b) => [a, b].every((x) => /^-?\d{1,15}(\.\d+)?$/.test(x)) && +a === +b

// renew reads what the changed rows hold now, and returns the changes whose
// row is gone. With careful, a column that is about to be written keeps the
// value it should have, so that saving notices when someone else was quicker.
async function renew(db, table, list, careful) {
  const { columns, rows } = await post(dbPath(db, 'current'), { table, keys: list.map((c) => c.key) })
  const now = new Map(rows.map((r) => [keyOf(r.key), wasOf(columns, r)]))
  const p = pend(db, table), gone = []
  for (const c of list) {
    const k = keyOf(c.key), was = now.get(k)
    if (!was) { gone.push(c); continue }
    if (careful) for (const n of Object.keys(c.set)) if (!alike(was[n], c.was[n])) was[n] = c.was[n]
    c.was = was
    for (const n of Object.keys(c.set)) if (same(c.set[n], was[n])) delete c.set[n]
    if (p.up[k] === c) tidy(p, k)
  }
  return gone
}

// Saves wait for each other, so they can't overtake
let line = Promise.resolve()
function inLine(db, f) {
  S.saving[db] = (S.saving[db] || 0) + 1
  const p = line.then(f).finally(() => { S.saving[db]--; draw() })
  line = p.catch(() => {})
  return p
}

export function review(db = S.db) {
  if (!guard(db) || !countChanges(db)) return
  if (S.saving[db]) return say('Still saving. Try again in a moment')
  const list = edits(db)
  const over = { kind: 'review', db, count: list.length, tables: Object.keys(S.pending[db]).filter((t) => changesIn(db, t)) }
  S.over = over
  draw()
  post(dbPath(db, 'plan'), { edits: list, private: privateColumns(db) }).then((plan) => { over.plan = plan }, (e) => { over.error = e }).then(draw)
}

export async function saveReviewed(over) {
  over.busy = true
  draw()
  try {
    await inLine(over.db, () => send(over.db, { expect: over.plan.hash }).then(() => { if (S.over === over) S.over = null }))
  } catch (e) {
    Object.assign(over, { busy: false, error: e })
    if (e.status === 401 || e.code === 'offline') fail(e)
    draw()
  }
}

// sync saves at once, for auto-sync. New rows wait until someone says they
// are filled in, which is what news means.
export function sync(db, news = false) {
  draw()
  return inLine(db, () => send(db, { news })).catch(fail)
}

// done tells that something was saved, with Undo when that will work
export function done(db, saved, text) {
  say((text || saved.what) + (saved.undo === 'none' ? '. It can’t be undone.' : '.'), saved.undo === 'none' ? {} : { undo: { db, id: saved.id } })
}

// After a conflict: load what is there now, and keep the changes on top of it
export async function rebase(db) {
  shut()
  let gone = 0
  for (const [table, p] of Object.entries(S.pending[db] || {})) {
    const list = Object.values(p.up)
    if (!list.length) continue
    for (const c of await renew(db, table, list)) { delete p.up[keyOf(c.key)]; gone++ }
  }
  await refresh(db)
  say('These are the current values, with your changes on top' + (gone ? `. ${plural(gone, 'changed row')} ${gone > 1 ? 'were' : 'was'} deleted by someone else, so there is nothing left to change there.` : ''))
}

// ---------- undo ----------

export const undo = act(async ({ db, id }, force) => {
  S.toast = null
  if (!guard(db)) return
  try {
    const saved = await post(dbPath(db, `history/${id}/back`), { force: !!force })
    S.over = null
    S.info.switched = (S.info.switched || []).filter((x) => x.db !== db)
    done(db, saved, force === undefined ? 'Undone' : saved.what)
    await refresh(db)
  } catch (e) {
    if (e.code !== 'others_wrote') throw e
    goBack(db, id)
  }
})

// goBack asks before going back to a moment, and says what that takes away
export const goBack = act(async (db, id) => {
  if (!guard(db)) return
  const over = { kind: 'back', db, id }
  S.over = over
  draw()
  try { over.plan = await api(dbPath(db, `history/${id}/back`)) } catch (e) { over.error = e }
  draw()
})

export const describeCount = (n) => plural(n, 'unsaved change')
export { isObj }

// looksHidden is isPrivate for a query's result, where only the column's name
// is known: what is said about a table's column of that name counts first
export function looksHidden(db, column) {
  const known = (S.schemas[db]?.data?.tables || []).filter((t) => t.columns.some((c) => c.name === column))
  return known.length ? known.some((t) => isPrivate(db, t.name, column)) : looksPrivate(column)
}

// useInfo asks again for what changes as dbman works, such as the space used
export function useInfo(deps) {
  useEffect(() => { api('/info').then((i) => { Object.assign(S.info, i); draw() }, fail) }, deps)
}
