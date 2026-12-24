// What surrounds every screen: the sidebar, tabs, banners and the palette
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, and, Icon, Mark, plural, clock, mod } from './lib.js'
import { copyable, top, project } from './api.js'
import { native } from './native.js'
import { again } from './menus.js'
import { choosePlace } from './home.js'
import { S, draw, open, menu, act, go, routes, dbOf, colorOf, productOf, locked, auto, set, say, schemaOf, changesIn, countChanges, openTable, openSql, showSql, openDb, openWindow, visit, showTab, closeTab, goBack, loadDbs, loadSchema, guard } from './state.js'
import { post, api, dbPath } from './api.js'
import { B, Dialog, Pill, copy } from './ui.js'

export const toggleAuto = act(async () => {
  if (!S.settings.autoSync && S.dbs.some((d) => !d.production && countChanges(d.name))) return say('Save or discard your changes first')
  await set({ autoSync: !S.settings.autoSync })
  say(S.settings.autoSync ? 'Auto-sync is on. Undo still works.' : 'Auto-sync is off. Changes wait for your review.')
})

export const lockAgain = act(async (db) => {
  await post(dbPath(db, 'lock'))
  dbOf(db).unlocked = 0
  draw()
})

export const tableIcon = (t) => (t.kind === 'view' ? 'view' : 'table')

// projects lists where this window can go
const projects = (e) => {
  const at = e.currentTarget // gone by the time the list is here
  act(async () => {
    const { projects: all } = await top('/home')
    menu({ type: 'click', currentTarget: at, preventDefault() {} }, [
      ...all.filter((p) => !p.missing).slice(0, 9).map((p) => ({ icon: p.id === project ? 'check' : p.only ? 'file' : 'folder', label: p.name, off: p.id === project, run: () => visit(p.path) })),
      '-',
      { icon: 'home', label: 'All projects', run: () => visit('/') },
      { icon: 'plus', label: 'Open another…', run: async () => { if (!native) return visit('/#open'); const to = await choosePlace(); if (to) await visit(to) } },
    ])
  })()
}

