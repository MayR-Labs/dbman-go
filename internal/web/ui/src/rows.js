// A table's rows: the grid, its keyboard, editing, filters and paging
import { useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, plural, mod, same } from './lib.js'
import { S, draw, say, open, menu, locked, guard, auto, set, act, tableOf, linkOf, hidden, isPrivate, setPrivate, openTable, loadRows, pageSize, stage, removeRows, keepRow, addRow, newRows, changeOf, countChanges, changesIn, discard, review, sync, keyOf, dbOf, keep } from './state.js'
import { show, text, isNumber, isLong, isObj, editable, oneLine } from './values.js'
import { B, Head, Pill, Seg, Switch, Failure, Empty, copy } from './ui.js'
import { toggleAuto } from './shell.js'
import { native, ask } from './native.js'

export const ops = [['contains', 'contains'], ['=', 'is'], ['!=', 'isn’t'], ['<', 'is less than'], ['<=', 'is at most'], ['>', 'is more than'], ['>=', 'is at least'], ['starts', 'starts with'], ['ends', 'ends with'], ['null', 'is NULL'], ['notnull', 'isn’t NULL']]
const opText = Object.fromEntries(ops)

// ---------- what is on the page ----------

export const rowsOf = (t) => [...newRows(t.db, t.table), ...(t.data?.rows || [])]
export const sameRow = (a, b) => a && b && (a === b || (!a.isNew && !b.isNew && (a.key || b.key ? keyOf(a.key) === keyOf(b.key) : same(a.cells, b.cells))))

// placeOf finds a row, or what it became after loading again
export const placeOf = (t, row) => { const rows = rowsOf(t), i = rows.indexOf(row); return i >= 0 ? i : rows.findIndex((r) => sameRow(r, row)) }

// valueOf is what a cell shows: the unsaved value, or the loaded one.
// undefined means the database fills it in.
export function valueOf(t, row, i) {
  const name = t.data.columns[i]
  if (row.isNew) return row.set[name]
  const c = changeOf(t.db, t.table, row.key)
  return c && name in c.set ? c.set[name] : row.cells[i]
}

// exact is a value for a filter that has to match exactly that
const exact = (v) => (isObj(v) ? { t: v.t, v: v.v } : { t: typeof v === 'number' ? 'int' : typeof v === 'boolean' ? 'bool' : 'text', v: String(v) })
export const isFilter = (column, v) => (v === null ? { column, op: 'null', value: '' } : { column, op: '=', value: show(v), exact: exact(v) })

// follow opens the row a value links to
export function follow(t, table, fk, row) {
  const cols = t.data.columns
  const values = fk.columns.map((c) => valueOf(t, row, cols.indexOf(c)))
  if (values.some((v) => v === null || v === undefined)) return
  const to = fk.to?.length ? fk.to : fk.columns
  openTable(t.db, fk.table, { filters: to.map((c, i) => isFilter(c, values[i])) })
}

export function setFilters(t, filters) {
  Object.assign(t, { filters, page: 0, sel: null, picked: {} })
  keep()
  draw()
}
const setSort = (t, column, desc) => {
  Object.assign(t, { sort: column, desc: !!desc, page: 0 })
  keep()
  draw()
}

// why says what stops a cell from being edited, or ''
export function why(t, table, c, row) {
  if (!table.editable) return table.why || 'These rows can’t be edited'
  if (c.generated) return `${c.name} is computed by the database`
  if (c.auto && !row.isNew) return `The ${c.name} is set by the database`
  if (row.sent) return 'This row is being saved'
  if (!row.isNew && changeOf(t.db, t.table, row.key)?.sent?.key) return 'This row is being saved'
  if (!row.isNew && changeOf(t.db, t.table, row.key)?.del) return 'This row is marked for deletion'
  return ''
}

// beginEdit opens the right editor for a cell. start replaces its text.
export function beginEdit(t, table, row, i, start) {
  const c = table.columns[i]
  if (!guard(t.db)) return
  const no = why(t, table, c, row)
  if (no) return say(no)
  const v = valueOf(t, row, i)
  const long = isLong(v) || !editable(v) || (typeof v === 'string' && (v.length > 200 || v.includes('\n'))) || (isObj(v) && v.t === 'blob')
  if (long && start === undefined) return open('cell', { t, row, i })
  // from is the row as it was when the typing began: when someone else changes
  // it meanwhile, saving has to notice
  t.edit = { row: row.isNew ? row.id : keyOf(row.key), i, start, text: start, from: row }
  draw()
}

