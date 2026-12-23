// Dialogs about rows: details, one long value, filters, bulk edits, review,
// export and going back
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural, clock, day, bytes, useLoad, indentJSON } from './lib.js'
import { post, api, dbPath, download } from './api.js'
import { S, dbOf, draw, say, act, fail, shut, open, locked, guard, auto, hidden, isPrivate, sqlFor, openTable, stage, removeRows, keepRow, changeOf, review, saveReviewed, rebase, undo, keyOf, refresh, sync } from './state.js'
import { show, text, isLong, isObj, editable, isNumber } from './values.js'
import { B, Dialog, Cancel, Field, Note, Code, Failure, PlanView, Pill, copy } from './ui.js'
import { ops, setFilters, valueOf, why, rowsOf, placeOf, duplicate, follow, setNull } from './rows.js'

// ---------- row details ----------

export function Drawer({ t, table, row }) {
  const at = t.data?.columns
  const links = useLoad(() => (row.isNew ? [] : post(dbPath(t.db, 'linked'), { table: t.table, key: row.key })), [t.id, row.isNew ? row.id : keyOf(row.key), S.version[t.db]])
  const box = useRef(null)
  const rows = rowsOf(t), i = placeOf(t, row)
  const close = () => { S.drawer = null; t.focus = true; draw() }
  useEffect(() => { box.current.focus({ preventScroll: true }) }, [])
  if (!at) return null
  const move = (by) => { const r = rows[i + by]; if (r) { S.drawer = { t, row: r }; t.sel = [i + by, t.sel?.[1] ?? 0]; draw() } }
  const no = locked(t.db), change = !row.isNew && changeOf(t.db, t.table, row.key)
  const pk = table.columns.filter((c) => c.pk).map((c) => valueOf(t, row, table.columns.indexOf(c)))
  return html`<div class="drawer" role="dialog" aria-label="Row details" tabindex="-1" ref=${box} onKeyDown=${(e) => e.key === 'Escape' && !e.target.matches('select') && (e.preventDefault(), close())}>
    <header><h2 class="cut">${t.table} <span class="mono muted">${row.isNew ? 'new row' : pk.length === 1 && !isObj(pk[0]) && !hidden(t.db, t.table, table.columns.find((c) => c.pk).name) ? '#' + pk[0] : ''}</span></h2>${change?.del && html`<${Pill} kind="bad">Deleting<//>`}<span class="sp"></span>
      <${B} quiet small icon="prev" aria-label="Previous row" disabled=${i <= 0} onClick=${() => move(-1)} /><${B} quiet small icon="next" aria-label="Next row" disabled=${i < 0 || i >= rows.length - 1} onClick=${() => move(1)} /><${B} quiet small icon="x" aria-label="Close" onClick=${close} /></header>
    <div class="bd">
      ${table.columns.map((c, n) => html`<${DrawerField} key=${c.name + (row.isNew ? row.id : keyOf(row.key))} t=${t} table=${table} c=${c} n=${n} row=${row} no=${no} />`)}
      ${!row.isNew && html`${links.error && html`<${Failure} error=${links.error} />`}${links.data?.length > 0 && html`<h3>Linked rows</h3>${links.data.map((l) => html`<${B} key=${l.table + l.column} class="wide" icon="link" disabled=${!l.count} onClick=${() => openTable(t.db, l.table, { filters: l.filters })}><span class="cut">${l.table} <small class="faint">${l.column}</small></span><span class="sp"></span><span class="n">${l.count.toLocaleString()}${l.more ? '+' : ''}</span><//>`)}`}`}
    </div>
    ${table.editable && html`<footer>${change?.del ? html`<${B} icon="undo" onClick=${() => keepRow(t, row.key)}>Keep this row<//>` : html`<${B} small icon="plus" disabled=${!!no} onClick=${() => { const r = duplicate(t, table, row); if (r) { S.drawer = { t, row: r }; draw() } }}>Duplicate<//><span class="sp"></span><${B} small danger icon="trash" disabled=${!!no} onClick=${() => { if (guard(t.db)) { removeRows(t, [row]); if (row.isNew || auto(t.db)) close() } }}>${row.isNew ? 'Remove' : 'Delete'}<//>`}</footer>`}
  </div>`
}

function DrawerField({ t, table, c, n, row, no }) {
  const v = valueOf(t, row, n), hide = hidden(t.db, t.table, c.name)
  const off = !!no || !!why(t, table, c, row) || !editable(v) || isLong(v) || (isObj(v) && v.t === 'blob')
  const changed = !row.isNew && c.name in (changeOf(t.db, t.table, row.key)?.set || {})
  const fks = table.foreignKeys.filter((f) => f.columns.includes(c.name))
  const hint = v === undefined ? (c.auto ? 'set by the database' : c.default !== null ? `default: ${c.default}` : c.notNull ? 'required' : 'NULL') : v === null ? 'NULL' : ''
  // what is typed stays while the page draws, and belongs to the row as it was
  // when the typing began, so that saving notices what others changed meanwhile
  const [draft, setDraft] = useState(null)
  const typing = {
    onInput: (e) => {
      const d = S.drawer
      if (draft === null) Object.assign(d, { from: row, i: n })
      setDraft(e.target.value)
    },
    onBlur: () => {
      if (draft === null) return
      const from = S.drawer?.from || row, old = valueOf(t, from, n)
      if (S.drawer) S.drawer.from = null
      setDraft(null)
      if (!(draft === '' && (old === null || old === undefined))) stage(t, from, c.name, draft)
    },
  }
  const area = typeof v === 'string' && (v.length > 60 || v.includes('\n'))
  const choices = c.class === 'enum' && c.enum?.length
  const body = hide ? html`<input class="in mono" disabled value="••••••" />`
    : choices ? html`<select class="in mono" disabled=${off} onChange=${(e) => stage(t, row, c.name, e.target.value === '\0' ? null : e.target.value)}>${(!c.notNull || v == null) && html`<option value=${'\0'} selected=${v == null}>NULL</option>`}${c.enum.map((x) => html`<option key=${x} selected=${v === x}>${x}</option>`)}</select>`
    : area && !off ? html`<textarea class="in mono" rows=${Math.min(8, v.split('\n').length + 1)} spellcheck="false" ...${typing} value=${draft ?? v} />`
    : html`<input class="in mono" spellcheck="false" disabled=${off} placeholder=${hint} value=${draft ?? (v == null ? '' : show(v))} ...${typing} onKeyDown=${(e) => e.key === 'Enter' && e.target.blur()} />`
  return html`<div class=${cx('f', changed && 'chg')}><span><label>${c.pk ? html`<${Icon} name="key" />` : null}${c.name} <small>${c.type.toLowerCase()}${c.notNull ? ', required' : ''}</small></label><span class="sp"></span>
    ${fks.map((f) => v != null && html`<button type="button" class="tiny" onClick=${() => follow(t, table, f, row)}>Open in ${f.table}</button>`)}
    ${!hide && v != null && html`<button type="button" class="tiny" onClick=${() => open('cell', { t, row, i: n })}>Expand</button>`}
    ${!c.notNull && !no && v !== null && !why(t, table, c, row) && html`<button type="button" class="tiny" onClick=${() => setNull(t, table, row, n)}>Set NULL</button>`}</span>${body}</div>`
}

// ---------- one value, in full ----------

const magic = [['89504e47', 'png'], ['ffd8ff', 'jpeg'], ['47494638', 'gif'], ['52494646', 'webp']]
const fromHex = (h) => Uint8Array.from(h.match(/../g) || [], (x) => parseInt(x, 16))
const toHex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
function dump(h) {
  const b = fromHex(h.slice(0, 8192)), out = []
  for (let i = 0; i < b.length; i += 16) {
    const p = [...b.slice(i, i + 16)]
    out.push(i.toString(16).padStart(6, '0') + '  ' + p.map((x) => x.toString(16).padStart(2, '0')).join(' ').padEnd(48) + ' ' + p.map((x) => (x > 31 && x < 127 ? String.fromCharCode(x) : '.')).join(''))
  }
  return out.join('\n') + (h.length > 8192 ? '\n…' : '')
}

export function CellDialog({ over: { t, row, i } }) {
  const table = S.schemas[t.db].data.tables.find((x) => x.name === t.table), c = table.columns[i]
  const now = valueOf(t, row, i)
  const [v, setV] = useState(isLong(now) ? undefined : now)
  const [s, setS] = useState(null)
  const [error, setError] = useState(null)
  const file = useRef(null)
  useEffect(() => { if (isLong(now)) post(dbPath(t.db, 'cell'), { table: t.table, column: c.name, key: row.key }).then((r) => setV(r.value), setError) }, [])
  const blob = isObj(v) && v.t === 'blob', broken = isObj(v) && v.t === 'textx'
  const no = !!locked(t.db) || !!why(t, table, c, row)
  const value = s ?? text(v)
  const json = !blob && !broken && /^\s*[[{]/.test(value)
  const format = () => { try { setS(indentJSON(value)); setError(null) } catch (e) { setError(new Error('This isn’t valid JSON: ' + e.message)) } }
  const send = (x) => { stage(t, row, c.name, x); t.focus = true; shut() }
  const kind = blob && magic.find(([m]) => v.v.startsWith(m))?.[1]
  const save = () => {
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([fromHex(v.v)]))
    a.download = `${t.table}-${c.name}.${kind || 'bin'}`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 5000)
  }
  const pick = async (f) => {
    if (!f) return
    if (f.size > 10 << 20) return setError(new Error('Files over 10 MB can’t be put into a row from here'))
    send({ t: 'blob', v: toHex(new Uint8Array(await f.arrayBuffer())) })
  }
  return html`<${Dialog} wide title=${c.name} text=${`${c.type.toLowerCase() || 'any type'}${v !== undefined && !blob && v !== null ? ', ' + plural([...value].length, 'character') : ''}${blob ? ', ' + bytes(v.v.length / 2) : ''}`} foot=${html`
      ${blob ? html`<${B} quiet icon="down" onClick=${save}>Download<//>${!no && html`<${B} quiet icon="up" onClick=${() => file.current.click()}>Replace with a file<//>`}<input type="file" hidden ref=${file} onChange=${(e) => pick(e.target.files[0])} />` : v !== undefined && html`<${B} quiet icon="copy" onClick=${() => copy(value)}>Copy<//>${json && !no && html`<${B} quiet onClick=${format}>Format JSON<//>`}`}
      <span class="sp"></span><${Cancel}>${no || blob || broken ? 'Close' : 'Cancel'}<//>${!no && !blob && !broken && html`<${B} primary disabled=${v === undefined || s === null || s === text(v)} onClick=${() => send(s)}>${auto(t.db) && !row.isNew ? 'Save' : 'Keep change'}<//>`}`}>
    ${error && html`<${Failure} error=${error} />`}
    ${v === undefined ? !error && html`<div class="code wait">Loading the whole value…</div>` : blob ? html`${kind && html`<img class="preview" alt="" src=${`data:image/${kind};base64,${btoa(String.fromCharCode(...fromHex(v.v.slice(0, 200000))))}`} hidden=${v.v.length > 200000} />`}<pre class="code">${dump(v.v) || 'Empty'}</pre>` : html`
      ${broken && html`<${Note} kind="warn" icon="alert">This text holds bytes that aren’t valid UTF-8, so it can’t be edited here without damaging it.<//>`}
      <textarea class="in mono big" data-focus spellcheck="false" readonly=${no || broken} value=${value} onInput=${(e) => setS(e.target.value)} onKeyDown=${(e) => (e.metaKey || e.ctrlKey) && e.key === 'Enter' && s !== null && !no && send(s)}></textarea>`}
  <//>`
}

// ---------- filters and bulk edits ----------

export function FilterDialog({ over: { t, table, column } }) {
  const first = (name) => (['text', 'other', 'any'].includes(table.columns.find((c) => c.name === name)?.class) ? 'contains' : '=')
  const [f, setF] = useState(() => { const name = column || table.columns[0].name; return { column: name, op: first(name), value: '' } })
  const c = table.columns.find((x) => x.name === f.column), none = /null/.test(f.op)
  const send = (e) => {
    e.preventDefault()
    if (!none && f.value === '' && f.op !== '=' && f.op !== '!=') return shut()
    S.over = null
    setFilters(t, [...t.filters, none ? { ...f, value: '' } : f])
  }
  return html`<form onSubmit=${send}><${Dialog} title="Filter rows" foot=${html`<${Cancel} /><button class="b p">Apply filter</button>`}>
    <${Field} label="Column"><select class="in" onChange=${(e) => setF({ ...f, column: e.target.value, op: first(e.target.value) })}>${table.columns.map((x) => html`<option key=${x.name} selected=${x.name === f.column}>${x.name}</option>`)}</select><//>
    <${Field} label="Rule"><select class="in" onChange=${(e) => setF({ ...f, op: e.target.value })}>${ops.map(([v, l]) => html`<option key=${v} value=${v} selected=${v === f.op}>${l}</option>`)}</select><//>
    ${!none && html`<${Field} label="Value" note=${c?.class === 'datetime' || c?.class === 'date' ? 'Written the way the rows show it, such as 2026-12-22' : ''}>${c?.enum?.length && (f.op === '=' || f.op === '!=') ? html`<select class="in" data-focus onChange=${(e) => setF({ ...f, value: e.target.value })}><option value="">Choose one</option>${c.enum.map((x) => html`<option key=${x} selected=${x === f.value}>${x}</option>`)}</select>` : html`<input class="in" data-focus autocomplete="off" spellcheck="false" value=${f.value} onInput=${(e) => setF({ ...f, value: e.target.value })} />`}<//>`}
  <//></form>`
}

export function BulkDialog({ over: { t, table, rows } }) {
  const cols = table.columns.filter((c) => !c.auto && !c.generated && !c.pk)
  const [name, setName] = useState(cols[0]?.name)
  const [value, setValue] = useState('')
  const [nul, setNul] = useState(false)
  const c = cols.find((x) => x.name === name)
  const send = (e) => {
    e.preventDefault()
    S.over = null
    const quick = auto(t.db)
    // one save for all of them, not one each
    if (quick) S.settings.autoSync = false
    for (const r of rows) stage(t, r, name, nul ? null : value === '' && isNumber(c) ? null : value)
    if (quick) { S.settings.autoSync = true; sync(t.db) }
    t.picked = {}
    draw()
  }
  if (!c) return html`<${Dialog} title="Nothing to edit" text="Every column of this table is set by the database." foot=${html`<${Cancel}>Close<//>`} />`
  return html`<form onSubmit=${send}><${Dialog} title=${`Edit ${plural(rows.length, 'row')}`} text="Sets one column to the same value in every selected row." foot=${html`<${Cancel} /><button class="b p">${auto(t.db) ? 'Save' : 'Set value'}</button>`}>
    <${Field} label="Column"><select class="in" onChange=${(e) => { setName(e.target.value); setNul(false) }}>${cols.map((x) => html`<option key=${x.name} selected=${x.name === name}>${x.name}</option>`)}</select><//>
    <${Field} label="New value">${c.enum?.length ? html`<select class="in" data-focus disabled=${nul} onChange=${(e) => setValue(e.target.value)}><option value="">Choose one</option>${c.enum.map((x) => html`<option key=${x} selected=${x === value}>${x}</option>`)}</select>` : html`<input class="in mono" data-focus autocomplete="off" spellcheck="false" disabled=${nul} value=${nul ? '' : value} placeholder=${nul ? 'NULL' : ''} onInput=${(e) => setValue(e.target.value)} />`}<//>
    ${!c.notNull && html`<label class="check"><input type="checkbox" checked=${nul} onChange=${(e) => setNul(e.target.checked)} /> Set to NULL</label>`}
  <//></form>`
}

// ---------- review and save ----------

export function ReviewDialog({ over }) {
  const { plan, error, db } = over, where = over.tables.length > 2 ? plural(over.tables.length, 'table') : over.tables.join(' and ')
  const masked = plan?.statements.some((s) => s.masked)
  const [peek, setPeek] = useState(false)
  const lines = plan?.statements.map((s) => ((!peek && s.masked) || s.sql)) || []
  const conflict = error?.code === 'conflict'
  return html`<${Dialog} wide title=${`Save ${plural(over.count, 'change')} to ${where}${dbOf(db)?.production ? ` in ${db}, a production database` : ''}?`} text=${error ? '' : 'This is the exact SQL dbman will run, all together or not at all.'} foot=${html`${plan && html`<${B} quiet icon="copy" onClick=${() => copy(plan.statements.map((s) => s.sql).join('\n'), 'SQL copied')}>Copy SQL<//>`}<span class="sp"></span><${Cancel} />${conflict || error?.code === 'review' ? html`<${B} primary onClick=${() => (conflict ? act(rebase)(db) : review(db))}>${conflict ? 'Load the current values' : 'Review again'}<//>` : html`<${B} primary icon="check" disabled=${!plan || !!error || over.busy} onClick=${() => saveReviewed(over)}>${over.busy ? 'Saving…' : 'Save changes'}<//>`}`}>
    ${error && html`<${Failure} error=${error} />`}
    ${conflict && html`<p class="muted">Nothing was saved. Load the current values to see what changed: your edits stay on top of them, and you can review again.</p>`}
    ${error && !conflict && html`<p class="muted">Nothing was saved. Your edits are still here.</p>`}
    ${!error && html`<${PlanView} plan=${plan && { ...plan, statements: lines.map((sql) => ({ sql })) }} />`}
    ${masked && !error && html`<label class="check"><input type="checkbox" checked=${peek} onChange=${(e) => setPeek(e.target.checked)} /> Show private values. They are saved either way.</label>`}
  <//>`
}

// ---------- going back ----------

export function BackDialog({ over }) {
  const { plan, error, db } = over, e = plan?.entry
  const when = e && (day(e.at) === 'Today' ? clock(e.at) : `${day(e.at)}, ${clock(e.at)}`)
  const change = e?.kind === 'change', many = plan?.undoes.length > 1
  const title = !e ? 'Go back?' : change ? (many ? `Undo ${plan.undoes.length} changes?` : 'Undo this change?') : e.kind === 'back' ? 'Reverse this?' : 'Go back to this snapshot?'
  const text = !e ? '' : plan.copy ? `${db} returns to how it was at ${when}, ${change ? `before: ${sqlFor(e.what)}` : sqlFor(e.what)}.` : 'dbman writes back the rows’ earlier values. Rows that nothing changed since are left alone.'
  const lost = plan?.copy && plan.others !== 'no'
  return html`<${Dialog} wide title=${title} text=${text} foot=${html`<${Cancel} /><${B} primary data-focus disabled=${!plan || !!error || over.busy} onClick=${async () => { over.busy = true; draw(); await undo({ db, id: over.id }, true); over.busy = false; draw() }}>${over.busy ? 'Going back…' : change ? 'Undo' : 'Go back'}<//>`}>
    ${error ? html`<${Failure} error=${error} />` : !plan ? html`<div class="code wait">Checking…</div>` : html`
      ${many && html`<ul class="undoes">${plan.undoes.map((u, i) => html`<li key=${i}>${sqlFor(u)}</li>`)}</ul>`}
      ${plan.sql.length > 0 && html`<${Code} sql=${plan.sql.join('\n')} hide=${S.settings.hide} />`}
      ${lost && html`<${Note} kind="warn" icon="alert">${plan.others === 'yes' ? `Another program wrote to ${db}${plan.othersAt ? ' at ' + clock(plan.othersAt) : ''}. Everything it wrote after ${when} is removed too.` : `dbman wasn’t running the whole time since ${when}. Anything other programs wrote after that is removed too, including rows your app added.`}<//>`}
      <${Note} kind="ok" icon="undo">${plan.copy ? 'dbman keeps a copy of the current state, so you can come back.' : 'You can reverse this too, until something else changes.'}<//>`}
  <//>`
}

export function SnapshotDialog({ over: { db } }) {
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const send = async (e) => {
    e.preventDefault()
    setBusy(true)
    try {
      const x = await post(dbPath(db, 'snapshot'), { note })
      S.over = null
      say(`Snapshot taken (${bytes(x.size)})`)
      await refresh(db)
    } catch (e) { setError(e); setBusy(false) }
  }
  return html`<form onSubmit=${send}><${Dialog} title="Take a snapshot" text=${`Copies all of ${db} as it is now. It stays until you delete it.`} foot=${html`<${Cancel} /><button class="b p" disabled=${busy}>${busy ? 'Copying…' : 'Take a snapshot'}</button>`}>
    ${error && html`<${Failure} error=${error} />`}
    <${Field} label="Note" note="Optional. Helps you find it later."><input class="in" maxlength="200" placeholder="Before trying the new discount rules" value=${note} onInput=${(e) => setNote(e.target.value)} /><//>
  <//></form>`
}

// ---------- export ----------

export function ExportDialog({ over: { db, title, rows, sql, narrowed } }) {
  const [busy, setBusy] = useState('')
  const get = async (format) => {
    setBusy(format)
    try {
      await download(db, { format, name: title, ...(rows ? { rows } : { sql }) })
      shut()
    } catch (e) { setBusy(''); fail(e) }
  }
  const priv = S.settings.hide && rows && S.schemas[db]?.data?.tables.find((t) => t.name === rows.table)?.columns.some((c) => isPrivate(db, rows.table, c.name))
  return html`<${Dialog} title=${`Export ${title}`} text=${sql ? 'Runs the query again and saves every row, not only the ones shown.' : narrowed ? 'Your current search and filters are applied.' : 'Every row of the table.'} foot=${html`<${Cancel} />`}>
    <div class="tools">${[['csv', 'CSV'], ['json', 'JSON'], ['sql', 'SQL']].map(([f, l], i) => html`<${B} key=${f} data-focus=${i === 0 ? '' : null} icon="down" disabled=${!!busy} onClick=${() => get(f)}>${l}<//>`)}</div>
    <p class="muted small">CSV opens in spreadsheets, JSON suits code, and SQL holds INSERT statements for another database.</p>
    ${priv && html`<${Note} kind="warn" icon="alert">Private columns are only hidden on screen. The file holds their real values.<//>`}
  <//>`
}
