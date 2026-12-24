// The home screen: every project dbman has opened, and opening another
import { useEffect, useRef, useState } from 'preact/hooks'
import { html, cx, Icon, Mark, ago, useLoad, copyText } from './lib.js'
import { top } from './api.js'
import { S, draw, say, look, menu, act, open, openWindow, visit, products } from './state.js'
import { native, ask } from './native.js'
import { again } from './menus.js'
import { B, Dialog, Pill, Failure, Empty } from './ui.js'

export async function startHome() {
  const [home, settings] = await Promise.all([top('/home'), top('/settings')])
  Object.assign(S, { home, settings: settings || {} })
  look()
  document.title = 'dbman'
  if (location.hash === '#open') {
    history.replaceState(null, '', location.pathname)
    setTimeout(act(choose))
  }
  const refresh = () => document.visibilityState === 'visible' && reload().catch((e) => { if (e.status === 401 || e.code === 'offline') { S.offline = true; draw() } })
  setInterval(refresh, 5000)
  document.addEventListener('visibilitychange', refresh)
  draw()
}

export async function reload() {
  S.home = await top('/home')
  S.offline = false
  draw()
}

// openPlace opens a folder, or a database file, and returns its page
async function openPlace(place) {
  const at = place.file
    ? { dir: place.file.replace(/[/\\][^/\\]*$/, '') || '/', add: [{ type: 'sqlite', path: place.file }] }
    : { dir: place.dir }
  return (await top('/open', { method: 'POST', body: at })).path
}

// choosePlace has the Mac app ask for a folder or file, and opens that
export async function choosePlace() {
  const at = await ask('choose') // a folder ends in a slash
  return at && openPlace(at.endsWith('/') ? { dir: at } : { file: at })
}

const choose = async () => {
  if (!native) return open('open')
  const to = await choosePlace()
  if (to) await visit(to)
}

// short writes the home folder as ~
export const short = (path) => {
  const h = S.home?.home
  return h && (path === h || path.startsWith(h + '/') || path.startsWith(h + '\\')) ? '~' + path.slice(h.length) : path
}

