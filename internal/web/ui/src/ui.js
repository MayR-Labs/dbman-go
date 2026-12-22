// Pieces used all over: buttons, dialogs, menus, notes and the toast
import { useEffect, useRef, useLayoutEffect } from 'preact/hooks'
import { html, cx, Icon, Sql, copyText } from './lib.js'
import { S, draw, say, shut, undo, act, holdToast } from './state.js'

export const B = ({ icon, small, primary, danger, quiet, children, class: c, ...more }) => html`<button type="button" class=${cx('b', small && 's', primary && 'p', danger && 'd', quiet && 'q', !children && 'only', c)} ...${more}>${icon && html`<${Icon} name=${icon} />`}${children}</button>`

export const Pill = ({ kind, icon, children, title }) => html`<span class=${cx('pill', kind)} title=${title}>${icon && html`<${Icon} name=${icon} />`}${children}</span>`

export const Note = ({ kind, icon = 'info', children }) => html`<div class=${cx('note', kind)}><${Icon} name=${icon} /><span>${children}</span></div>`

export const Head = ({ title, pills, text, children }) => html`<div class="head"><h1>${title}</h1>${pills}<span class="sp"></span>${children}${text && html`<p>${text}</p>`}</div>`

export const Seg = ({ value, options, onChange, label }) => html`<div class="seg" role="group" aria-label=${label}>${options.map(([v, l]) => html`<button type="button" key=${v} class=${v === value ? 'on' : ''} aria-pressed=${v === value} onClick=${() => onChange(v)}>${l}</button>`)}</div>`

export const Switch = ({ on, label, children, ...more }) => html`<button type="button" class=${cx('sync', on && 'on')} role="switch" aria-checked=${!!on} aria-label=${label} ...${more}><s></s>${children}</button>`

export const Field = ({ label, note, children, class: c }) => html`<label class=${cx('f', c)}><span>${label}</span>${children}${note && html`<small>${note}</small>`}</label>`

export const Code = ({ sql, hide }) => html`<pre class="code"><${Sql} text=${sql} hide=${hide} /></pre>`

export const Empty = ({ icon, title, children }) => html`<div class="empty">${icon && html`<${Icon} name=${icon} />`}<strong>${title}</strong><div>${children}</div></div>`

export const copy = async (text, what = 'Copied') => say((await copyText(text)) ? what : 'Your browser blocked copying')

// The error an answer brought, with the statement it was about when known
export const Failure = ({ error }) => error && html`<div class="note bad" role="alert"><${Icon} name="alert" /><span>${sentence(error.message)}</span></div>`
const sentence = (s) => (/^[a-z][a-z’']* /.test(s || '') ? s[0].toUpperCase() + s.slice(1) : s)

// Dialog traps the keyboard while open and gives focus back when it closes
export function Dialog({ title, text, children, foot, wide, class: c, onClose = shut, label }) {
  const box = useRef(null), settled = useRef(false)
  useLayoutEffect(() => {
    const before = document.activeElement
    return () => before?.isConnected && before.focus({ preventScroll: true })
  }, [])
  // The button that belongs in focus is often disabled until the server has
  // answered. Until then the dialog itself holds the focus, never the page.
  useLayoutEffect(() => {
    if (settled.current) return
    const el = box.current, at = document.activeElement
    if (el.contains(at) && at !== el) { settled.current = true; return }
    const wanted = el.querySelector('[data-focus]')
    const first = wanted ? (wanted.disabled ? el : wanted) : el.querySelector('.bd input:not([type=checkbox]):not([type=file]):not(:disabled), .bd select:not(:disabled), .bd textarea:not(:disabled)') || el.querySelector('footer .b.p:not(:disabled)') || el
    settled.current = first !== el
    first.focus({ preventScroll: true })
  })
  const keys = (e) => {
    if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); e.stopPropagation(); return onClose() }
    if (e.key !== 'Tab') return
    const all = [...box.current.querySelectorAll('button, input, select, textarea, a[href], [tabindex="0"]')].filter((x) => !x.disabled && x.offsetParent)
    if (!all.length) return
    const first = all[0], last = all[all.length - 1]
    if (e.shiftKey && (document.activeElement === first || document.activeElement === box.current)) { e.preventDefault(); last.focus() }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
  }
  return html`<div class="scrim" onMouseDown=${(e) => e.target === e.currentTarget && onClose()}>
    <div class=${cx('dlg', wide && 'wide', c)} role="dialog" aria-modal="true" aria-label=${label || title} tabindex="-1" ref=${box} onKeyDown=${keys}>
      ${title && html`<header><h2>${title}</h2>${text && html`<p>${text}</p>`}</header>`}
      ${children && html`<div class="bd">${children}</div>`}
      ${foot && html`<footer>${foot}</footer>`}
    </div>
  </div>`
}

