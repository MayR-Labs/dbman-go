// A table's structure, and the dialog every structure change goes through.
// The dialog shows the exact SQL while the form is filled in, and that SQL is
// what runs.
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural, useLoad } from './lib.js'
import { post, api, dbPath } from './api.js'
import { S, draw, open, menu, locked, guard, isPrivate, setPrivate, schemaOf, tableOf, openTable, closeTab, done, refresh, routes, go as goTo, changesIn, say } from './state.js'
import { B, Dialog, Cancel, Field, Note, Pill, PlanView, Code, copy, Failure } from './ui.js'
import { TableHead } from './rows.js'

export function Structure({ t, table, go }) {
  // the definition of one table may not come with the whole schema
  const full = useLoad((signal) => api(dbPath(t.db, 'table?name=' + encodeURIComponent(t.table)), { signal }), [t.db, t.table, S.version[t.db]])
  const x = full.data?.name === t.table ? full.data : table
  if (!x) return html`<div class="pad"><${TableHead} t=${t} table=${table} go=${go} />${full.error ? html`<${Failure} error=${full.error} />` : html`<p class="muted">Loading…</p>`}</div>`
  const no = !!locked(t.db), can = x.kind === 'table' && !no
  const change = (op, more = {}) => guard(t.db) && open('structure', { op, db: t.db, table: x, ...more })
  const linkFor = (c) => x.foreignKeys.filter((f) => f.columns.includes(c.name))
  const plain = x.indexes.filter((i) => !i.primary)
  return html`<div class="pad"><${TableHead} t=${t} table=${table} go=${go} />
    <div class="card"><h2>Columns<span class="sp"></span>${x.kind === 'table' && html`<${B} small icon="plus" disabled=${no} onClick=${() => change('addColumn')}>Add column<//>`}</h2><div class="scroll"><table class="list"><thead><tr><th>Name</th><th>Type</th><th>Rules</th><th>Default</th><th></th></tr></thead><tbody>
      ${x.columns.map((c) => html`<tr key=${c.name}><td class="mono">${c.name}</td><td class="mono muted">${c.type || 'any'}</td><td><div class="pills">
        ${c.pk > 0 && html`<${Pill} kind="ac">Primary key<//>`}${c.auto && html`<${Pill}>Numbered<//>`}${c.notNull && !c.pk && html`<${Pill}>Required<//>`}${c.unique && !c.pk && html`<${Pill}>Unique<//>`}${c.generated && html`<${Pill}>Computed<//>`}${linkFor(c).map((f) => html`<${Pill} icon="link">Links to ${f.table}<//>`)}${isPrivate(t.db, t.table, c.name) && html`<${Pill} icon="hide">Private<//>`}
        ${!c.pk && !c.notNull && !c.unique && !c.generated && !linkFor(c).length && !isPrivate(t.db, t.table, c.name) && html`<span class="faint">None</span>`}</div></td>
        <td class="mono muted">${c.default ?? ''}</td><td class="end"><${B} quiet small icon="more" aria-label=${`Options for ${c.name}`} onClick=${(e) => menu(e, [
          { icon: 'copy', label: 'Copy name', run: () => copy(c.name, 'Name copied') },
          { icon: isPrivate(t.db, t.table, c.name) ? 'view' : 'hide', label: isPrivate(t.db, t.table, c.name) ? 'This isn’t private' : 'Treat as private', run: () => setPrivate(t.db, t.table, c.name, !isPrivate(t.db, t.table, c.name)) },
          can && '-',
          can && { icon: 'pen', label: 'Rename', run: () => change('renameColumn', { column: c.name }) },
          can && { icon: 'trash', label: 'Drop column', danger: true, run: () => change('dropColumn', { column: c.name }) },
        ])} /></td></tr>`)}</tbody></table></div></div>
    ${x.kind === 'table' && html`<div class="card"><h2>Links to other tables<span class="sp"></span><${B} small icon="plus" disabled=${no} onClick=${() => change('addForeignKey')}>Add link<//></h2>${x.foreignKeys.length ? html`<div class="scroll"><table class="list"><tbody>${x.foreignKeys.map((f, i) => html`<tr key=${i}><td class="mono">${f.columns.join(', ')}</td><td><button type="button" class="fk mono" onClick=${() => { openTable(t.db, f.table); goTo(routes.table(t.db, f.table, 'structure')) }}>${f.table}${f.to?.length ? ` (${f.to.join(', ')})` : ''}</button></td><td class="muted">${deletes[(f.onDelete || 'NO ACTION').toUpperCase()] || f.onDelete}</td><td class="end"><${B} quiet small icon="trash" disabled=${no} aria-label=${`Remove the link to ${f.table}`} onClick=${() => change('dropForeignKey', { fk: f })} /></td></tr>`)}</tbody></table></div>` : html`<p class="none">This table doesn’t link to others.</p>`}</div>
    <div class="card"><h2>Indexes<span class="sp"></span><${B} small icon="plus" disabled=${no} onClick=${() => change('createIndex')}>Add index<//></h2>${plain.length ? html`<div class="scroll"><table class="list"><tbody>${plain.map((i) => html`<tr key=${i.name}><td class="mono">${i.name}</td><td class="mono muted">${i.columns.join(', ')}</td><td><div class="pills">${i.unique ? html`<${Pill}>Unique<//>` : html`<span class="muted">Speeds up searches</span>`}${i.partial && html`<${Pill}>Some rows only<//>`}</div></td><td class="end">${i.auto ? html`<span class="faint small">Part of the table</span>` : html`<${B} quiet small icon="trash" disabled=${no} aria-label=${`Drop index ${i.name}`} onClick=${() => change('dropIndex', { index: i.name })} />`}</td></tr>`)}</tbody></table></div>` : html`<p class="none">No extra indexes.</p>`}</div>`}
    ${x.triggers?.length > 0 && html`<div class="card"><h2>Triggers</h2>${x.triggers.map((g) => html`<div key=${g.name} class="trig"><strong class="mono">${g.name}</strong>${g.sql && html`<${Code} sql=${g.sql} />`}</div>`)}</div>`}
    <div class="card"><h2>Definition<span class="sp"></span>${x.sql && html`<${B} quiet small icon="copy" onClick=${() => copy(x.sql, 'Definition copied')}>Copy<//>`}</h2>${x.sql ? html`<${Code} sql=${x.sql} />` : html`<p class="none">${full.loading ? 'Loading…' : 'The database doesn’t give one.'}</p>`}</div>
    <div class="tools">${x.kind === 'table' && html`<${B} icon="pen" disabled=${no} onClick=${() => change('renameTable')}>Rename table<//><${B} danger icon="minus" disabled=${no} onClick=${() => change('emptyTable')}>Empty table<//>`}<${B} danger icon="trash" disabled=${no} onClick=${() => change('dropTable')}>Drop ${x.kind === 'view' ? 'view' : 'table'}<//></div>
  </div>`
}

const deletes = { 'NO ACTION': 'Linked rows can’t be deleted', RESTRICT: 'Linked rows can’t be deleted', CASCADE: 'Deleted together with the linked row', 'SET NULL': 'Set to NULL when the linked row is deleted', 'SET DEFAULT': 'Set to the default when the linked row is deleted' }

const titles = {
  createTable: ['New table', 'Create table'], renameTable: ['Rename table', 'Rename'], dropTable: ['Drop', 'Drop it'], emptyTable: ['Empty', 'Delete every row'],
  addColumn: ['Add a column', 'Add column'], renameColumn: ['Rename column', 'Rename'], dropColumn: ['Drop column', 'Drop column'],
  createIndex: ['Add an index', 'Add index'], dropIndex: ['Drop index', 'Drop index'], addForeignKey: ['Link to another table', 'Add link'], dropForeignKey: ['Remove link', 'Remove link'],
}

const column = (name = '', type = '') => ({ name, type, notNull: false, unique: false, default: '', to: '', id: Math.random() })

function begin({ op, db, table, column: c, fk, index }) {
  const types = schemaOf(db)?.types || []
  switch (op) {
    case 'createTable': return { name: '', columns: [{ ...column('id', dbTypes[S.dbs.find((d) => d.name === db)?.type] || types[0]), pk: true }, column('', types.find((x) => /text|varchar/i.test(x)) || types[0])] }
    case 'renameTable': return { name: table.name }
    case 'addColumn': return { columns: [column('', types.find((x) => /text|varchar/i.test(x)) || types[0])] }
    case 'renameColumn': return { column: c, name: c }
    case 'dropColumn': return { column: c }
    case 'createIndex': return { name: '', on: [], unique: false }
    case 'dropIndex': return { name: index }
    case 'addForeignKey': return { on: [''], to: '', toColumns: [''], onDelete: 'NO ACTION' }
    case 'dropForeignKey': return { name: fk.name, on: fk.columns, to: fk.table }
  }
  return {}
}
const dbTypes = { sqlite: 'INTEGER', pgsql: 'bigint', mysql: 'BIGINT' }

const tidyColumn = (c) => ({ name: c.name.trim(), type: c.type.trim(), pk: c.pk, notNull: c.notNull, unique: c.unique, default: c.default, to: c.to, toColumn: c.toColumn, onDelete: c.to ? c.onDelete : '' })

// make turns the form into the operation to send, or null while it isn't
// filled in
function make(over, f) {
  const base = { op: over.op, table: over.table?.name }
  switch (over.op) {
    case 'createTable': {
      const cols = f.columns.filter((c) => c.name.trim())
      return f.name.trim() && cols.length ? { ...base, table: f.name.trim(), columns: cols.map(tidyColumn) } : null
    }
    case 'renameTable': return f.name.trim() && f.name.trim() !== over.table.name ? { ...base, name: f.name.trim() } : null
    case 'addColumn': return f.columns[0].name.trim() ? { ...base, columns: f.columns.map(tidyColumn) } : null
    case 'renameColumn': return f.name.trim() && f.name.trim() !== f.column ? { ...base, column: f.column, name: f.name.trim() } : null
    case 'createIndex': return f.on.length ? { ...base, on: f.on, unique: f.unique, name: f.name.trim() || autoName(over.table.name, f) } : null
    case 'addForeignKey': return f.on[0] && f.to && f.toColumns[0] ? { ...base, on: f.on, to: f.to, toColumns: f.toColumns, onDelete: f.onDelete } : null
  }
  return { ...base, ...f }
}
const autoName = (table, f) => `${table.replace(/\W+/g, '_')}_${f.on.join('_').replace(/\W+/g, '_')}_${f.unique ? 'unique' : 'idx'}`

export function StructureDialog({ over }) {
  const { op, db, table } = over
  const [f, setF] = useState(() => begin(over))
  const [plan, setPlan] = useState(null)
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const [typed, setTyped] = useState('')
  const request = make(over, f), key = JSON.stringify(request)
  const latest = useRef('')
  latest.current = key
  useEffect(() => {
    setError(null)
    if (!request) return setPlan(null)
    const stop = new AbortController()
    const timer = setTimeout(() => post(dbPath(db, 'structure/plan'), request, stop.signal).then((p) => { if (latest.current === key) { setPlan({ ...p, key }); setError(null) } }, (e) => { if (e.name !== 'AbortError' && latest.current === key) { setPlan(null); setError(e) } }), plan ? 220 : 0)
    return () => { clearTimeout(timer); stop.abort() }
  }, [key])
  const set = (more) => setF({ ...f, ...more })
  const careful = op === 'dropTable' || op === 'emptyTable'
  const unsaved = table && changesIn(db, table.name) > 0 && op !== 'createIndex' && op !== 'dropIndex'
  const ready = plan && plan.key === key && !busy && (!careful || typed.trim() === table.name) && !unsaved
  const send = async (e) => {
    e.preventDefault()
    if (!ready) return
    setBusy(true)
    try {
      const saved = await post(dbPath(db, 'structure'), { op: request, expect: plan.hash })
      S.over = null
      const tab = S.tabs.find((t) => t.kind === 'table' && t.db === db && t.table === table?.name)
      await refresh(db)
      if (op === 'createTable') openTable(db, request.table)
      if (tab && op === 'renameTable') {
        const old = S.tab === tab
        Object.assign(tab, { table: renamed(table.name, request.name), data: null, sort: '', filters: [] })
        if (old) goTo(routes.table(db, tab.table, tab.view))
      }
      if (tab && op === 'dropTable') closeTab(tab)
      if (tab && (op === 'renameColumn' || op === 'dropColumn')) Object.assign(tab, { sort: '', filters: [], page: 0 })
      done(db, saved)
    } catch (e) { setBusy(false); setError(e) }
  }
  const tables = schemaOf(db)?.tables.filter((t) => t.kind === 'table') || []
  const [title, yes] = titles[op]
  const name = { dropTable: ` ${table?.name}?`, emptyTable: ` ${table?.name}?`, renameTable: ` ${table?.name}`, renameColumn: ` ${over.column}`, dropColumn: ` ${over.column}?`, dropIndex: ` ${over.index}?`, dropForeignKey: ` to ${over.fk?.table}?` }[op] || ''
  const danger = careful || op.startsWith('drop')
  return html`<form onSubmit=${send}><${Dialog} wide=${op === 'createTable'} title=${title + name} text=${careful ? (op === 'dropTable' ? 'The table and everything in it are deleted.' : 'Every row is deleted. The table itself stays.') : ''} foot=${html`${plan && html`<${B} quiet icon="copy" onClick=${() => copy(plan.statements.map((s) => s.sql).join('\n'), 'SQL copied')}>Copy SQL<//>`}<span class="sp"></span><${Cancel} /><button class=${cx('b', danger ? 'p bad' : 'p')} disabled=${!ready}>${busy ? 'Working…' : yes}</button>`}>
    ${unsaved && html`<${Note} kind="warn" icon="alert">${table.name} has unsaved changes. Save or discard them first.<//>`}
    ${op === 'createTable' && html`<${Field} label="Table name"><input class="in mono" placeholder="coupons" spellcheck="false" autocomplete="off" value=${f.name} onInput=${(e) => set({ name: e.target.value })} /><//><${Columns} db=${db} f=${f} set=${set} tables=${tables} pk />`}
    ${op === 'addColumn' && html`<${Columns} db=${db} f=${f} set=${set} tables=${tables} />`}
    ${(op === 'renameTable' || op === 'renameColumn') && html`<${Field} label="New name"><input class="in mono" spellcheck="false" autocomplete="off" value=${f.name} onInput=${(e) => set({ name: e.target.value })} /><//>`}
    ${op === 'createIndex' && html`<fieldset class="f"><legend>Columns, in order</legend><div class="picks">${table.columns.map((c) => { const at = f.on.indexOf(c.name); return html`<label key=${c.name} class=${cx('check', at >= 0 && 'on')}><input type="checkbox" checked=${at >= 0} onChange=${() => set({ on: at >= 0 ? f.on.filter((x) => x !== c.name) : [...f.on, c.name] })} /> <span class="mono">${c.name}</span>${f.on.length > 1 && at >= 0 && html`<small class="faint">${at + 1}</small>`}</label>` })}</div></fieldset>
      <label class="check"><input type="checkbox" checked=${f.unique} onChange=${(e) => set({ unique: e.target.checked })} /> Unique: no two rows may have the same value</label>
      <${Field} label="Name"><input class="in mono" spellcheck="false" autocomplete="off" placeholder=${f.on.length ? autoName(table.name, f) : 'chosen for you'} value=${f.name} onInput=${(e) => set({ name: e.target.value })} /><//>`}
    ${op === 'addForeignKey' && html`<div class="two"><${Field} label="Column of ${table.name}"><select class="in mono" onChange=${(e) => set({ on: [e.target.value] })}><option value="">Choose one</option>${table.columns.map((c) => html`<option key=${c.name} selected=${f.on[0] === c.name}>${c.name}</option>`)}</select><//>
      <${Field} label="Links to"><select class="in mono" onChange=${(e) => { const to = tableOf(db, e.target.value); set({ to: e.target.value, toColumns: [to?.columns.find((c) => c.pk)?.name || to?.columns.find((c) => c.unique)?.name || ''] }) }}><option value="">Choose a table</option>${tables.map((x) => html`<option key=${x.name} selected=${f.to === x.name}>${x.name}</option>`)}</select><//>
      <${Field} label="Its column"><select class="in mono" disabled=${!f.to} onChange=${(e) => set({ toColumns: [e.target.value] })}>${(tableOf(db, f.to)?.columns || []).map((c) => html`<option key=${c.name} selected=${f.toColumns[0] === c.name}>${c.name}</option>`)}</select><//>
      <${Field} label="When that row is deleted"><${OnDelete} value=${f.onDelete} onChange=${(v) => set({ onDelete: v })} /><//></div>`}
    ${(request || error) && html`<${PlanView} plan=${plan} error=${error} />`}
    ${careful && plan && html`<${Field} label=${`Type ${table.name} to confirm`}><input class="in mono" data-focus autocomplete="off" spellcheck="false" placeholder=${table.name} value=${typed} onInput=${(e) => setTyped(e.target.value)} /><//>`}
  <//></form>`
}

// A renamed table keeps the schema that its name starts with
const renamed = (old, name) => (tableOf(S.db, name) ? name : old.includes('.') ? old.replace(/[^.]+$/, name) : name)

const OnDelete = ({ value, onChange }) => html`<select class="in" onChange=${(e) => onChange(e.target.value)}>${[['NO ACTION', 'Refuse to delete it'], ['CASCADE', 'Delete these rows too'], ['SET NULL', 'Set the column to NULL']].map(([v, l]) => html`<option key=${v} value=${v} selected=${v === value}>${l}</option>`)}</select>`

function Columns({ db, f, set, tables, pk }) {
  const types = schemaOf(db)?.types || []
  const put = (i, more) => set({ columns: f.columns.map((c, n) => (n === i ? { ...c, ...more } : c)) })
  return html`<datalist id="types">${types.map((t) => html`<option key=${t} value=${t} />`)}</datalist>
    <div class="cols">${f.columns.map((c, i) => html`<div class="col" key=${c.id}>
      <div class="colrow"><input class="in mono" aria-label=${`Column ${i + 1} name`} placeholder="column name" spellcheck="false" autocomplete="off" value=${c.name} onInput=${(e) => put(i, { name: e.target.value })} />
        <input class="in mono" list="types" aria-label=${`Column ${i + 1} type`} placeholder="type" spellcheck="false" value=${c.type} onInput=${(e) => put(i, { type: e.target.value })} />
        ${c.pk ? html`<span class="pkey"><${Icon} name="key" /> Primary key</span>` : html`<label class="check"><input type="checkbox" checked=${c.notNull} onChange=${(e) => put(i, { notNull: e.target.checked })} /> Required</label><label class="check"><input type="checkbox" checked=${c.unique} onChange=${(e) => put(i, { unique: e.target.checked })} /> Unique</label>`}
        <${B} quiet small icon=${c.more ? 'minus' : 'more'} aria-label="Default and link" title="Default and link" aria-expanded=${!!c.more} disabled=${c.pk} onClick=${() => put(i, { more: !c.more })} />
        ${pk && html`<${B} quiet small icon="x" aria-label="Remove column" disabled=${f.columns.length === 1} onClick=${() => set({ columns: f.columns.filter((_, n) => n !== i) })} />`}</div>
      ${c.more && html`<div class="colmore"><${Field} label="Default"><input class="in mono" placeholder="none" spellcheck="false" autocomplete="off" value=${c.default} onInput=${(e) => put(i, { default: e.target.value })} /><//>
        <${Field} label="Links to"><select class="in mono" onChange=${(e) => { const to = tableOf(db, e.target.value); put(i, { to: e.target.value, toColumn: to?.columns.find((x) => x.pk)?.name || '', onDelete: c.onDelete || 'NO ACTION', type: to?.columns.find((x) => x.pk)?.type || c.type }) }}><option value="">Nothing</option>${tables.map((x) => html`<option key=${x.name} selected=${c.to === x.name}>${x.name}</option>`)}</select><//>
        ${c.to && html`<${Field} label="When that row is deleted"><${OnDelete} value=${c.onDelete} onChange=${(v) => put(i, { onDelete: v })} /><//>`}</div>`}
    </div>`)}</div>
    ${pk && html`<div><${B} small icon="plus" onClick=${() => set({ columns: [...f.columns, column('', types.find((x) => /text|varchar/i.test(x)) || types[0])] })}>Add column<//></div>`}`
}