export function setNull(t, table, row, i) {
  const c = table.columns[i]
  if (!guard(t.db)) return
  const no = why(t, table, c, row)
  if (no) return say(no)
  if (c.notNull) return say(`${c.name} is required, so it can’t be NULL`)
  stage(t, row, c.name, null)
}

export const duplicate = (t, table, row) => {
  if (!guard(t.db)) return
  const values = {}
  let left = false
  table.columns.forEach((c, i) => {
    const v = valueOf(t, row, i)
    if (c.auto || c.generated || (c.pk && !c.auto) || c.unique || v === undefined) return
    if (isLong(v)) { left = true; return }
    values[c.name] = v
  })
  const r = addRow(t, values)
  t.sel = [0, Math.max(0, table.columns.findIndex((c) => !(c.name in values) && !c.auto && !c.generated))]
  if (left) say('Long values weren’t copied')
  return r
}

const asJSON = (t, row) => JSON.stringify(Object.fromEntries(t.data.columns.map((c, i) => [c, ((v) => (isObj(v) ? text(v) : v))(valueOf(t, row, i))])), null, 2)

function cellMenu(e, t, table, row, r, i) {
  const c = table.columns[i], v = valueOf(t, row, i), hide = hidden(t.db, t.table, c.name)
  const no = locked(t.db) || why(t, table, c, row)
  const gone = !row.isNew && changeOf(t.db, t.table, row.key)?.del
  t.sel = [r, i]
  const fks = table.foreignKeys.filter((f) => f.columns.includes(c.name))
  menu(e, [
    { icon: 'pen', label: 'Edit', note: 'Enter', off: !!no, run: () => beginEdit(t, table, row, i) },
    { icon: 'x', label: 'Set to NULL', note: 'Delete', off: !!no || c.notNull || v === null, run: () => setNull(t, table, row, i) },
    { icon: 'copy', label: 'Copy value', note: mod + ' C', off: hide, run: () => copyCell(t, row, i) },
    '-',
    !row.isNew && { icon: 'filter', label: v === null ? `Only where ${c.name} is NULL` : 'Only rows with this value', off: isLong(v), run: () => setFilters(t, [...t.filters.filter((f) => f.column !== c.name), isFilter(c.name, row.cells[i])]) },
    ...fks.map((f) => ({ icon: 'link', label: `Open in ${f.table}`, off: v === null || v === undefined, run: () => follow(t, table, f, row) })),
    { icon: 'row', label: 'Row details', run: () => showRow(t, row) },
    '-',
    { icon: 'copy', label: 'Copy row as JSON', off: !!S.settings.hide && table.columns.some((x) => isPrivate(t.db, t.table, x.name)), run: () => copy(asJSON(t, row), 'Row copied') },
    table.editable && { icon: 'plus', label: 'Duplicate row', off: !!locked(t.db), run: () => duplicate(t, table, row) },
    table.editable && (gone ? { icon: 'undo', label: 'Keep this row', run: () => keepRow(t, row.key) } : { icon: 'trash', label: row.isNew ? 'Remove new row' : 'Delete row', danger: true, off: !!locked(t.db), run: () => guard(t.db) && removeRows(t, [row]) }),
  ])
}

const headMenu = (e, t, table, c) => {
  const priv = isPrivate(t.db, t.table, c.name)
  menu(e, [
    { icon: 'down', label: 'Sort, smallest first', run: () => setSort(t, c.name) },
    { icon: 'up', label: 'Sort, largest first', run: () => setSort(t, c.name, true) },
    { icon: 'filter', label: 'Filter by this column', run: () => open('filter', { t, table, column: c.name }) },
    '-',
    { icon: priv ? 'view' : 'hide', label: priv ? 'This isn’t private' : 'Treat as private', note: priv ? '' : 'Hidden when you share your screen', run: () => setPrivate(t.db, t.table, c.name, !priv) },
    { icon: 'copy', label: 'Copy name', run: () => copy(c.name, 'Name copied') },
  ])
}