export function Home() {
  const [find, setFind] = useState('')
  const all = S.home.projects, words = find.toLowerCase().split(/\s+/).filter(Boolean)
  const shown = all.filter((p) => words.every((w) => `${p.name} ${p.dir} ${p.dbs.map((d) => d.name).join(' ')}`.toLowerCase().includes(w)))
  return html`<div class="home"><div>
    <div class="hello"><span class="logo"><${Mark} /></span><div><h1>dbman</h1><p>${S.home.version}, on localhost:${S.home.port}</p></div><span class="sp"></span><${B} primary icon="folder" onClick=${act(choose)}>Open a project<//></div>
    ${S.offline && html`<div class="note warn" role="alert"><${Icon} name="alert" /><span>dbman isn’t running.${!native && html` Run <code>dbman</code> in a terminal, and it opens here.`}</span>${native && html`<span class="sp"></span><${B} small onClick=${again}>Start it<//>`}</div>`}
    ${all.length > 6 && html`<input class="in" placeholder="Find a project" aria-label="Find a project" value=${find} onInput=${(e) => setFind(e.target.value)} />`}
    ${all.length ? html`<div class="card">${shown.map((p) => html`<${Project} key=${p.id} p=${p} />`)}${!shown.length && html`<${Empty} title="Nothing matches">No project has that name, folder or database.<//>`}</div>`
      : html`<div class="card"><${Empty} icon="folder" title="No projects yet">Open the folder of one, or run <code>dbman</code> in it. It stays in this list.<//></div>`}
  </div></div>
  ${S.over?.kind === 'open' && html`<${OpenDialog} />`}`
}

function Project({ p }) {
  const more = (e) => menu(e, [
    { icon: 'open', label: 'Open in a new window', off: p.missing, run: () => openWindow('', p.path) },
    { icon: 'copy', label: 'Copy its folder', run: async () => { await copyText(p.dir); say('Copied') } },
    '-',
    { icon: 'x', label: 'Take off this list', run: async () => { await top('/projects/' + p.id, { method: 'DELETE' }); await reload(); say('It is off the list. Its files and databases stay as they are.') } },
  ])
  const kinds = [...new Set(p.dbs.map((d) => d.type))]
  return html`<div class=${cx('proj', p.open && 'here')} onContextMenu=${more}><${Icon} name=${p.only ? 'db' : 'folder'} />
    <div class="what"><button type="button" class="go cut" disabled=${p.missing} onClick=${act(() => visit(p.path))}>${p.name}</button><span class="mono muted small cut" title=${p.dir}>${short(p.dir)}</span></div>
    <div class="has">${p.missing ? html`<${Pill} kind="warn">Folder is gone<//>` : p.error ? html`<${Pill} kind="bad">Its config has a problem<//>` : html`${p.dbs.length > 3 ? html`<${Pill}>${p.dbs.length} databases<//>` : p.only && p.dbs.length === 1 && p.dbs[0].name === p.name ? null : p.dbs.map((d) => html`<${Pill} key=${d.name}>${d.name}<//>`)}${kinds.map((k) => html`<${Pill} key=${k}>${products[k]}<//>`)}${p.dbs.some((d) => d.production) && html`<${Pill} kind="bad">Production<//>`}`}</div>
    <span class="when">${ago(p.at)}</span>
    <${B} quiet small icon="more" aria-label=${`More for ${p.name}`} aria-haspopup="menu" onClick=${more} /></div>`
}

const shut = () => { S.over = null; draw() }

// OpenDialog walks through folders. Browsers don't tell a page where a chosen
// file is, so dbman lists them.
function OpenDialog() {
  const [path, setPath] = useState(() => { try { return localStorage.getItem('dbman-place') || '' } catch { return '' } })
  const [typed, setTyped] = useState('')
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const list = useRef(null)
  const here = useLoad(async () => {
    try { return await top('/folders?path=' + encodeURIComponent(path)) } catch (e) {
      if (!path || typed) throw e
      setPath('') // the folder of last time is gone
    }
  }, [path])
  const at = here.data
  const start = async (place) => {
    setBusy(true)
    setError(null)
    try { await visit(await openPlace(place)) } catch (e) { setError(e); setBusy(false) }
  }
  useEffect(() => {
    if (!at) return
    if (at.file) { start({ file: at.file }); return }
    setTyped(short(at.path))
    list.current?.scrollTo(0, 0)
    try { localStorage.setItem('dbman-place', at.path) } catch { /* it just isn't remembered */ }
  }, [at])
  const walk = (to) => { setError(null); setPath(to) }
  const name = at?.path?.split(/[/\\]/).filter(Boolean).pop() || at?.path
  return html`<${Dialog} title="Open a project" text="Choose its folder, or a SQLite file." wide onClose=${shut} foot=${html`<${B} onClick=${shut}>Cancel<//><${B} primary disabled=${!at?.path || busy || here.loading || (at.home && !at.project)} onClick=${() => start({ dir: at.path })}>${busy ? 'Opening…' : at?.home && !at.project ? 'Choose a folder' : `Open ${name || ''}`}<//>`}>
    <form class="where" onSubmit=${(e) => { e.preventDefault(); typed === path ? here.reload() : walk(typed) }}><${B} icon="back" title="The folder above" aria-label="The folder above" disabled=${!at?.up} onClick=${() => walk(at.up)} /><input class="in mono" data-focus aria-label="Folder" autocomplete="off" spellcheck="false" value=${typed} onInput=${(e) => setTyped(e.target.value)} /><button class="b">Go</button></form>
    <div class="places" ref=${list}>${at?.folders?.map((f) => html`<button type="button" key=${f.path} class=${f.project ? 'has' : ''} onClick=${() => walk(f.path)}><${Icon} name="folder" /><span class="cut">${f.name}</span>${f.project && html`<span class="sp"></span><${Pill}>dbman.yaml<//>`}</button>`)}
      ${at?.files?.map((f) => html`<button type="button" key=${f.path} class="file" disabled=${busy} onClick=${() => start({ file: f.path })}><${Icon} name="db" /><span class="cut">${f.name}</span></button>`)}
      ${at && !at.folders?.length && !at.files?.length && html`<p>There are no folders or databases in here.</p>`}</div>
    ${(error || here.error) && html`<${Failure} error=${error || here.error} />`}
  <//>`
}
