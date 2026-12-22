// A simple chart of a query's result: one measure, by one column. Bars for
// names, a line for dates and other things in order. The table beside it holds
// the same numbers.
import { useLayoutEffect, useRef, useState } from 'preact/hooks'
import { html, cx } from './lib.js'
import { isObj, show } from './values.js'

const num = (v) => { const n = typeof v === 'number' ? v : isObj(v) && ['int', 'num', 'real'].includes(v.t) ? +v.v : typeof v === 'string' && v.trim() !== '' && /^-?[\d.]+(e[+-]?\d+)?$/i.test(v.trim()) ? +v : NaN; return Number.isFinite(n) ? n : null }
const isDate = (v) => typeof v === 'string' && /^\d{4}-\d\d(-\d\d)?([ T]\d\d:\d\d.*)?$/.test(v)

// columnsFor finds what could be charted: { labels, measures }, as indexes
export function columnsFor(r) {
  if (!r?.columns || !r.rows?.length) return { labels: [], measures: [] }
  const labels = [], measures = []
  r.columns.forEach((c, i) => {
    const some = r.rows.slice(0, 200).map((x) => x[i]).filter((v) => v !== null)
    const numeric = some.length > 0 && some.every((v) => num(v) !== null)
    // an id counts rows, it doesn't measure anything
    if (numeric && !/(^|_)id$/i.test(c.name)) measures.push(i)
    labels.push(i)
  })
  return { labels, measures }
}
export const canChart = (r) => columnsFor(r).measures.length > 0 && r.columns.length > 1

const full = (n) => n.toLocaleString(undefined, { maximumFractionDigits: 6 })
const brief = (n, big) => (big ? new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(n) : full(n))

function ticks(lo, hi) {
  const span = hi - lo || 1, raw = span / 4, p = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 2.5, 5, 10].map((x) => x * p).find((x) => x >= raw)
  const out = []
  for (let v = Math.ceil(lo / step) * step; v <= hi + step * 1e-9; v += step) out.push(Math.abs(v) < step * 1e-9 ? 0 : +v.toPrecision(12))
  return out
}

const MAX_BARS = 40, MAX_POINTS = 2000

export function Chart({ r, hide }) {
  const { labels, measures } = columnsFor(r)
  const [y, setY] = useState(measures[0])
  const [x, setX] = useState(labels.find((i) => !measures.includes(i)) ?? labels.find((i) => i !== measures[0]))
  const rows = r.rows.map((row) => ({ name: hide[x] ? '••••••' : show(row[x]), raw: row[x], v: num(row[y]) })).filter((p) => p.v !== null)
  const inOrder = rows.length > 2 && (rows.every((p) => isDate(p.raw)) || (measures.includes(x) && rows.every((p) => num(p.raw) !== null)))
  const pick = (value, set, list, label) => html`<label class="inline">${label} <select class="in slim" onChange=${(e) => set(+e.target.value)}>${list.map((i) => html`<option key=${i} value=${i} selected=${i === value}>${r.columns[i].name}</option>`)}</select></label>`
  const cut = inOrder ? rows.slice(0, MAX_POINTS) : rows.slice(0, MAX_BARS)
  return html`<div class="chart"><div class="tools">${pick(y, setY, measures, 'Show')}${pick(x, setX, labels.filter((i) => i !== y), 'by')}<span class="sp"></span>${cut.length < rows.length && html`<span class="muted small">The first ${cut.length.toLocaleString()} of ${rows.length.toLocaleString()} rows</span>`}</div>
    ${hide[y] ? html`<p class="muted">This column is private and hidden.</p>` : !cut.length ? html`<p class="muted">There are no numbers to draw.</p>` : inOrder ? html`<${Line} points=${cut} name=${r.columns[y].name} by=${r.columns[x].name} />` : html`<${Bars} points=${cut} name=${r.columns[y].name} by=${r.columns[x].name} />`}</div>`
}

const Tip = ({ tip, name }) => tip && html`<div class="tip" style=${{ left: tip.x + 'px', top: tip.y + 'px' }}><strong>${full(tip.p.v)}</strong><span>${name}, ${tip.p.name}</span></div>`

