// The Databases screen: what the project uses, adding more, and files that are
// dropped on the page
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural, bytes, useLoad } from './lib.js'
import { api, post, dbPath, upload } from './api.js'
import { S, draw, say, act, open, shut, openDb, openWindow, colorOf, productOf, products, routes, loadDbs, loadSchema, schemaOf } from './state.js'
import { B, Head, Pill, Dialog, Cancel, Field, Note, Failure } from './ui.js'

export function Databases() {
  const dbs = useLoad(loadDbs, [])
  const found = useLoad(() => api('/found'), [S.dbs.length])
  const [busy, setBusy] = useState('')
  const create = act(async (d) => {
    setBusy(d.name)
    try { await post(dbPath(d.name, 'create')); await loadDbs(); await loadSchema(d.name); openDb(d.name) } finally { setBusy('') }
  })
  return html`<div class="pad"><${Head} title="Databases" pills=${html`<${Pill}>${S.dbs.length}<//>`} text=${S.info.config ? `Everything in this project’s ${S.info.config}. Open as many as you like side by side.` : 'This folder has no dbman.yaml yet. Adding a database makes one, so your team gets the same setup.'}><${B} icon="refresh" aria-label="Check again" title="Check again" onClick=${dbs.reload} /><${B} primary icon="plus" onClick=${() => open('addDb')}>Add database<//><//>
    ${dbs.error && html`<${Failure} error=${dbs.error} />`}
    <div class="conns">${S.dbs.map((d) => html`<div key=${d.name} class="card conn" style=${{ '--c': colorOf(d.name) }}><h2><span class="cut">${d.name}</span><span class="sp"></span>${d.connected ? html`<${Pill} kind="ok">Connected<//>` : d.missing ? html`<${Pill} kind="warn">No file yet<//>` : d.error ? html`<${Pill} kind="bad">Can’t connect<//>` : html`<${Pill}>Checking…<//>`}</h2>
        <div class="mono muted wrap">${d.display}</div>
        ${d.error && !d.missing && html`<p class="small bad">${d.error}</p>`}
        <div class="row"><${Pill}>${productOf(d)}<//>${d.connected && html`<${Pill}>${plural(d.tables, 'table')}<//>`}${d.size > 0 && html`<${Pill}>${bytes(d.size)}<//>`}${d.production && html`<${Pill} kind="bad">Production<//>`}${d.readOnly && html`<${Pill} kind="warn" icon="lock">Read-only<//>`}${!d.saved && html`<${Pill}>This run only<//>`}</div>
        <div class="row">${d.missing ? html`<${B} small icon="plus" disabled=${busy === d.name || d.readOnly} onClick=${() => create(d)}>Create the file<//>` : html`<${B} small disabled=${!d.connected} onClick=${() => openDb(d.name)}>Open<//><${B} quiet small icon="open" disabled=${!d.connected} onClick=${async () => { if (!schemaOf(d.name)) await loadSchema(d.name); const t = schemaOf(d.name)?.tables[0]; openWindow(t ? routes.table(d.name, t.name) : routes.page('diagram', d.name)) }}>New window<//>`}
          ${!d.saved && html`<span class="sp"></span><${B} quiet small icon="x" aria-label=${`Close ${d.name}`} title="Close it. The database itself stays." onClick=${act(async () => { await api('/db/' + encodeURIComponent(d.name), { method: 'DELETE' }); S.tabs = S.tabs.filter((t) => t.db !== d.name); delete S.pending[d.name]; if (S.db === d.name) S.db = null; await loadDbs() })} />`}</div></div>`)}
      <button type="button" class="drop" onClick=${() => open('addDb')}><${Icon} name="down" /><span>Drop a .sqlite file here,<br />or add a database</span></button></div>
    ${found.data?.length > 0 && html`<div class="card"><h2>Found in this project</h2>${found.data.map((f, i) => html`<div class="foundrow" key=${i}><${Icon} name="db" /><div><strong>${f.name}</strong> <${Pill}>${products[f.type]}<//><div class="mono muted small wrap">${f.path || f.url || `${f.host}/${f.database}`}${f.size ? `, ${bytes(f.size)}` : ''}${f.from && f.from !== f.path ? `, from ${f.from}` : ''}</div></div><${B} small icon="plus" onClick=${() => open('addDb', { start: f })}>Add<//></div>`)}</div>`}
  </div>`
}

// ---------- dropping a file ----------

export function DropZone() {
  const [over, setOver] = useState(false)
  useEffect(() => {
    let depth = 0
    const files = (e) => e.dataTransfer?.types.includes('Files')
    const on = {
      dragenter: (e) => { if (files(e)) { depth++; setOver(true) } },
      dragleave: (e) => { if (files(e) && --depth <= 0) { depth = 0; setOver(false) } },
      dragover: (e) => { if (files(e)) e.preventDefault() },
      drop: (e) => { if (!files(e)) return; e.preventDefault(); depth = 0; setOver(false); act(took)(e.dataTransfer.files[0]) },
    }
    for (const [k, f] of Object.entries(on)) addEventListener(k, f)
    return () => { for (const [k, f] of Object.entries(on)) removeEventListener(k, f) }
  }, [])
  return over && html`<div class="dropping"><div><${Icon} name="down" /><strong>Drop it here</strong><span>A SQLite file opens. A CSV or JSON file is imported.</span></div></div>`
}

async function took(file) {
  if (!file) return
  const head = new Uint8Array(await file.slice(0, 15).arrayBuffer())
  if (String.fromCharCode(...head) !== 'SQLite format 3') {
    if (/\.(csv|tsv|json|ndjson|jsonl)$/i.test(file.name)) {
      if (!S.db) return say('Open a database first, then drop the file again')
      return open('import', { db: S.db, table: S.tab?.kind === 'table' ? S.tab.table : '', file })
    }
    return say('That isn’t a SQLite, CSV or JSON file', { bad: true })
  }
  const at = await post('/files/find', { name: file.name, size: file.size })
  if (at.length) return open('addDb', { start: { type: 'sqlite', path: at[0], name: file.name.replace(/\.[^.]+$/, '') } })
  open('dropped', { file })
}

export function DroppedDialog({ over: { file } }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const go = async () => {
    setBusy(true)
    try {
      const { path } = await upload('/files/upload?name=' + encodeURIComponent(file.name), file)
      open('addDb', { start: { type: 'sqlite', path, name: file.name.replace(/\.[^.]+$/, '') } })
    } catch (e) { setError(e); setBusy(false) }
  }
  return html`<${Dialog} title=${`Copy ${file.name} into the project?`} text="Browsers don’t say where a dropped file is, and it isn’t in this project. dbman can work on a copy of it here." foot=${html`<${Cancel} /><${B} onClick=${() => open('addDb', { start: { type: 'sqlite', path: '', name: file.name.replace(/\.[^.]+$/, '') } })}>Type its path<//><${B} primary data-focus disabled=${busy} onClick=${go}>${busy ? 'Copying…' : `Copy it (${bytes(file.size)})`}<//>`}>
    ${error && html`<${Failure} error=${error} />`}<${Note}>Changes go to the copy. To work on the original file, type its path instead.<//><//>`
}

// ---------- adding a database ----------

export function AddDialog({ over }) {
  const from = over.start || {}
  const [c, setC] = useState({ type: from.type || 'sqlite', name: from.name || '', path: from.path ?? '', url: from.url || '', host: from.host || '', port: from.port || '', database: from.database || '', user: from.user || '', password: from.password || '', readOnly: false, production: false })
  const [way, setWay] = useState(from.host ? 'fields' : 'url')
  const [save, setSave] = useState(true)
  const [make, setMake] = useState(!over.start)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState(null)
  const [ok, setOk] = useState(null)
  const file = useRef(null)
  const put = (more) => { setC({ ...c, ...more }); setError(null); setOk(null) }
  const lite = c.type === 'sqlite'
  const body = () => {
    const b = { name: c.name.trim(), type: c.type }
    const keys = lite ? ['path'] : way === 'url' ? ['url'] : ['host', 'port', 'database', 'user', 'password']
    for (const k of keys) if (c[k]) b[k] = c[k]
    if (c.readOnly) b.readOnly = true
    if (c.production) b.production = true
    return b
  }
  const typed = (t) => t.replace(/\$\{\w+(?::-([^}]*))?\}/g, (_, or) => or || '') // a variable's default is text in the file too
  const plain = !lite && (way === 'url' ? /:\/\/[^@/]*:[^@]+@|[?&]\w*(password|passwd|pwd)=[^&#]/i.test(typed(c.url)) : typed(c.password) !== '')
  const test = async () => {
    setBusy('test')
    setError(null)
    try { setOk(await post('/dbs/test', body())) } catch (e) { setError(e) }
    setBusy('')
  }
  const send = async (e) => {
    e.preventDefault()
    setBusy('add')
    setError(null)
    try {
      const { name } = await post('/dbs', { ...body(), save, create: lite && make })
      S.over = null
      Object.assign(S.info, await api('/info'))
      await loadDbs()
      await loadSchema(name)
      const d = S.dbs.find((x) => x.name === name)
      if (d?.connected) openDb(name)
      else { location.hash = '#/databases'; draw() }
      say(save ? `${name} is in ${S.info.config || 'dbman.yaml'}` : `${name} is open for this run`)
    } catch (e) { setError(e); setBusy('') }
  }
  const sample = c.type === 'pgsql' ? 'postgres://user:${DB_PASSWORD}@localhost:5432/app' : 'mysql://user:${DB_PASSWORD}@localhost:3306/app'
  const ready = c.name.trim() && (lite ? c.path.trim() : way === 'url' ? c.url.trim() : c.host.trim() && c.database.trim())
  return html`<form onSubmit=${send}><${Dialog} title="Add a database" text=${save ? `It is saved to ${S.info.config || 'dbman.yaml'}, the same as running dbman add.` : 'It is open until dbman stops, and isn’t written to a file.'} foot=${html`<${B} quiet disabled=${!ready || !!busy} onClick=${test}>${busy === 'test' ? 'Connecting…' : 'Test it'}<//><span class="sp"></span><${Cancel} /><button class="b p" disabled=${!ready || !!busy}>${busy === 'add' ? 'Adding…' : 'Add and open'}</button>`}>
    <div class="seg" role="group" aria-label="Kind of database">${Object.entries(products).map(([k, l]) => html`<button type="button" key=${k} class=${c.type === k ? 'on' : ''} aria-pressed=${c.type === k} onClick=${() => put({ type: k })}>${k === 'mysql' ? 'MySQL or MariaDB' : l}</button>`)}</div>
    <${Field} label="Name"><input class="in" placeholder=${lite ? 'shop' : 'staging'} autocomplete="off" spellcheck="false" value=${c.name} onInput=${(e) => put({ name: e.target.value })} /><//>
    ${lite ? html`<${Field} label="File" note=${html`From the project’s folder, or a full path. You can use variables, such as \${DB_PATH}`}><input class="in mono" placeholder="./data/shop.sqlite" autocomplete="off" spellcheck="false" value=${c.path} onInput=${(e) => put({ path: e.target.value })} /><//>
      <label class="check"><input type="checkbox" checked=${make} onChange=${(e) => setMake(e.target.checked)} /> Create the file if it doesn’t exist</label>` : html`
      <div class="seg" role="group" aria-label="How to describe it"><button type="button" class=${way === 'url' ? 'on' : ''} onClick=${() => setWay('url')}>One address</button><button type="button" class=${way === 'fields' ? 'on' : ''} onClick=${() => setWay('fields')}>Separate fields</button></div>
      ${way === 'url' ? html`<${Field} label="Address" note="A variable such as \${DATABASE_URL} works too. dbman reads .env files."><input class="in mono" placeholder=${sample} autocomplete="off" spellcheck="false" value=${c.url} onInput=${(e) => put({ url: e.target.value })} /><//>` : html`<div class="two">
        ${[['host', 'Host', 'localhost'], ['port', 'Port', c.type === 'pgsql' ? '5432' : '3306'], ['database', 'Database', 'app'], ['user', 'User', c.type === 'pgsql' ? 'postgres' : 'root']].map(([k, l, p]) => html`<${Field} key=${k} label=${l}><input class="in mono" placeholder=${p} autocomplete="off" spellcheck="false" value=${c[k]} onInput=${(e) => put({ [k]: e.target.value })} /><//>`)}</div>
        <${Field} label="Password"><input class="in mono" type=${c.password.includes('${') ? 'text' : 'password'} placeholder="\${DB_PASSWORD}" autocomplete="off" value=${c.password} onInput=${(e) => put({ password: e.target.value })} /><//>`}`}
    ${plain && save && html`<${Note} kind="warn" icon="alert">${S.info.config || 'dbman.yaml'} is usually committed, and this puts the password in it. Keep the password in .env and write a variable here, such as \${DB_PASSWORD}.<//>`}
    <div class="checks"><label class="check"><input type="checkbox" checked=${save} onChange=${(e) => setSave(e.target.checked)} /> Save it to ${S.info.config || 'dbman.yaml'}</label>
      <label class="check"><input type="checkbox" checked=${c.production} onChange=${(e) => put({ production: e.target.checked })} /> This is production: ask before unlocking it</label>
      <label class="check"><input type="checkbox" checked=${c.readOnly} onChange=${(e) => put({ readOnly: e.target.checked })} /> Never change anything in it</label></div>
    ${error && html`<${Failure} error=${error} />`}
    ${ok && html`<${Note} kind="ok" icon="check">It works${ok.tables >= 0 ? `: ${ok.version}, ${plural(ok.tables, 'table')}` : ''}.<//>`}
  <//></form>`
}
