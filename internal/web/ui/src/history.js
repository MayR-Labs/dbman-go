// The Snapshots screen: everything done to a database, and going back. Also
// the dialog that turns structure changes into a migration file.
import { useEffect, useState } from 'preact/hooks'
import { html, cx, clock, day, bytes, plural, useLoad, maskSql } from './lib.js'
import { api, post, dbPath } from './api.js'
import { S, draw, say, act, open, shut, dbOf, locked, goBack, products, useInfo } from './state.js'
import { B, Head, Pill, Failure, Empty, Dialog, Cancel, Field, Note, copy } from './ui.js'
import { Sql } from './lib.js'

export function Snapshots() {
  const db = S.db, d = dbOf(db)
  const h = useLoad(() => api(dbPath(db, 'history')), [db, S.version[db]])
  useInfo([db, S.version[db]])
  const no = locked(db), items = h.data || []
  const days = []
  for (const x of items) {
    const name = day(x.at)
    if (days[days.length - 1]?.[0] !== name) days.push([name, []])
    days[days.length - 1][1].push(x)
  }
  const big = d.snapshots && d.size > S.info.maxSizeMB * 2 ** 20
  const text = d.snapshots
    ? big ? `${db} is larger than ${S.info.maxSizeMB} MB, so dbman doesn’t copy it before each change. It keeps the earlier values of the rows it changes instead, so you can undo those.`
      : `dbman copies ${db} before every change, so you can go back. The newest ${S.info.keep} automatic copies are kept; ones you take yourself stay until you delete them.`
    : `For ${products[d.type]}, dbman keeps the earlier values of the rows it changes, so you can undo row changes one by one. Changes to a table’s structure and SQL you type yourself can’t be undone here.`
  const structure = items.some((x) => x.structure && x.active)
  return html`<div class="pad"><${Head} title="Snapshots" text=${text}>
      ${structure && html`<${B} icon="file" onClick=${() => open('migration', { db })}>Write a migration<//>`}
      ${d.snapshots && html`<${B} primary icon="plus" onClick=${() => open('snapshot', { db })}>Take a snapshot<//>`}<//>
    ${h.error && html`<${Failure} error=${h.error} />`}
    ${days.map(([name, list]) => html`<div class="card" key=${name}><h2>${name}</h2>${list.map((x) => html`<${Entry} key=${x.id} db=${db} x=${x} no=${no} />`)}</div>`)}
    ${h.data && !items.length && html`<div class="card"><${Empty} icon="hist" title="No changes yet">What you change in ${db} is listed here, with a way back.<//></div>`}
    <p class="muted small">Snapshots hold real data, so they stay on this computer in <span class="mono">${S.info.stateDir}</span>, readable only by you. They use ${bytes(S.info.used)} of the ${bytes(S.info.maxTotalMB * 2 ** 20)} allowed.</p></div>`
}

function Entry({ db, x, no }) {
  const [all, setAll] = useState(false)
  const lines = all ? x.sql : x.sql.slice(0, 3), sql = lines.join('\n')
  const label = x.kind === 'change' ? (x.latest ? 'Undo' : 'Go back') : x.kind === 'back' ? 'Reverse' : 'Go back'
  const mine = x.kind === 'manual' || x.kind === 'branch'
  return html`<div class=${cx('snap', x.kind === 'change' && !x.active && 'gone')}><span class="mono muted">${clock(x.at)}</span>
    <div><strong>${S.settings.hide ? maskSql(x.what) : x.what}</strong> ${x.kind === 'manual' && html`<${Pill} kind="ac">Yours<//>`}${x.branch && html` <${Pill} icon="branch">${x.branch}<//>`}${x.kind === 'change' && !x.active && html` <${Pill}>Undone<//>`}
      ${lines.length > 0 && html`<pre><${Sql} text=${sql.length > 4000 && !all ? sql.slice(0, 4000) + '…' : sql} hide=${S.settings.hide} /></pre>`}
      ${(x.sql.length > 3 || (sql.length > 4000 && !all)) && html`<button type="button" class="tiny" onClick=${() => setAll(!all)}>${all ? 'Show less' : `and ${x.sql.length - 3 > 0 ? x.sql.length - 3 + ' more' : 'the rest'}`}</button>`}</div>
    <div class="do">${x.can ? html`<${B} small icon="undo" disabled=${!!no} title=${no ? 'Unlock the database first' : ''} onClick=${() => goBack(db, x.id)}>${label}<//>` : html`<span class="muted small">${x.why ? x.why[0].toUpperCase() + x.why.slice(1) : ''}</span>`}
      ${mine && html`<${B} small quiet icon="trash" aria-label="Delete this snapshot" title=${`Delete this snapshot (${bytes(x.size || 0)})`} onClick=${() => open('confirm', { title: 'Delete this snapshot?', text: `“${x.what}” from ${day(x.at)}, ${clock(x.at)}. ${db} itself stays as it is.`, yes: 'Delete', danger: true, run: async () => { await api(dbPath(db, `history/${x.id}`), { method: 'DELETE' }); shut(); Object.assign(S.info, await api('/info')); S.version[db] = (S.version[db] || 0) + 1; draw() } })} />`}</div></div>`
}

const styles = { sql: 'Plain SQL', goose: 'goose', 'golang-migrate': 'golang-migrate', laravel: 'Laravel' }

export function MigrationDialog({ over: { db } }) {
  const [list, setList] = useState(null)
  const [on, setOn] = useState({})
  const [name, setName] = useState('')
  const [style, setStyle] = useState(S.info.migrations.style)
  const [out, setOut] = useState(null)
  const [error, setError] = useState(null)
  useEffect(() => {
    api(dbPath(db, 'migration')).then(({ changes }) => {
      setList(changes)
      const fresh = changes.filter((c) => !c.done)
      setOn(Object.fromEntries(fresh.map((c) => [c.id, true])))
      if (fresh.length) setName(fresh[0].what)
    }, setError)
  }, [])
  const ids = (list || []).filter((c) => on[c.id]).map((c) => c.id), body = { ids, name, style }
  useEffect(() => {
    if (!ids.length || !name.trim()) return setOut(null)
    const timer = setTimeout(() => post(dbPath(db, 'migration'), body).then((r) => { setOut(r); setError(null) }, setError), 150)
    return () => clearTimeout(timer)
  }, [JSON.stringify(body)])
  const write = act(async () => {
    try {
      const r = await post(dbPath(db, 'migration'), { ...body, write: true })
      shut()
      say(`Wrote ${r.dir}/${r.files.map((f) => f.name).join(' and ')}`)
    } catch (e) { setError(e) }
  })
  return html`<${Dialog} wide title="Write a migration" text="Turns structure changes made in dbman into a file for your migration tool. The database isn’t touched." foot=${html`${out && html`<${B} quiet icon="copy" onClick=${() => copy(out.files.map((f) => f.content).join('\n'), 'Copied')}>Copy<//>`}<span class="sp"></span><${Cancel} /><${B} primary icon="file" disabled=${!out || !!error} onClick=${write}>Write ${out?.files.length > 1 ? 'files' : 'file'}<//>`}>
    ${error && html`<${Failure} error=${error} />`}
    ${list && !list.length && html`<${Note}>No structure changes were made to ${db} with dbman yet.<//>`}
    ${list?.length > 0 && html`<div class="picks tall">${list.map((c) => html`<label key=${c.id} class=${cx('check', on[c.id] && 'on')}><input type="checkbox" checked=${!!on[c.id]} onChange=${(e) => setOn({ ...on, [c.id]: e.target.checked })} /> <span>${c.what}</span><small class="faint">${day(c.at)}, ${clock(c.at)}${c.done ? ', in a file already' : ''}</small></label>`)}</div>
      <div class="two"><${Field} label="Name"><input class="in" value=${name} onInput=${(e) => setName(e.target.value)} /><//><${Field} label="For"><select class="in" onChange=${(e) => setStyle(e.target.value)}>${S.info.migrations.styles.map((s) => html`<option key=${s} value=${s} selected=${s === style}>${styles[s] || s}</option>`)}</select><//></div>
      ${out?.files.map((f) => html`<div key=${f.name}><p class="mono small muted wrap">${out.dir}/${f.name}</p><pre class="code"><${Sql} text=${f.content} /></pre></div>`)}`}
  <//>`
}