function Bars({ points, name, by }) {
  const [tip, setTip] = useState(null)
  const box = useRef(null)
  const lo = Math.min(0, ...points.map((p) => p.v)), hi = Math.max(0, ...points.map((p) => p.v)), span = hi - lo || 1
  const zero = (-lo / span) * 100
  const at = (e, p) => { const b = box.current.getBoundingClientRect(), r = e.currentTarget.getBoundingClientRect(); setTip({ p, x: Math.min(b.width - 160, Math.max(0, (e.clientX || r.left + 200) - b.left + 12)), y: r.bottom - b.top }) }
  return html`<div class="bars" ref=${box} role="img" aria-label=${`Bars of ${name} by ${by}. The rows tab has the same numbers.`}>${points.map((p, i) => {
    const w = (Math.abs(p.v) / span) * 100, left = p.v < 0 ? zero - w : zero
    return html`<div key=${i} class=${cx('bar', tip?.p === p && 'on')} tabindex="0" onPointerMove=${(e) => at(e, p)} onPointerLeave=${() => setTip(null)} onFocus=${(e) => at(e, p)} onBlur=${() => setTip(null)}>
      <span class="name cut" title=${p.name}>${p.name}</span><span class="track"><b class=${p.v < 0 ? 'neg' : ''} style=${{ left: left + '%', width: `max(${p.v ? 2 : 0}px, ${w}%)` }}></b></span><span class="val">${full(p.v)}</span></div>`
  })}<${Tip} tip=${tip} name=${name} /></div>`
}

function Line({ points, name, by }) {
  const box = useRef(null)
  const [w, setW] = useState(700)
  const [at, setAt] = useState(null)
  useLayoutEffect(() => {
    const ro = new ResizeObserver(([e]) => setW(Math.max(280, Math.floor(e.contentRect.width))))
    ro.observe(box.current)
    return () => ro.disconnect()
  }, [])
  const H = 280, top = 14, bottom = 30, vals = points.map((p) => p.v)
  let lo = Math.min(...vals), hi = Math.max(...vals)
  if (lo >= 0) lo = 0 // from zero, unless something is below it
  if (hi <= 0) hi = 0
  if (lo === hi) hi = lo + 1
  const marks = ticks(lo, hi)
  hi = Math.max(hi, marks[marks.length - 1])
  const big = Math.max(Math.abs(lo), Math.abs(hi)) >= 10000
  const left = 16 + 7.5 * Math.max(...marks.map((m) => brief(m, big).length)), right = 24
  // Dates and numbers keep their distances. Anything else is evenly spaced.
  const pos = points.map((p) => (isDate(p.raw) ? Date.parse(p.raw.replace(' ', 'T').slice(0, 19).padEnd(10, '-01')) : num(p.raw)))
  const real = pos.every((v) => Number.isFinite(v)) && pos.every((v, i) => !i || v >= pos[i - 1]) && pos[pos.length - 1] > pos[0]
  const X = (i) => left + (real ? (pos[i] - pos[0]) / (pos[pos.length - 1] - pos[0]) : i / Math.max(1, points.length - 1)) * (w - left - right)
  const Y = (v) => top + (1 - (v - lo) / (hi - lo)) * (H - top - bottom)
  const path = points.map((p, i) => `${i ? 'L' : 'M'}${X(i).toFixed(1)} ${Y(p.v).toFixed(1)}`).join('')
  const label = (s) => (s.length > 16 ? s.slice(0, 16) + '…' : s)
  const names = []
  let edge = -Infinity
  points.forEach((p, i) => { const s = label(p.name), half = s.length * 3.6, x = Math.min(w - half - 2, Math.max(half + 2, X(i))); if (x - half > edge + 18) { names.push([x, s]); edge = x + half } })
  const near = (e) => { const x = e.clientX - box.current.getBoundingClientRect().left; let best = 0; points.forEach((_, i) => { if (Math.abs(X(i) - x) < Math.abs(X(best) - x)) best = i }); setAt(best) }
  const keys = (e) => { const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key]; if (d) { e.preventDefault(); setAt(Math.max(0, Math.min(points.length - 1, (at ?? -1) + d))) } }
  const last = points.length - 1
  return html`<div class="line" ref=${box} tabindex="0" role="img" aria-label=${`Line of ${name} by ${by}. The rows tab has the same numbers.`} onPointerMove=${near} onPointerLeave=${() => setAt(null)} onKeyDown=${keys} onBlur=${() => setAt(null)}>
    <svg width=${w} height=${H} aria-hidden="true">
      ${marks.map((m) => html`<g key=${m}><line x1=${left} x2=${w - right} y1=${Y(m)} y2=${Y(m)} class=${m === 0 ? 'base' : 'rule'} /><text x=${left - 8} y=${Y(m) + 4} text-anchor="end">${brief(m, big)}</text></g>`)}
      ${names.map(([x, s]) => html`<text key=${x} x=${x} y=${H - 8} text-anchor="middle">${s}</text>`)}
      <path d=${path} class="data" />
      ${at === null && html`<circle cx=${X(last)} cy=${Y(points[last].v)} r="4.500" class="dot" />`}
      ${at !== null && html`<line x1=${X(at)} x2=${X(at)} y1=${top} y2=${H - bottom} class="cross" /><circle cx=${X(at)} cy=${Y(points[at].v)} r="5" class="dot" />`}
    </svg>
    ${at !== null && html`<${Tip} name=${name} tip=${{ p: points[at], x: Math.min(w - 170, X(at) + 12), y: Math.max(0, Y(points[at].v) - 56) }} />`}</div>`
}