const copyCell = (t, row, i) => {
  const v = valueOf(t, row, i)
  if (isLong(v)) return open('cell', { t, row, i })
  return copy(text(v), 'Value copied')
}

export function showRow(t, row) {
  S.drawer = { t, row }
  draw()
}

// ---------- the grid ----------

function Cell({ t, table, c, v, row, hide }) {
  if (v === undefined) {
    if (c.auto) return html`<span class="null">auto</span>`
    if (c.default !== null) return html`<span class="null">default</span>`
    if (c.generated) return html`<span class="null">computed</span>`
    return c.notNull ? html`<span class="null need">required</span>` : html`<span class="null">NULL</span>`
  }
  if (v === null) return html`<span class="null">NULL</span>`
  if (hide) return html`<span class="mask" title="Private, hidden while you share your screen">••••••</span>`
  const s = oneLine(show(v))
  if (s === '') return html`<span class="null">empty</span>`
  const fk = linkOf(table, c.name)
  if (fk) return html`<button type="button" class="fk" tabindex="-1" title=${'Open in ' + fk.table} onClick=${(e) => { e.stopPropagation(); follow(t, table, fk, row) }}>${s}</button>`
  return s
}

function Editor({ t, c, row, i, done }) {
  const { current: ed } = useRef(t.edit), { from, start } = ed, v = valueOf(t, from, i)
  const el = useRef(null), over = useRef(false)
  const choices = c.class === 'enum' && c.enum?.length ? c.enum.map((x) => [x, x]) : c.class === 'bool' && (v === null || v === undefined || typeof v === 'boolean' || v === 0 || v === 1) ? (dbOf(t.db).type === 'pgsql' ? [['true', 'true'], ['false', 'false']] : [['1', '1 (true)'], ['0', '0 (false)']]) : null
  useLayoutEffect(() => { el.current.focus(); if (start === undefined) el.current.select?.() }, [])
  const end = (save, move) => {
    if (over.current) return
    over.current = true
    t.edit = null
    const s = el.current.value, { from } = ed, v = valueOf(t, from, i) // a save may have moved it on
    if (save && choices) {
      if (s === '\0') v !== null && v !== undefined && stage(t, from, c.name, null)
      else if (c.class === 'enum') stage(t, from, c.name, s)
      else stage(t, from, c.name, dbOf(t.db).type === 'pgsql' ? s === 'true' : +s)
    } else if (save && !(s === '' && (v === null || v === undefined))) stage(t, from, c.name, s)
    draw()
    done(move)
  }
  const keys = (e) => {
    e.stopPropagation()
    if (e.isComposing) return
    if (e.key === 'Enter') { e.preventDefault(); end(true) }
    if (e.key === 'Escape') { e.preventDefault(); end(false) }
    if (e.key === 'Tab') { e.preventDefault(); end(true, e.shiftKey ? -1 : 1) }
  }
  if (choices) return html`<select class="ed" ref=${el} aria-label=${'Edit ' + c.name} onKeyDown=${keys} onBlur=${() => end(true, null)}>${(!c.notNull || v === null || v === undefined) && html`<option value=${'\0'} selected=${v === null || v === undefined}>NULL</option>`}${choices.map(([x, l]) => html`<option key=${x} value=${x} selected=${text(v) === x}>${l}</option>`)}</select>`
  return html`<input class="ed" ref=${el} spellcheck="false" aria-label=${'Edit ' + c.name} value=${t.edit?.text ?? text(v)} onInput=${(e) => { if (t.edit) t.edit.text = e.target.value }} onKeyDown=${keys} onBlur=${() => end(true, null)} />`
}

