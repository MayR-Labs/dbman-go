// Importing a CSV or JSON file, with a preview of what will be stored
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural } from './lib.js'
import { post, dbPath, upload } from './api.js'
import { S, shut, schemaOf, hidden, done, refresh, openTable } from './state.js'
import { show, oneLine, isNumber } from './values.js'
import { B, Dialog, Cancel, Field, Note, Failure, PlanView } from './ui.js'

const NEW = '\0new'

export function ImportDialog({ over }) {
  const { db } = over
  const tables = (schemaOf(db)?.tables || []).filter((t) => t.kind === 'table' && t.editable)
  const [file, setFile] = useState(null)
  const [to, setTo] = useState(tables.some((t) => t.name === over.table) ? over.table : tables[0]?.name || NEW)
  const [name, setName] = useState('')
  const [map, setMap] = useState(null)
  const [plan, setPlan] = useState(null)
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState('')
  const pick = useRef(null)
  const fresh = to === NEW, table = fresh ? name.trim() : to

  const take = async (f) => {
    if (!f) return
    setBusy('read')
    setError(null)
    setMap(null)
    try {
      setFile(await upload(dbPath(db, 'import/file?name=' + encodeURIComponent(f.name)), f))
      if (!name) setName(f.name.replace(/\.[^.]+$/, '').toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_+|_+$/g, '') || 'imported')
    } catch (e) { setError(e) }
    setBusy('')
  }
  useEffect(() => { if (over.file) take(over.file) }, [])
  const body = { id: file?.id, table, create: fresh, ...(map && !fresh ? { map } : {}) }
  const key = JSON.stringify(body)
  useEffect(() => {
    setPlan(null)
    if (!file || !table) return
    const stop = new AbortController()
    const timer = setTimeout(() => post(dbPath(db, 'import/plan'), body, stop.signal).then((p) => { setPlan(p); setError(null) }, (e) => e.name !== 'AbortError' && setError(e)), 150)
    return () => { clearTimeout(timer); stop.abort() }
  }, [key])
  const send = async () => {
    setBusy('import')
    try {
      const saved = await post(dbPath(db, 'import'), { ...body, expect: plan.hash })
      shut()
      await refresh(db)
      openTable(db, table)
      done(db, saved)
    } catch (e) { setError(e); setBusy('') }
  }
  const target = tables.find((t) => t.name === to), used = plan ? plan.target.map((c, i) => [c, i]).filter(([c]) => Object.values(plan.map).includes(c.name)) : []
  const bad = plan?.problems.length > 0
  return html`<${Dialog} wide title="Import a file" text="CSV, TSV or JSON. You see what will be stored before anything is." foot=${html`${file && html`<${B} quiet onClick=${() => pick.current.click()}>Choose another file<//>`}<span class="sp"></span><${Cancel} /><${B} primary icon="up" disabled=${!plan || bad || !!busy} onClick=${send}>${busy === 'import' ? 'Importing…' : plan ? `Import ${plural(plan.rows, 'row')}` : 'Import'}<//>`}>
    <input type="file" hidden ref=${pick} accept=".csv,.tsv,.json,.ndjson,.jsonl,text/csv,application/json" onChange=${(e) => { take(e.target.files[0]); e.target.value = '' }} />
    ${!file ? html`<button type="button" class="drop" data-focus onClick=${() => pick.current.click()} onDragOver=${(e) => e.preventDefault()}><${Icon} name="up" /><span>${busy === 'read' ? 'Reading it…' : 'Choose a CSV or JSON file, or drop it on the page'}</span></button>` : html`
      <p><strong>${file.name}</strong> <span class="muted">${plural(file.rows, 'row')}, ${plural(file.columns.length, 'column')}</span></p>
      <div class="two"><${Field} label="Into"><select class="in" onChange=${(e) => { setTo(e.target.value); setMap(null) }}>${tables.map((t) => html`<option key=${t.name} value=${t.name} selected=${t.name === to}>${t.name}</option>`)}<option value=${NEW} selected=${fresh}>A new table</option></select><//>
        ${fresh && html`<${Field} label="Table name"><input class="in mono" spellcheck="false" value=${name} onInput=${(e) => setName(e.target.value)} /><//>`}</div>
      ${plan && !fresh && target && html`<fieldset class="f"><legend>Which column goes where</legend><div class="maps">${file.columns.map((c) => html`<label key=${c}><span class="mono cut" title=${c}>${c}</span><${Icon} name="next" /><select class="in slim mono" onChange=${(e) => setMap({ ...plan.map, [c]: e.target.value })}><option value="">Leave out</option>${target.columns.filter((x) => !x.generated).map((x) => html`<option key=${x.name} selected=${plan.map[c] === x.name}>${x.name}</option>`)}</select></label>`)}</div></fieldset>`}
      ${plan && used.length > 0 && html`<div><p class="small muted">${plan.rows > plan.preview.length ? `The first ${plan.preview.length} rows` : 'The rows'}, as they will be stored</p><div class="gridwrap boxed"><table class="grid"><thead><tr>${used.map(([c]) => html`<th key=${c.name} class=${isNumber(c) ? 'num' : ''}><span>${c.name}</span><small>${c.type.toLowerCase()}</small></th>`)}</tr></thead><tbody>${plan.preview.map((r, y) => html`<tr key=${y}>${used.map(([c, i]) => html`<td key=${i} class=${cx(isNumber(c) && 'num')}>${r[i] === null ? html`<span class="null">${c.auto ? 'auto' : 'NULL'}</span>` : hidden(db, table, c.name) ? '••••••' : oneLine(show(r[i]))}</td>`)}</tr>`)}</tbody></table></div></div>`}
      ${bad && html`<div class="note bad" role="alert"><${Icon} name="alert" /><span>${plan.problems.map((p, i) => html`<div key=${i}>${p}</div>`)}</span></div>`}
      ${plan && !bad && html`<${PlanView} plan=${{ ...plan, statements: plan.statements.map((s) => ({ sql: s.sql.length > 1500 ? s.sql.slice(0, 1500) + '…' : s.sql })) }} hide=${S.settings.hide} />`}`}
    ${error && html`<${Failure} error=${error} />`}
  <//>`
}