export function Side() {
  const d = dbOf(), sc = S.schemas[S.db], tables = sc?.data?.tables || []
  const [find, setFind] = useState('')
  const lock = d && locked()
  const nav = [
    ['tab', 'table', 'Tables', tables.length || '', () => { const t = S.tabs.findLast((x) => x.kind === 'table' && x.db === S.db); t ? showTab(t) : tables[0] ? openTable(S.db, tables[0].name) : open('structure', { op: 'createTable', db: S.db }) }],
    ['sql', 'sql', 'SQL editor', '', () => showSql()],
    ['diagram', 'dia', 'Diagram', '', () => go(routes.page('diagram', S.db))],
    ['snapshots', 'hist', 'Snapshots', '', () => go(routes.page('snapshots', S.db))],
    ['databases', 'plug', 'Databases', S.dbs.length || '', () => go(routes.page('databases'))],
    ['settings', 'gear', 'Settings', '', () => go(routes.page('settings'))],
  ]
  const at = S.view === 'tab' ? (S.tab?.kind === 'sql' ? 'sql' : 'tab') : S.view
  const shown = find ? tables.filter((t) => t.name.toLowerCase().includes(find.toLowerCase())) : tables
  const link = `localhost:${S.info.port}`
  return html`<aside class=${S.side ? 'open' : ''}>
    <button type="button" class="brand" onClick=${projects} aria-haspopup="menu" title=${S.info.dir}><span class="logo"><${Mark} /></span><span class="cut">${S.info.project}<small>dbman</small></span><${Icon} name="caret" /></button>
    <button type="button" class="dbpick" style=${{ '--c': d ? colorOf(d.name) : 'var(--faint)' }} onClick=${() => open('pick')} aria-label="Switch database">
      <span class="dot"></span><div><strong>${d?.name || 'No database'}</strong><small>${d ? productOf(d) + (lock ? ', read-only' : '') : 'Add one to begin'}</small></div><${Icon} name="caret" />
    </button>
    <nav aria-label="Screens">${nav.map(([v, icon, label, n, run]) => html`<button type="button" key=${v} class=${at === v ? 'on' : ''} aria-current=${at === v ? 'page' : null} disabled=${!d && !['databases', 'settings'].includes(v)} onClick=${run}><${Icon} name=${icon} />${label}<span class="n">${n}</span></button>`)}</nav>
    <div class="tables">
      ${d && html`<h3><span>Tables in ${d.name}</span><${B} quiet small icon="plus" title="New table" aria-label="New table" disabled=${!!lock} onClick=${() => open('structure', { op: 'createTable', db: S.db })} /></h3>
      ${tables.length > 12 && html`<input class="in slim" placeholder="Find a table" aria-label="Find a table" value=${find} onInput=${(e) => setFind(e.target.value)} />`}
      ${sc?.error && html`<p class="muted small">${sc.error.message}</p>`}
      ${sc?.data && !tables.length && html`<p class="muted small">No tables yet.</p>`}
      ${shown.map((t) => html`<button type="button" key=${t.name} class=${cx('tbl', at === 'tab' && S.tab?.db === S.db && S.tab?.table === t.name && 'on')} title=${t.name} onClick=${() => openTable(S.db, t.name)} onContextMenu=${(e) => menu(e, tableMenu(S.db, t))}><${Icon} name=${tableIcon(t)} /><span class="cut">${t.name}</span>${changesIn(S.db, t.name) > 0 && html`<em title="Unsaved changes"></em>`}<span class="n">${t.rows === null ? '' : (t.approx ? '~' : '') + short(t.rows)}</span></button>`)}`}
    </div>
    <div class="foot"><div class="serve"><div><span class=${cx('dot', S.offline && 'off')}></span><strong class=${S.offline ? 'off' : ''}>${S.offline ? 'Stopped' : 'Running'}</strong><span class="sp"></span><${B} quiet small icon="copy" title="Copy a link that opens this in another browser on this computer" aria-label="Copy link" onClick=${act(async () => copy(await copyable(), 'Link copied. It works once, in any browser on this computer.'))} /></div><span class="mono">${link}</span>${S.info.port !== S.info.wanted && html`<span class="muted">${S.info.wanted} was busy</span>`}</div>
    <div class="made"><span>dbman ${/^\d/.test(S.info.version) ? 'v' : ''}${S.info.version}</span><span>${S.info.config || 'no dbman.yaml'}</span></div></div>
  </aside>`
}

const short = (n) => (n < 10000 ? n.toLocaleString() : new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(n))

export const tableMenu = (db, t) => [
  { icon: 'table', label: 'Open', run: () => openTable(db, t.name) },
  { icon: 'open', label: 'Open in a new window', run: () => openWindow(routes.table(db, t.name)) },
  { icon: 'sql', label: 'Query it', run: () => openSql(db, { sql: `SELECT *\nFROM ${quoteName(db, t.name)}\nLIMIT 100;` }) },
  { icon: 'gear', label: 'Structure', run: () => { openTable(db, t.name); go(routes.table(db, t.name, 'structure')) } },
  { icon: 'down', label: 'Export', run: () => open('export', { db, rows: { table: t.name, filters: [] }, title: t.name }) },
  t.kind === 'table' && { icon: 'up', label: 'Import rows', run: () => guard(db) && open('import', { db, table: t.name }) },
]

// quoteName writes a table's name for SQL, quoted only when it has to be
export function quoteName(db, name) {
  const q = dbOf(db)?.type === 'mysql' ? '`' : '"'
  const parts = dbOf(db)?.type === 'pgsql' ? name.split('.') : [name]
  return parts.map((p) => (/^[a-z_][a-z0-9_]*$/.test(p) && !/^(order|group|user|table|select|key|index|default|check|values|from|to|end|all)$/.test(p) ? p : q + p.replaceAll(q, q + q) + q)).join('.')
}

