// The diagram: every table and the links between them. Tables others link to
// stand on the left; they can be dragged, and stay where they are put.
import { useEffect, useMemo, useRef, useState } from 'preact/hooks'
import { html, cx, plural } from './lib.js'
import { S, act, set, openTable, schemaOf } from './state.js'
import { B, Head, Empty, Failure } from './ui.js'

const W = 226, HEAD = 37, ROW = 27, GAP = 116, SHOWN = 14

// shownColumns keeps wide tables short: keys and links first of all
function shownColumns(t) {
  if (t.columns.length <= SHOWN) return t.columns
  const linked = new Set(t.foreignKeys.flatMap((f) => f.columns))
  const must = t.columns.filter((c) => c.pk || linked.has(c.name))
  const rest = t.columns.filter((c) => !must.includes(c)).slice(0, Math.max(0, SHOWN - 1 - must.length))
  return t.columns.filter((c) => must.includes(c) || rest.includes(c))
}
const heightOf = (t) => HEAD + shownColumns(t).length * ROW + (t.columns.length > shownColumns(t).length ? ROW : 0)

// place puts each table in the column after the last table it links to
export function place(tables) {
  const by = new Map(tables.map((t) => [t.name, t])), depth = new Map()
  const linked = new Set(tables.flatMap((t) => t.foreignKeys.filter((f) => by.has(f.table) && f.table !== t.name).flatMap((f) => [t.name, f.table])))
  const deep = (t, path = new Set()) => {
    if (depth.has(t.name)) return depth.get(t.name)
    if (path.has(t.name)) return 0 // tables that link in a circle
    path.add(t.name)
    const n = Math.max(0, ...t.foreignKeys.filter((f) => by.has(f.table) && f.table !== t.name).map((f) => deep(by.get(f.table), path) + 1))
    path.delete(t.name)
    depth.set(t.name, n)
    return n
  }
  const layers = []
  for (const t of tables) if (linked.has(t.name)) (layers[deep(t)] ||= []).push(t)
  const out = {}, middle = {}
  let x = 40, low = 40
  for (const layer of layers.filter(Boolean)) {
    const wish = (t) => { const m = t.foreignKeys.map((f) => middle[f.table]).filter((v) => v !== undefined); return m.length ? m.reduce((a, b) => a + b, 0) / m.length : Infinity }
    layer.sort((a, b) => wish(a) - wish(b))
    let y = 40
    for (const t of layer) {
      if (y > 40 && y + heightOf(t) > 1300) { x += W + 60; y = 40 }
      out[t.name] = [x, y]
      middle[t.name] = y + heightOf(t) / 2
      y += heightOf(t) + 36
      low = Math.max(low, y)
    }
    x += W + GAP
  }
  const alone = tables.filter((t) => !linked.has(t.name)), wide = Math.max(4, Math.floor((x - 40) / (W + 40)))
  const base = Object.keys(out).length ? low + 24 : 40
  const ys = Array(wide).fill(base)
  for (const t of alone) {
    const i = ys.indexOf(Math.min(...ys))
    out[t.name] = [40 + i * (W + 40), ys[i]]
    ys[i] += heightOf(t) + 36
  }
  return out
}

function Wire({ a, b, at, to, column, target }) {
  const y = (t, p, c) => { const i = shownColumns(t).findIndex((x) => x.name === c); return p[1] + HEAD + (i < 0 ? 0 : i * ROW + ROW / 2) }
  const y1 = y(a, at, column), y2 = y(b, to, target)
  let d, x1, x2
  if (Math.abs(at[0] - to[0]) < W) { // one above the other: go around the side
    x1 = at[0] + W; x2 = to[0] + W
    const out = Math.max(x1, x2) + 46
    d = `M${x1} ${y1}C${out} ${y1} ${out} ${y2} ${x2} ${y2}`
  } else {
    const left = at[0] > to[0]
    x1 = left ? at[0] : at[0] + W
    x2 = left ? to[0] + W : to[0]
    const m = (x1 + x2) / 2
    d = `M${x1} ${y1}C${m} ${y1} ${m} ${y2} ${x2} ${y2}`
  }
  return html`<g><path d=${d} /><circle cx=${x1} cy=${y1} r="3.500" class="from" /><circle cx=${x2} cy=${y2} r="4" class="to" /></g>`
}

