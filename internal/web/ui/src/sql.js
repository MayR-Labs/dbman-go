// The SQL editor screen: run, explain, save, and what came back
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural, mod, clock, maskSql, useLoad } from './lib.js'
import { api, post, dbPath } from './api.js'
import { S, draw, say, act, open, shut, dbOf, locked, guard, looksHidden, keep, openSql, refresh, schemaOf, sqlFor, done } from './state.js'
import { show, isNumber, oneLine, looksPrivate } from './values.js'
import { B, Dialog, Cancel, Field, Pill, Seg, Failure, PlanView, Empty, Note, copy } from './ui.js'
import { Editor } from './editor.js'
import { Chart, canChart } from './chart.js'

export function SqlPage({ t }) {
  const ed = useRef(null)
  const d = dbOf(t.db), sc = schemaOf(t.db)
  const saved = useLoad(() => api('/queries'), [S.version.queries])
  const recent = useLoad(() => api(dbPath(t.db, 'recent')), [t.db, t.ran])
  const [list, setList] = useState(false)

  const run = act(async () => {
    if (t.busy) return
    const sql = ed.current.text()
    if (!sql.trim()) return say('Write a query first')
    t.busy = new AbortController()
    Object.assign(t, { error: null, plan: null })
    draw()
    const from = performance.now()
    try {
      const r = await post(dbPath(t.db, 'query'), { sql }, t.busy.signal)
      if (r.needsWrite) open('script', { db: t.db, sql, plan: r.plan, t })
      else Object.assign(t, { results: r.results, pane: 0, at: Date.now(), took: performance.now() - from })
    } catch (e) {
      if (e.name === 'AbortError') say('Stopped')
      else if (e.code === 'locked') guard(t.db)
      else t.error = e
    }
    Object.assign(t, { busy: null, ran: (t.ran || 0) + 1 })
    draw()
  })
  const explain = act(async () => {
    Object.assign(t, { error: null, plan: null })
    try { t.plan = (await post(dbPath(t.db, 'explain'), { sql: ed.current.text() })).plan } catch (e) { t.error = e }
    draw()
  })
  const save = act(async () => {
    if (!t.sql.trim()) return say('Write a query first')
    if (!t.file) return open('saveQuery', { t })
    await saveQuery(t, t.name)
  })
  const change = (sql) => { t.sql = sql; keep(); draw() }
  const results = t.results || [], r = results[t.pane || 0]
  return html`<div class="sqlp"><div>
      <div class="head"><h1>${t.name || 'New query'}</h1>${t.file && html`<${Pill} kind=${t.sql === t.saved ? 'ac' : 'warn'}>${t.sql === t.saved ? 'Saved in the repo' : 'Edited'}<//>`}<span class="sp"></span>
        <${B} class="narrow" icon="hist" onClick=${() => setList(!list)}>Queries<//>
        <${B} onClick=${explain}>Explain<//><${B} title=${mod + ' S'} onClick=${save}>Save<//>${t.busy ? html`<${B} danger icon="x" onClick=${() => t.busy.abort()}>Stop<//>` : html`<${B} primary icon="play" title=${mod + ' Enter'} onClick=${run}>Run<//>`}</div>
      <${Editor} t=${t} type=${d.type} schema=${sc} api=${ed} onChange=${change} onRun=${run} onSave=${save} />
      <div class="status" id="rs">${t.busy ? html`<span>Running…</span>` : t.error ? html`<${Pill} kind="bad" icon="alert">Failed<//>` : t.plan ? html`<${Pill} kind="ac">Query plan<//>` : results.length ? html`<${Summary} t=${t} r=${r} results=${results} />` : html`<span>${mod} Enter runs everything, or only what you select. SQL that changes data is shown for review first.</span>`}</div>
      <div class="gridwrap" id="res">${t.error ? html`<div class="pad"><${Failure} error=${t.error} /></div>` : t.plan ? html`<pre class="code plan">${t.plan}</pre>` : r && html`<${Result} key=${t.ran + '-' + (t.pane || 0)} t=${t} r=${r} />`}</div>
    </div>
    <section class=${list ? 'open' : ''} aria-label="Queries">
      <h3>Saved queries<${B} quiet small icon="plus" aria-label="New query" title="New query" onClick=${() => openSql(t.db)} /></h3>
      ${saved.error && html`<p class="muted small">${saved.error.message}</p>`}
      ${saved.data?.map((q) => html`<div class="q" key=${q.file}><button type="button" onClick=${() => { setList(false); openSql(t.db, q) }}>${q.name}<small>${q.file}</small></button><${B} quiet small icon="trash" aria-label=${`Delete ${q.name}`} onClick=${() => open('confirm', { title: `Delete “${q.name}”?`, text: `Removes .dbman/queries/${q.file} from the project.`, yes: 'Delete', danger: true, run: async () => { await api('/queries/' + encodeURIComponent(q.file), { method: 'DELETE' }); S.version.queries = (S.version.queries || 0) + 1; for (const x of S.tabs) if (x.file === q.file) Object.assign(x, { file: '', saved: '' }); shut() } })} /></div>`)}
      ${saved.data && !saved.data.length && html`<p class="muted small">Save a query and it becomes a .sql file in the project, for your whole team.</p>`}
      <h3>Recent${recent.data?.length > 0 && html`<${B} quiet small icon="trash" aria-label="Forget recent queries" title="Forget recent queries" onClick=${act(async () => { await api(dbPath(t.db, 'recent'), { method: 'DELETE' }); recent.reload() })} />`}</h3>
      ${recent.data?.slice(0, 30).map((q, i) => html`<button type="button" key=${i} title=${sqlFor(q.sql)} onClick=${() => { setList(false); t.sql.trim() && t.sql !== t.saved ? openSql(t.db, { sql: q.sql }) : change(q.sql) }}><small class=${q.ok ? 'said' : 'said failed'}>${oneLine(sqlFor(q.sql)).slice(0, 120)}</small></button>`)}
      ${recent.data && !recent.data.length && html`<p class="muted small">What you run is listed here, on this computer only.</p>`}
    </section></div>`
}

const secs = (ms) => (ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`)