export function Tabs() {
  const bar = useRef(null)
  useEffect(() => { bar.current.querySelector('.tab.on')?.scrollIntoView({ block: 'nearest', inline: 'nearest' }) }, [S.tab])
  const here = S.view === 'tab' && S.tab ? (S.tab.kind === 'sql' ? routes.sql(S.tab.db, S.tab.id) : routes.table(S.tab.db, S.tab.table, S.tab.view)) : routes.page(S.view, S.db)
  return html`<div class="tabs" ref=${bar}>
    <button type="button" id="burger" aria-label="Menu" aria-expanded=${S.side} onClick=${() => { S.side = !S.side; draw() }}><${Icon} name="menu" /></button>
    ${S.tabs.map((t) => {
      const on = S.view === 'tab' && S.tab === t, name = t.kind === 'sql' ? t.name || 'New query' : t.table
      return html`<div key=${t.id} class=${cx('tab', on && 'on')} style=${{ '--c': colorOf(t.db) }} role="button" tabindex="0" aria-current=${on ? 'page' : null} title=${`${t.db} / ${name}`} onClick=${() => showTab(t)} onKeyDown=${(e) => e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), showTab(t))} onAuxClick=${(e) => e.button === 1 && closeTab(t)}>
        ${t.kind === 'sql' ? html`<span class="ic"><${Icon} name="sql" /></span>` : html`<span class="dot"></span>`}<span class="cut"><i>${t.db} / </i>${name}</span>${t.kind === 'sql' && t.sql !== t.saved && t.file && html`<em title="Unsaved changes"></em>`}
        <button type="button" class="x" aria-label=${'Close ' + name} onClick=${(e) => { e.stopPropagation(); closeTab(t) }}><${Icon} name="x" /></button>
      </div>`
    })}
    <${B} quiet small icon="plus" aria-label="Open a table" title="Open a table or query" onClick=${() => open('palette')} />
    <span class="sp"></span>
    <${B} quiet small class="hidem" icon="open" title="Open this in its own window" onClick=${() => openWindow(here)}>New window<//>
  </div>`
}

export function Banners() {
  const d = dbOf(), why = d && locked(), here = d && S.view !== 'databases' && S.view !== 'settings'
  return html`<div class="banners">
    ${S.signedOut && html`<div class="guard plain" role="alert"><${Icon} name="alert" />dbman was started again<span>${!native && html`Run <code>dbman</code> in a terminal and this page goes on. `}${Object.keys(S.pending).some(countChanges) ? 'Your unsaved changes are still on this page.' : ''}</span>${native && html`<button type="button" onClick=${again}>Go on</button>`}</div>`}
    ${S.offline && !S.signedOut && html`<div class="guard plain" role="alert"><${Icon} name="alert" />dbman isn’t running<span>${!native && html`Run <code>dbman</code> in a terminal and this page goes on. `}Your unsaved changes stay here.</span>${native && html`<button type="button" onClick=${again}>Start it</button>`}</div>`}
    ${S.gone && html`<div class="guard plain" role="alert"><${Icon} name="alert" />This project was closed<span>It was taken off dbman’s list. Run <code>dbman</code> in its folder to open it again.</span></div>`}
    ${S.info.configError && html`<div class="guard plain" role="alert"><${Icon} name="alert" />${S.info.config || 'dbman.yaml'} has a problem<span>${S.info.configError}. The last version that worked is in use.</span></div>`}
    ${here && d.production && !d.readOnly && html`<div class="guard"><${Icon} name="lock" />Production database<span>${why ? 'Read-only until you unlock it.' : `Unlocked until ${clock(d.unlocked)}. Every change needs a review.`}</span><button type="button" onClick=${() => (why ? open('unlock', { db: d.name }) : lockAgain(d.name))}>${why ? 'Unlock editing' : 'Lock again'}</button></div>`}
    ${here && d.readOnly && html`<div class=${cx('guard', !d.production && 'calm')}><${Icon} name="lock" />${d.production ? 'Production database' : 'Read-only database'}<span>${S.info.config || 'dbman.yaml'} sets readOnly for ${d.name}, so nothing can be changed here.</span></div>`}
    <${Switched} />
  </div>`
}

