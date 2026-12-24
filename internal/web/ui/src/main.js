// dbman's web UI. State lives in state.js; this puts the screens together.
import { render } from 'preact'
import { useReducer, useEffect } from 'preact/hooks'
import { html, Mark } from './lib.js'
import { signIn, hasToken, onToken, project } from './api.js'
import { S, onDraw, draw, start, resume, fail, open, tableOf, go, routes, review, countChanges, auto, sync } from './state.js'
import { Menu, Toast, Failure, Empty } from './ui.js'
import { Side, Tabs, Banners, Pick, Unlock, Confirm, Palette } from './shell.js'
import { Rows, Bar, rowsOf, placeOf } from './rows.js'
import { Drawer, CellDialog, FilterDialog, BulkDialog, ReviewDialog, BackDialog, SnapshotDialog, ExportDialog } from './dialogs.js'
import { Structure, StructureDialog } from './structure.js'
import { SqlPage, SaveQueryDialog, ScriptDialog } from './sql.js'
import { Diagram } from './diagram.js'
import { Snapshots, MigrationDialog } from './history.js'
import { Databases, AddDialog, DropZone, DroppedDialog } from './databases.js'
import { Settings } from './settings.js'
import { ImportDialog } from './import.js'
import { Home, startHome } from './home.js'
import { native } from './native.js'
import { again, report } from './menus.js'
import './style.css'

const dialogs = {
  pick: Pick, unlock: Unlock, confirm: Confirm, palette: Palette, cell: CellDialog, filter: FilterDialog, bulk: BulkDialog, review: ReviewDialog, back: BackDialog,
  snapshot: SnapshotDialog, export: ExportDialog, structure: StructureDialog, saveQuery: SaveQueryDialog, script: ScriptDialog, migration: MigrationDialog,
  addDb: AddDialog, dropped: DroppedDialog, import: ImportDialog,
}

function Page() {
  if (S.view === 'tab' && S.tab?.kind === 'sql') return html`<${SqlPage} key=${S.tab.id} t=${S.tab} />`
  if (S.view === 'tab' && S.tab) {
    const t = S.tab, table = tableOf(t.db, t.table), sc = S.schemas[t.db]
    const show = (view) => go(routes.table(t.db, t.table, view))
    if (sc?.error && !sc.data) return html`<div class="pad"><${Failure} error=${sc.error} /></div>`
    if (sc?.data && !table && !sc.loading) return html`<div class="pad"><${Empty} icon="table" title=${`There is no table named ${t.table} in ${t.db}`}>It may have been renamed or dropped.<//></div>`
    return t.view === 'structure' ? html`<${Structure} key=${t.id} t=${t} table=${table} go=${show} />` : html`<${Rows} key=${t.id} t=${t} table=${table} go=${show} />`
  }
  if (S.view === 'diagram') return html`<${Diagram} key=${S.db} />`
  if (S.view === 'snapshots' && S.db) return html`<${Snapshots} key=${S.db} />`
  if (S.view === 'databases') return html`<${Databases} />`
  if (S.view === 'settings') return html`<${Settings} />`
  return null
}

function keys(e) {
  const cmd = e.metaKey || e.ctrlKey
  if (cmd && !e.altKey && e.key.toLowerCase() === 'k') { e.preventDefault(); return S.over?.kind === 'palette' ? null : open('palette') }
  if (cmd && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 's' && !e.defaultPrevented) {
    e.preventDefault()
    // an edit still being typed counts
    if (document.activeElement?.matches('input, textarea') && !S.over) document.activeElement.blur()
    if (!S.over && S.db && countChanges(S.db)) auto(S.db) ? sync(S.db, true) : review(S.db)
  }
  if (e.key === 'Escape' && S.side) { S.side = false; draw() }
}

function App() {
  const [, tick] = useReducer((n) => n + 1, 0)
  useEffect(() => { addEventListener('keydown', keys); return () => removeEventListener('keydown', keys) }, [])
  onDraw(tick)
  useEffect(report)
  if (S.fatal) return html`<div class="fatal"><span class="logo"><${Mark} /></span>${S.fatal.status === 401 || S.fatal.code === 'offline'
    ? native ? html`<h1>dbman isn’t running</h1><button type="button" class="b p" onClick=${again}>Start it</button>` : html`<h1>Open dbman from the terminal</h1><p>${S.fatal.code === 'offline' ? 'dbman isn’t running.' : 'This page has no key for dbman.'} Run <code>dbman</code> in a terminal, and it opens here.</p>`
    : html`<h1>${S.fatal.code === 'closed' ? 'This project isn’t open' : 'This project can’t be opened'}</h1><p>${S.fatal.code === 'closed' ? html`Run <code>dbman</code> in its folder, or choose another one.` : S.fatal.message}</p><a class="b p" href="/">All projects</a>`}</div>`
  if (S.home) return html`<${Home} /><${Toast} /><${Menu} />`
  if (!S.info) return html`<div class="fatal muted">Loading…</div>`
  const Over = S.over && dialogs[S.over.kind], d = S.drawer
  const showDrawer = d && S.view === 'tab' && S.tab === d.t && d.t.view === 'rows' && tableOf(d.t.db, d.t.table) && d.t.data
  // the row as it is now, for one that was saved or loaded again
  const row = showDrawer && rowsOf(d.t)[placeOf(d.t, d.row)]
  if (showDrawer) row ? (d.row = row) : (S.drawer = null)
  const name = S.view === 'tab' && S.tab ? `${S.tab.kind === 'sql' ? S.tab.name || 'New query' : S.tab.table} · ${S.tab.db}` : S.view === 'home' ? '' : S.view[0].toUpperCase() + S.view.slice(1)
  document.title = `${name || S.info.project} · ${name ? S.info.project : 'dbman'}`
  return html`<div class="app"><${Side} />${S.side && html`<div class="shade" onClick=${() => { S.side = false; draw() }}></div>`}
      <main><${Tabs} /><${Banners} /><div id="page"><${Page} /></div><${Bar} /></main></div>
    ${row && html`<${Drawer} key="drawer" t=${d.t} table=${tableOf(d.t.db, d.t.table)} row=${row} />`}
    ${Over && html`<${Over} key=${S.over.kind + (S.over.op || '') + (S.over.id || '')} over=${S.over} />`}
    <${Menu} /><${Toast} /><${DropZone} />`
}

const fatal = (e) => { S.fatal = e; draw() }
render(html`<${App} />`, document.getElementById('app'))
const begin = () => (project ? start() : startHome())
signIn().then(() => (hasToken() ? begin() : fatal({ status: 401 }))).catch(fatal)
// dbman was started again, and another page has its key
onToken(() => (S.info ? resume().catch(fail) : location.reload()))
// a link pasted over this page's address signs in again
addEventListener('hashchange', () => {
  if (!/^#(token|code)=/.test(location.hash)) return
  if (!S.info) return location.reload()
  signIn().then(resume).catch(fail)
})