export const Cancel = ({ children = 'Cancel' }) => html`<${B} onClick=${shut}>${children}<//>`

// UndoNote says before a change whether it can be undone
export const UndoNote = ({ plan }) => {
  if (!plan) return null
  if (plan.undo === 'none') return html`<${Note} kind="warn" icon="alert">This can’t be undone from dbman${plan.reason ? ': ' + plan.reason : ''}.<//>`
  return html`<${Note} kind="ok" icon="undo">${plan.undo === 'copy' ? 'A snapshot is taken first, so you can undo this.' : 'The rows’ current values are kept, so you can undo this.'}<//>`
}

export const PlanView = ({ plan, error, hide }) => html`
  ${error ? html`<${Failure} error=${error} />` : !plan ? html`<div class="code wait">Preparing the SQL…</div>` : html`
    <${Code} sql=${plan.statements.map((s) => s.sql).join('\n')} hide=${hide} />
    ${plan.warnings?.map((w) => html`<${Note} kind="warn" icon="alert">${w}<//>`)}
    <${UndoNote} plan=${plan} />`}`

// ---------- menus ----------

export function Menu() {
  const box = useRef(null)
  const m = S.menu
  useEffect(() => {
    if (!m) return
    const el = box.current, r = el.getBoundingClientRect()
    el.style.left = Math.max(8, Math.min(m.x, innerWidth - r.width - 8)) + 'px'
    el.style.top = Math.max(8, Math.min(m.y, innerHeight - r.height - 8)) + 'px'
    el.querySelector('button:not(:disabled)')?.focus()
    const away = (e) => { if (!el.contains(e.target)) close(false) }
    addEventListener('mousedown', away, true)
    addEventListener('resize', close)
    return () => { removeEventListener('mousedown', away, true); removeEventListener('resize', close) }
  }, [m])
  const close = (back = true) => {
    S.menu = null
    draw()
    if (back === true && m?.from?.isConnected) m.from.focus?.({ preventScroll: true })
  }
  const keys = (e) => {
    const all = [...box.current.querySelectorAll('button:not(:disabled)')], i = all.indexOf(document.activeElement)
    const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: all.length - 1 }[e.key]
    if (to !== undefined) { e.preventDefault(); all[(to + all.length) % all.length]?.focus() }
    if (e.key === 'Escape' || e.key === 'Tab') { e.preventDefault(); e.stopPropagation(); close() }
  }
  if (!m) return null
  return html`<div class="menu" role="menu" ref=${box} onKeyDown=${keys}>${m.items.map((it, i) => it === '-' ? html`<hr key=${i} />` : html`<button type="button" key=${i} role="menuitem" class=${it.danger ? 'd' : ''} disabled=${it.off} onClick=${() => { close(); act(it.run)() }}>
    <${Icon} name=${it.icon || 'minus'} /><span>${it.label}</span>${it.note && html`<small>${it.note}</small>`}</button>`)}</div>`
}

export const Toast = () => {
  const t = S.toast
  return html`<div id="toast" class=${cx(t && 'on', t?.bad && 'bad')} role="status" aria-live="polite" onPointerEnter=${() => holdToast(true)} onPointerLeave=${() => holdToast(false)} onFocusIn=${() => holdToast(true)} onFocusOut=${() => holdToast(false)}>${t && html`<span>${t.text}${t.undo && t.undo.db !== S.db ? ` (${t.undo.db})` : ''}</span>${t.undo && html`<button type="button" onClick=${() => undo(t.undo)}>Undo</button>`}<button type="button" class="x" aria-label="Dismiss" onClick=${() => { S.toast = null; draw() }}><${Icon} name="x" /></button>`}</div>`
}