export function Diagram() {
  const db = S.db, sc = schemaOf(db), key = `${S.info.dir}|${db}`
  const tables = (sc?.tables || []).filter((t) => t.kind !== 'virtual')
  const auto = useMemo(() => place(tables), [sc])
  const kept = S.settings.diagram?.[key] || {}
  const [move, setMove] = useState(null) // the table being dragged, and where it is
  const [zoom, setZoom] = useState(1)
  const [over, setOver] = useState(null)
  const box = useRef(null), drag = useRef(null)
  const pos = Object.fromEntries(tables.map((t) => [t.name, move?.name === t.name ? move.at : kept[t.name] || auto[t.name]]))
  const width = Math.max(...Object.values(pos).map((p) => p[0] + W), 0) + 80, height = Math.max(...tables.map((t) => pos[t.name][1] + heightOf(t)), 0) + 80
  const fit = () => { const b = box.current; if (b) { setZoom(Math.max(0.25, Math.min(1, b.clientWidth / width, b.clientHeight / height))); b.scrollTo(0, 0) } }
  useEffect(() => { if (tables.length) fit() }, [db, !!sc])
  if (S.schemas[db]?.error) return html`<div class="pad"><${Head} title="Diagram" /><${Failure} error=${S.schemas[db].error} /></div>`
  if (!sc) return html`<div class="pad"><${Head} title="Diagram" /><p class="muted">Loading…</p></div>`
  if (!tables.length) return html`<div class="pad"><${Head} title="Diagram" /><${Empty} icon="dia" title="Nothing to draw yet">Tables show up here once ${db} has some.<//></div>`
  const start = (e, name) => {
    if (e.button) return
    drag.current = { name, x: e.clientX, y: e.clientY, from: pos[name], moved: false }
    e.currentTarget.setPointerCapture(e.pointerId)
  }
  const track = (e) => {
    const d = drag.current
    if (!d) return
    const dx = (e.clientX - d.x) / zoom, dy = (e.clientY - d.y) / zoom
    if (!d.moved && Math.hypot(dx, dy) < 4) return
    d.moved = true
    setMove({ name: d.name, at: [Math.max(0, Math.round(d.from[0] + dx)), Math.max(0, Math.round(d.from[1] + dy))] })
  }
  const drop = () => {
    const d = drag.current
    drag.current = null
    if (!d) return
    if (!d.moved) return openTable(db, d.name)
    if (move) act(set)({ diagram: { ...S.settings.diagram, [key]: { ...kept, [d.name]: move.at } } })
    setMove(null)
  }
  const wires = tables.flatMap((t) => t.foreignKeys.flatMap((f, i) => {
    const to = tables.find((x) => x.name === f.table)
    return to ? [{ key: t.name + i, a: t, b: to, column: f.columns[0], target: f.to?.[0] || to.columns.find((c) => c.pk)?.name }] : []
  }))
  const near = over && new Set([over, ...wires.filter((w) => w.a.name === over || w.b.name === over).flatMap((w) => [w.a.name, w.b.name])])
  return html`<div class="diagram"><${Head} title="Diagram" pills=${html`<span class="pill">${plural(tables.length, 'table')}</span><span class="pill">${plural(wires.length, 'link')}</span>`}>
      ${Object.keys(kept).length > 0 && html`<${B} onClick=${act(() => { const all = { ...S.settings.diagram }; delete all[key]; return set({ diagram: all }) })}>Tidy up<//>`}
      <div class="zoom"><${B} icon="minus" aria-label="Zoom out" onClick=${() => setZoom(Math.max(0.25, zoom - 0.15))} /><${B} onClick=${fit} title="Fit everything">${Math.round(zoom * 100)}%<//><${B} icon="plus" aria-label="Zoom in" onClick=${() => setZoom(Math.min(1.6, zoom + 0.15))} /></div>
    <//>
    <div class="dia" ref=${box}><div class="room" style=${{ width: width * zoom + 'px', height: height * zoom + 'px' }}><div class="sheet" style=${{ width: width + 'px', height: height + 'px', transform: `scale(${zoom})` }}>
      <svg width=${width} height=${height} aria-hidden="true">${wires.map((w) => html`<g key=${w.key} class=${cx('wire', near && (w.a.name === over || w.b.name === over ? 'hot' : 'cold'))}><${Wire} ...${w} at=${pos[w.a.name]} to=${pos[w.b.name]} /></g>`)}</svg>
      ${tables.map((t) => {
        const cols = shownColumns(t), left = t.columns.length - cols.length
        return html`<button type="button" key=${t.name} class=${cx('ent', move?.name === t.name && 'moving', near && !near.has(t.name) && 'cold')} style=${{ left: pos[t.name][0] + 'px', top: pos[t.name][1] + 'px' }} title=${t.name}
          onPointerDown=${(e) => start(e, t.name)} onPointerMove=${track} onPointerUp=${drop} onPointerCancel=${() => { drag.current = null; setMove(null) }} onPointerEnter=${() => !drag.current && setOver(t.name)} onPointerLeave=${() => !drag.current && setOver(null)} onKeyDown=${(e) => e.key === 'Enter' && openTable(db, t.name)}>
          <b><span class="cut">${t.name}</span><span class="faint">${t.kind === 'view' ? 'view' : t.rows?.toLocaleString() ?? ''}</span></b>
          ${cols.map((c) => { const fk = t.foreignKeys.some((f) => f.columns.includes(c.name)); return html`<div key=${c.name}><span class="cut">${c.name}</span><i class="cut">${c.pk ? 'key' : fk ? 'link' : c.type.toLowerCase()}</i></div>` })}
          ${left > 0 && html`<div><i>and ${left} more</i></div>`}</button>`
      })}
    </div></div></div></div>`
}