export function Grid({ t, table }) {
  const wrap = useRef(null), last = useRef(null)
  const rows = rowsOf(t), cols = table.columns
  const hide = cols.map((c) => hidden(t.db, t.table, c.name))
  const fresh = newRows(t.db, t.table).length

  // a cell that was moved to comes into view, clear of the fixed headings
  useLayoutEffect(() => {
    const td = wrap.current.querySelector('td.sel'), w = wrap.current
    if (!td) return
    const top = w.querySelector('thead').offsetHeight, left = w.querySelector('.chk').offsetWidth
    if (td.offsetTop - top < w.scrollTop) w.scrollTop = td.offsetTop - top
    else if (td.offsetTop + td.offsetHeight > w.scrollTop + w.clientHeight) w.scrollTop = td.offsetTop + td.offsetHeight - w.clientHeight
    if (td.offsetLeft - left < w.scrollLeft) w.scrollLeft = td.offsetLeft - left
    else if (td.offsetLeft + td.offsetWidth > w.scrollLeft + w.clientWidth) w.scrollLeft = td.offsetLeft + td.offsetWidth - w.clientWidth
  }, [t.sel?.[0], t.sel?.[1], t.id])
  useEffect(() => { if (t.focus) { t.focus = false; wrap.current.focus({ preventScroll: true }) } })

  const to = (r, c) => {
    t.sel = [Math.max(0, Math.min(rows.length - 1, r)), Math.max(0, Math.min(cols.length - 1, c))]
    if (S.drawer) S.drawer = { t, row: rows[t.sel[0]] }
    draw()
  }
  const back = (move) => {
    if (move === null) return // the focus went elsewhere
    wrap.current?.focus({ preventScroll: true })
    if (move && t.sel) to(t.sel[0], t.sel[1] + move)
  }
  const paste = async () => {
    let s
    try { s = native ? await ask('paste') : await navigator.clipboard.readText() } catch { return say('Your browser blocked pasting. Press Enter to edit, then paste.') }
    if (!guard(t.db) || !t.sel) return
    const [r, c] = t.sel
    const block = s.includes('\t') ? s.replace(/\r?\n$/, '').split(/\r?\n/).map((x) => x.split('\t')) : [[s]]
    for (const [dy, line] of block.entries()) {
      for (const [dx, x] of line.entries()) {
        const row = rows[r + dy], col = cols[c + dx]
        if (!row || !col) continue
        const no = why(t, table, col, row)
        if (no) { say(no); continue }
        stage(t, row, col.name, x)
      }
    }
  }
  const keys = (e) => {
    if (e.target !== wrap.current) return
    const cmd = e.metaKey || e.ctrlKey
    if (!t.sel) {
      if (['ArrowDown', 'ArrowRight', 'Enter', 'Home'].includes(e.key) && rows.length) { e.preventDefault(); to(0, 0) }
      return
    }
    const [r, c] = t.sel, row = rows[r]
    if (!row) return
    const move = { ArrowLeft: [r, cmd ? 0 : c - 1], ArrowRight: [r, cmd ? cols.length : c + 1], ArrowUp: [cmd ? 0 : r - 1, c], ArrowDown: [cmd ? rows.length : r + 1, c], Home: [cmd ? 0 : r, 0], End: [cmd ? rows.length : r, cols.length], PageUp: [r - 15, c], PageDown: [r + 15, c] }[e.key]
    if (move) { e.preventDefault(); return to(...move) }
    if (e.key === 'Enter' || e.key === 'F2') { e.preventDefault(); return beginEdit(t, table, row, c) }
    if (e.key === 'Delete' || e.key === 'Backspace') { e.preventDefault(); return setNull(t, table, row, c) }
    if (e.key === ' ' && !row.isNew) { e.preventDefault(); return pick(r, e.shiftKey) }
    if (e.key === 'Escape') { t.sel = null; return draw() }
    if (cmd && e.key === 'c' && !String(getSelection())) { e.preventDefault(); return hide[c] ? say('This column is private and hidden') : copyCell(t, row, c) }
    if (cmd && e.key === 'v') { e.preventDefault(); return paste() }
    if (cmd && e.key === 'a') { e.preventDefault(); return all(true) }
    if (!cmd && !e.altKey && e.key.length === 1) { e.preventDefault(); beginEdit(t, table, row, c, e.key) }
  }
  const pick = (r, range) => {
    const row = rows[r], k = keyOf(row.key), on = !t.picked[k]
    const from = range && last.current !== null ? last.current : r
    for (let i = Math.min(from, r); i <= Math.max(from, r); i++) {
      const x = rows[i]
      if (!x || x.isNew) continue
      if (on) t.picked[keyOf(x.key)] = x
      else delete t.picked[keyOf(x.key)]
    }
    last.current = r
    draw()
  }
  const loaded = t.data.rows, every = loaded.length > 0 && loaded.every((r) => t.picked[keyOf(r.key)])
  const all = (on) => { t.picked = on ? Object.fromEntries(loaded.map((r) => [keyOf(r.key), r])) : {}; draw() }
  const canPick = table.editable

  return html`<div class=${cx('gridwrap', t.loading && 'busy')} ref=${wrap} tabindex="0" role="grid" aria-label=${`Rows of ${t.table}`} aria-rowcount=${t.data.total ?? -1} aria-activedescendant=${t.sel ? `c${t.sel[0]}-${t.sel[1]}` : null} onKeyDown=${keys}>
    <table class="grid"><thead><tr>
      <th class="chk">${canPick && html`<input type="checkbox" aria-label="Select every row on this page" checked=${every} onChange=${(e) => all(e.target.checked)} />`}</th>
      ${cols.map((c) => {
        const on = t.sort === c.name, fk = linkOf(table, c.name)
        return html`<th key=${c.name} class=${isNumber(c) ? 'num' : ''} aria-sort=${on ? (t.desc ? 'descending' : 'ascending') : 'none'} title=${c.comment || null} onContextMenu=${(e) => headMenu(e, t, table, c)}>
          <button type="button" class="sort" onClick=${() => (on ? (t.desc ? setSort(t, '') : setSort(t, c.name, true)) : setSort(t, c.name))}><span>${c.pk ? html`<${Icon} name="key" />` : fk ? html`<${Icon} name="link" />` : null}${c.name}${on ? (t.desc ? ' ↓' : ' ↑') : ''}${isPrivate(t.db, t.table, c.name) && html`<${Icon} name="hide" />`}</span><small>${c.type.toLowerCase() || 'any'}</small></button>
          <button type="button" class="more" aria-label=${`Options for ${c.name}`} onClick=${(e) => headMenu(e, t, table, c)}><${Icon} name="caret" /></button></th>`
      })}
    </tr></thead><tbody>
      ${rows.map((row, r) => {
        const key = row.isNew ? row.id : keyOf(row.key) || r, change = !row.isNew && changeOf(t.db, t.table, row.key)
        return html`<tr key=${key} class=${cx(row.isNew && 'new', change?.del && 'del', S.drawer && sameRow(S.drawer.row, row) && 'open')}>
          <td class="chk">${row.isNew ? html`<button type="button" tabindex="-1" aria-label="Remove new row" title="Remove new row" onClick=${() => removeRows(t, [row])}><${Icon} name="x" /></button>` : canPick && html`<input type="checkbox" tabindex="-1" aria-label=${`Select row ${r - fresh + 1}`} checked=${!!t.picked[key]} onClick=${(e) => { e.preventDefault(); const s = e.shiftKey; setTimeout(() => pick(r, s)) }} />`}<button type="button" tabindex="-1" aria-label=${`Open row ${r + 1}`} title="Row details" onClick=${() => { t.sel = [r, t.sel?.[1] ?? 0]; showRow(t, row) }}><${Icon} name="row" /></button></td>
          ${cols.map((c, i) => {
            const v = valueOf(t, row, i), sel = t.sel && t.sel[0] === r && t.sel[1] === i, ed = t.edit && t.edit.row === key && t.edit.i === i
            return html`<td key=${c.name} id=${sel ? `c${r}-${i}` : null} role="gridcell" aria-selected=${sel ? 'true' : null} class=${cx(isNumber(c) && 'num', change && c.name in change.set && 'chg', sel && 'sel', ed && 'editing')}
              onMouseDown=${(e) => { if (e.target.closest('input,select,.fk') || e.button) return; e.preventDefault(); wrap.current.focus({ preventScroll: true }); to(r, i) }}
              onDblClick=${(e) => !e.target.closest('input,select,.fk') && beginEdit(t, table, row, i)}
              onContextMenu=${(e) => !ed && cellMenu(e, t, table, row, r, i)}>
              ${ed ? html`<${Editor} t=${t} c=${c} row=${row} i=${i} done=${back} />` : html`<${Cell} t=${t} table=${table} c=${c} v=${v} row=${row} hide=${hide[i]} />`}</td>`
          })}
        </tr>`
      })}
    </tbody></table>
    ${!rows.length && html`<${Empty} icon="table" title=${t.q || t.filters.length ? 'No rows match' : 'No rows yet'}>${t.q || t.filters.length ? html`<${B} small onClick=${() => { t.q = ''; setFilters(t, []) }}>Clear search and filters<//>` : table.editable && !locked(t.db) ? html`<${B} small icon="plus" onClick=${() => newRow(t, table)}>Add the first row<//>` : null}<//>`}
  </div>`
}

const newRow = (t, table) => {
  if (!guard(t.db)) return
  addRow(t)
  t.sel = [0, Math.max(0, table.columns.findIndex((c) => !c.auto && !c.generated))]
  t.focus = true
  if (auto(t.db)) say('Fill in the row, then save it')
  draw()
}

// ---------- the screen ----------

function Search({ t }) {
  const [q, setQ] = useState(t.q)
  const timer = useRef()
  useEffect(() => { setQ(t.q) }, [t.q, t.id])
  return html`<div class="find"><${Icon} name="search" /><input class="in" type="search" placeholder="Search all columns" aria-label="Search rows" value=${q} onInput=${(e) => {
    const v = e.target.value
    setQ(v)
    clearTimeout(timer.current)
    timer.current = setTimeout(() => { Object.assign(t, { q: v, page: 0, sel: null }); keep(); draw() }, 250)
  }} /></div>`
}

export function TableHead({ t, table, go }) {
  const n = t.data?.total ?? table?.rows
  const count = t.q || t.filters.length ? table?.rows : n
  return html`<${Head} title=${t.table} pills=${html`${count !== null && count !== undefined && html`<${Pill}>${table?.approx && t.data?.total == null ? 'about ' : ''}${plural(count, 'row')}<//>`}${table && table.kind !== 'table' && html`<${Pill}>${table.kind === 'view' ? 'View' : 'Virtual table'}<//>`}${table && !table.editable && html`<${Pill} kind="warn" icon="lock" title=${table.why}>${table.why || 'Read-only'}<//>`}`}>
    <${Seg} label="What to show" value=${t.view} options=${[['rows', 'Rows'], ['structure', 'Structure']]} onChange=${go} />
  <//>`
}

export function Rows({ t, table, go }) {
  useEffect(() => { loadRows(t) }, [t.id, t.q, JSON.stringify(t.filters), t.sort, t.desc, t.page, pageSize(), S.version[t.db]])
  const picked = Object.values(t.picked), no = locked(t.db), can = table?.editable
  const size = pageSize(), total = t.data?.total, first = t.page * size, shown = t.data?.rows.length || 0
  const more = total == null ? shown === size : first + shown < total
  const turn = (by) => { Object.assign(t, { page: t.page + by, sel: null, picked: {} }); draw() }
  const anyPrivate = table?.columns.some((c) => isPrivate(t.db, t.table, c.name))
  return html`<div class="full"><${TableHead} t=${t} table=${table} go=${go} />
    <div class="tools"><${Search} t=${t} />
      ${t.filters.map((f, i) => html`<${B} key=${i} class="chip" title="Remove this filter" onClick=${() => setFilters(t, t.filters.filter((_, x) => x !== i))}><span class="cut">${f.column} ${opText[f.op]}${/null/.test(f.op) ? '' : ` “${hidden(t.db, t.table, f.column) ? '••••' : f.value}”`}</span><${Icon} name="x" /><//>`)}
      <${B} icon="filter" disabled=${!table} onClick=${() => open('filter', { t, table })}>Filter<//>
      ${(anyPrivate || S.settings.hide) && html`<${B} icon=${S.settings.hide ? 'view' : 'hide'} aria-pressed=${!!S.settings.hide} title="Hide private columns, such as emails, while you share your screen" onClick=${act(() => set({ hide: !S.settings.hide }))}><span class="hidem">${S.settings.hide ? 'Show private' : 'Hide private'}</span><//>`}
      <span class="sp"></span>
      ${picked.length > 0 && html`<${B} icon="pen" disabled=${!!no} onClick=${() => guard(t.db) && open('bulk', { t, table, rows: picked })}>Edit ${picked.length}<//><${B} danger icon="trash" disabled=${!!no} onClick=${() => guard(t.db) && removeRows(t, picked)}>Delete ${picked.length}<//>`}
      ${!picked.length && html`<${B} icon="refresh" title="Load the rows again" aria-label="Load the rows again" onClick=${() => loadRows(t)} />`}
      ${!picked.length && table?.kind === 'table' && html`<${B} icon="up" title="Add rows from a CSV or JSON file" disabled=${!!no} onClick=${() => guard(t.db) && open('import', { db: t.db, table: t.table })}><span class="hidem">Import</span><//>`}
      <${B} icon="down" title="Download these rows" onClick=${() => open('export', { db: t.db, title: t.table, rows: { table: t.table, sort: t.sort, desc: t.desc, filters: t.filters, search: t.q }, narrowed: !!(t.q || t.filters.length) })}><span class="hidem">Export</span><//>
      <${B} primary icon="plus" disabled=${!!no || !can || !t.data} onClick=${() => newRow(t, table)}>Add row<//>
    </div>
    ${t.error ? html`<div class="gridwrap pad"><${Failure} error=${t.error} /><div><${B} icon="refresh" onClick=${() => loadRows(t)}>Try again<//></div></div>` : t.data && table && t.data.columns.length === table.columns.length ? html`<${Grid} t=${t} table=${table} />` : html`<div class="gridwrap wait">Loading…</div>`}
    <div class="status"><${Switch} on=${auto(t.db)} label="Auto-sync" disabled=${!!no || dbOf(t.db)?.production} title=${dbOf(t.db)?.production ? 'Never on for production' : 'Save each edit at once instead of collecting them'} onClick=${toggleAuto}>Auto-sync ${dbOf(t.db)?.production ? 'is never on here' : auto(t.db) ? 'on: edits save at once' : 'off'}<//>
      <span class="sp"></span>
      <span class="pager">${(t.page > 0 || more) && html`<${B} small quiet icon="prev" aria-label="Previous page" disabled=${!t.page || t.loading} onClick=${() => turn(-1)} />`}<span>${shown ? `Rows ${(first + 1).toLocaleString()} to ${(first + shown).toLocaleString()}${total != null ? ` of ${total.toLocaleString()}` : ''}` : 'No rows'}</span>${(t.page > 0 || more) && html`<${B} small quiet icon="next" aria-label="Next page" disabled=${!more || t.loading} onClick=${() => turn(1)} />`}</span>
      <span class="hidem">Double-click to edit, <kbd>${mod} K</kbd> to search</span></div>
  </div>`
}

// ---------- the bar about unsaved changes ----------

export function Bar() {
  const db = S.db
  if (!db || !countChanges(db)) return null
  // with auto-sync, only new rows wait, and what couldn't be saved
  const news = Object.values(S.pending[db]).reduce((n, p) => n + p.ins.length, 0), quick = auto(db) && (S.saving[db] > 0 || news === countChanges(db))
  const n = quick ? news : countChanges(db)
  if (!n) return null
  const tables = Object.keys(S.pending[db]).filter((t) => (quick ? newRows(db, t).length : changesIn(db, t)))
  const where = tables.length > 3 ? plural(tables.length, 'table') : tables.join(', ')
  return html`<div id="bar"><strong>${quick ? plural(n, 'new row') + ' not saved yet' : plural(n, 'unsaved change')}</strong><span class="muted hidem">in ${where}. ${quick ? 'Fill in the row, then save.' : auto(db) ? 'Saving at once didn’t work, so nothing is written until you save.' : 'Nothing is written until you save.'}</span><span class="sp"></span>
    <${B} onClick=${() => { discard(db); say('Changes discarded') }}>Discard<//>${quick ? html`<${B} primary icon="check" onClick=${() => sync(db, true)}>Save<//>` : html`<${B} primary title=${mod + ' S'} onClick=${() => review(db)}>Review and save<//>`}</div>`
}