// Switched tells of a Git branch change: one line for the databases that stay
// as they are, and one for each that had other data on this branch
function Switched() {
  const all = S.info.switched || [], quiet = all.filter((s) => !s.entry), kept = quiet.filter((s) => s.kept)
  const ok = act(async (...list) => {
    const names = list.map((s) => s.db) // a poll may have replaced the objects by the time this is answered
    await api('/switched?' + new URLSearchParams(names.map((n) => ['db', n])), { method: 'DELETE' })
    S.info.switched = S.info.switched.filter((s) => !names.includes(s.db))
    draw()
  })
  return html`${quiet.length > 0 && html`<div class="guard calm" key="quiet"><${Icon} name="branch" />Git branch: ${quiet[0].to}<span>${kept.length ? `${and(kept.map((s) => s.db))} ${kept.length > 1 ? 'were' : 'was'} copied as ${kept[0].from} left ${kept.length > 1 ? 'them' : 'it'}. ` : ''}${quiet.filter((s) => s.note).map((s) => s.note + '. ')}There is no copy from ${quiet[0].to} yet, so nothing was changed.</span>
    <button type="button" class="quiet" onClick=${() => ok(...quiet)}>OK</button></div>`}
  ${all.filter((s) => s.entry).map((s) => html`<div class="guard calm" key=${s.db}><${Icon} name="branch" />Git branch: ${s.to}<span>${s.kept ? `${s.db} was copied as ${s.from} left it. ` : s.note + '. '}${s.to} had its own data, from ${clock(s.at)}.</span>
    <button type="button" onClick=${() => goBack(s.db, s.entry)}>Use ${s.to}’s data</button><button type="button" class="quiet" onClick=${() => ok(s)}>Keep this data</button></div>`)}`
}

// ---------- dialogs that belong to the shell ----------