function Summary({ t, r, results }) {
  const rows = r.columns ? plural(r.rows?.length || 0, 'row') : r.affected != null ? `${plural(r.affected, 'row')} changed` : 'Done'
  return html`${results.length > 1 && html`<label class="inline">Result <select class="in slim" onChange=${(e) => { t.pane = +e.target.value; draw() }}>${results.map((x, i) => html`<option key=${i} value=${i} selected=${i === (t.pane || 0)}>${i + 1}: ${oneLine(sqlFor(x.sql)).slice(0, 50)}</option>`)}</select></label>`}
    <${Pill} kind="ok" icon="check">${rows}<//>${r.more && html`<span>Only the first ${r.rows.length.toLocaleString()} are shown</span>`}<span>${secs(r.ms)}</span><span class="sp"></span>
    ${canChart(r) && html`<${Seg} label="Show the result as" value=${t.chart ? 'chart' : 'rows'} options=${[['rows', 'Rows'], ['chart', 'Chart']]} onChange=${(v) => { t.chart = v === 'chart'; draw() }} />`}
    ${r.columns && html`<${B} small icon="down" onClick=${() => open('export', { db: t.db, sql: r.sql, title: t.name || 'result' })}>Export<//>`}`
}

function Result({ t, r }) {
  const hide = (r.columns || []).map((c) => !!S.settings.hide && looksHidden(t.db, c.name))
  if (!r.columns) return html`<${Empty} icon="check" title=${r.affected != null ? `${plural(r.affected, 'row')} changed` : 'Done'} />`
  if (!r.rows?.length) return html`<${Empty} icon="table" title="No rows" />`
  if (t.chart && canChart(r)) return html`<${Chart} r=${r} hide=${hide} />`
  return html`<table class="grid result"><thead><tr><th class="no"></th>${r.columns.map((c, i) => html`<th key=${i} class=${isNumber(c) ? 'num' : ''}><span>${c.name}${hide[i] && html`<${Icon} name="hide" />`}</span>${c.type && html`<small>${c.type.toLowerCase()}</small>`}</th>`)}</tr></thead>
    <tbody>${r.rows.map((row, y) => html`<tr key=${y}><td class="no">${y + 1}</td>${row.map((v, i) => html`<td key=${i} class=${cx((isNumber(r.columns[i]) || typeof v === 'number') && 'num')} title=${hide[i] ? null : 'Double-click to copy'} onDblClick=${() => !hide[i] && copy(show(v), 'Value copied')}>${v === null ? html`<span class="null">NULL</span>` : hide[i] ? html`<span class="mask">••••••</span>` : oneLine(show(v))}</td>`)}</tr>`)}</tbody></table>`
}

async function saveQuery(t, name) {
  const q = await api('/queries', { method: 'PUT', body: { file: t.file, name, sql: t.sql } })
  Object.assign(t, { name: q.name, file: q.file, saved: t.sql })
  S.version.queries = (S.version.queries || 0) + 1
  keep()
  say(`Saved to .dbman/queries/${q.file}`)
}

export function SaveQueryDialog({ over: { t } }) {
  const [name, setName] = useState(t.name)
  const [error, setError] = useState(null)
  const send = async (e) => {
    e.preventDefault()
    try { await saveQuery(t, name); shut() } catch (e) { setError(e) }
  }
  return html`<form onSubmit=${send}><${Dialog} title="Save this query" text="It becomes a .sql file in .dbman/queries, so your team gets it with the repo." foot=${html`<${Cancel} /><button class="b p" disabled=${!name.trim()}>Save</button>`}>
    ${error && html`<${Failure} error=${error} />`}
    <${Field} label="Name"><input class="in" placeholder="Top customers" maxlength="80" value=${name} onInput=${(e) => setName(e.target.value)} /><//>
  <//></form>`
}

// Review for SQL that changes something
export function ScriptDialog({ over }) {
  const { db, sql, plan, t } = over
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const send = async () => {
    setBusy(true)
    try {
      const r = await post(dbPath(db, 'script'), { sql, expect: plan.hash })
      S.over = null
      Object.assign(t, { results: r.results, pane: 0, error: null, plan: null, ran: (t.ran || 0) + 1 })
      if (r.saved) done(db, r.saved, 'Done. ' + r.saved.what)
      await refresh(db)
    } catch (e) { setError(e); setBusy(false) }
  }
  return html`<${Dialog} wide title=${`Run this on ${db}?`} text="It changes the database. This is the exact SQL dbman will run." foot=${html`<${Cancel} /><${B} primary icon="play" data-focus disabled=${busy || !!locked(db)} onClick=${send}>${busy ? 'Running…' : 'Run it'}<//>`}>
    ${error && html`<${Failure} error=${error} />`}
    <${PlanView} plan=${plan} hide=${S.settings.hide} />
  <//>`
}