export function Pick() {
  useEffect(() => { loadDbs().catch(() => {}) }, [])
  return html`<${Dialog} title="Switch database" foot=${html`<${B} onClick=${() => { S.over = null; draw() }}>Cancel<//><${B} primary icon="plus" onClick=${() => open('addDb')}>Add database<//>`}>
    ${S.dbs.map((d) => html`<button type="button" key=${d.name} class="dbpick wide" style=${{ '--c': colorOf(d.name) }} onClick=${() => { S.over = null; openDb(d.name) }}><span class="dot"></span><div><strong>${d.name}</strong><small>${productOf(d)}${d.connected ? ', ' + plural(d.tables, 'table') : ''}</small></div>${d.error && html`<${Pill} kind="bad" title=${d.error}>${d.missing ? 'No file yet' : 'Can’t connect'}<//>`}${d.production && html`<${Pill} kind="bad">Production<//>`}${d.name === S.db && html`<${Icon} name="check" />`}</button>`)}
    ${!S.dbs.length && html`<p class="muted">No databases yet.</p>`}
  <//>`
}

export function Unlock({ over }) {
  const [name, setName] = useState('')
  const [error, setError] = useState(null)
  const send = async (e) => {
    e.preventDefault()
    try {
      const { until } = await post(dbPath(over.db, 'unlock'), { name })
      dbOf(over.db).unlocked = until
      S.over = null
      say(`${over.db} is unlocked for 15 minutes`)
    } catch (e) { setError(e) }
  }
  return html`<form onSubmit=${send}><${Dialog} title=${`Unlock ${over.db}?`} text="You are about to edit a live database. Type its name to continue." foot=${html`<${B} onClick=${() => { S.over = null; draw() }}>Cancel<//><button class="b p" disabled=${name.trim() !== over.db}>Unlock for 15 minutes</button>`}>
    <label class="f"><span>Database name</span><input class="in" placeholder=${over.db} autocomplete="off" spellcheck="false" value=${name} onInput=${(e) => setName(e.target.value)} /></label>
    ${error && html`<div class="note bad"><${Icon} name="alert" /><span>${error.message}</span></div>`}
  <//></form>`
}

export function Confirm({ over }) {
  return html`<${Dialog} title=${over.title} text=${over.text} foot=${html`<${B} onClick=${() => { S.over = null; draw() }}>Cancel<//><${B} primary=${!over.danger} danger=${over.danger} data-focus onClick=${act(over.run)}>${over.yes}<//>`} />`
}

// ---------- palette ----------

let saved = []

function items() {
  const out = []
  const dbs = [...S.dbs].sort((a, b) => (b.name === S.db) - (a.name === S.db))
  for (const d of dbs) for (const t of schemaOf(d.name)?.tables || []) out.push([t.name, d.name, tableIcon(t), () => openTable(d.name, t.name), colorOf(d.name)])
  for (const d of dbs) if (!schemaOf(d.name)) out.push([d.name, 'Database', 'db', () => openDb(d.name), colorOf(d.name)])
  if (S.db) {
    for (const q of saved) out.push([q.name, 'Saved query', 'file', () => openSql(S.db, q)])
    out.push(
      ['New SQL query', S.db, 'sql', () => openSql(S.db)],
      ['Create a table', S.db, 'plus', () => guard() && open('structure', { op: 'createTable', db: S.db })],
      ['Show the diagram', S.db, 'dia', () => go(routes.page('diagram', S.db))],
      ['Take a snapshot', S.db, 'hist', () => (dbOf().snapshots ? open('snapshot', { db: S.db }) : go(routes.page('snapshots', S.db)))],
      ['Undo a change', S.db, 'undo', () => go(routes.page('snapshots', S.db))],
      ['Import a CSV or JSON file', S.db, 'up', () => guard() && open('import', { db: S.db, table: S.tab?.table })],
      ['Write a migration', S.db, 'file', () => open('migration', { db: S.db })],
    )
  }
  out.push(
    ['Turn auto-sync ' + (S.settings.autoSync ? 'off' : 'on'), 'Setting', 'check', toggleAuto],
    [S.settings.hide ? 'Show private columns' : 'Hide private columns', 'Setting', S.settings.hide ? 'view' : 'hide', () => set({ hide: !S.settings.hide })],
    ['Add a database', '', 'plug', () => open('addDb')],
    ['Databases', '', 'plug', () => go(routes.page('databases'))],
    ['Settings', '', 'gear', () => go(routes.page('settings'))],
    ['All projects', '', 'home', () => visit('/')],
  )
  return out
}

export function Palette() {
  const [q, setQ] = useState('')
  const [at, setAt] = useState(0)
  const list = useRef(null)
  useEffect(() => {
    api('/queries').then((x) => { saved = x; draw() }, () => {})
    for (const d of S.dbs) if (!S.schemas[d.name] && !d.error && d.connected) loadSchema(d.name)
  }, [])
  useEffect(() => { list.current.querySelector('.on')?.scrollIntoView({ block: 'nearest' }) }, [at])
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const found = items().filter(([l, k]) => words.every((w) => (l + ' ' + k).toLowerCase().includes(w)))
  if (words.length) found.sort((a, b) => b[0].toLowerCase().startsWith(words[0]) - a[0].toLowerCase().startsWith(words[0]))
  const some = found.slice(0, 60)
  const pick = (it) => { S.over = null; draw(); act(it[3])() }
  const keys = (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); setAt((at + (e.key === 'ArrowDown' ? 1 : -1) + some.length) % Math.max(1, some.length)) }
    if (e.key === 'Enter' && some[at]) { e.preventDefault(); pick(some[at]) }
  }
  return html`<${Dialog} class="pal" label="Search">
    <input data-focus placeholder="Go to a table or do something" autocomplete="off" spellcheck="false" role="combobox" aria-expanded="true" aria-controls="pl" aria-activedescendant=${'pl' + at} aria-label="Search" value=${q} onInput=${(e) => { setQ(e.target.value); setAt(0) }} onKeyDown=${keys} />
    <ul id="pl" role="listbox" ref=${list}>${some.map((it, i) => html`<li key=${it[0] + it[1]} id=${'pl' + i} role="option" aria-selected=${i === at} class=${i === at ? 'on' : ''} onMouseMove=${() => i !== at && setAt(i)} onClick=${() => pick(it)}><${Icon} name=${it[2]} /><span class="cut">${it[0]}</span>${it[1] && html`<small>${it[4] && html`<span class="dot" style=${{ '--c': it[4] }}></span>`}${it[1]}</small>`}</li>`)}${!some.length && html`<li class="muted none">Nothing matches.</li>`}</ul>
    <div class="hint"><kbd>↑</kbd> <kbd>↓</kbd> to move, <kbd>Enter</kbd> to open, <kbd>${mod} K</kbd> from anywhere</div>
  <//>`
}
