// Settings: what is personal, and what the project's config says
import { html, cx, bytes, useLoad } from './lib.js'
import { api } from './api.js'
import { S, act, set, sizes, pageSize, useInfo } from './state.js'
import { Head, Seg, Switch, Failure } from './ui.js'
import { toggleAuto } from './shell.js'
import { native, isMac } from './native.js'

export const accents = [['cobalt', 'Cobalt'], ['sky', 'Sky'], ['teal', 'Teal'], ['violet', 'Violet'], ['plum', 'Plum'], ['slate', 'Slate']]

const Row = ({ name, text, children }) => html`<tr><td><strong>${name}</strong><br /><span class="muted">${text}</span></td><td class="end">${children}</td></tr>`

export function Settings() {
  const file = useLoad(() => api('/config'), [S.info.configError])
  useInfo([])
  const i = S.info, put = act(set), accent = S.settings.accent || 'cobalt'
  return html`<div class="pad"><${Head} title="Settings" text="Yours stay on this computer. The project’s live in dbman.yaml, so your team gets the same setup." />
    <div class="card"><h2>Yours</h2><table class="list prefs"><tbody>
      <${Row} name="Colour" text="For buttons, links and what is selected"><div class="swatches" role="radiogroup" aria-label="Colour">${accents.map(([k, l]) => html`<button type="button" key=${k} class=${cx('sw', accent === k && 'on')} data-accent=${k} role="radio" aria-checked=${accent === k} aria-label=${l} title=${l} onClick=${() => put({ accent: k })}></button>`)}</div><//>
      <${Row} name="Appearance" text="System follows your computer"><${Seg} label="Appearance" value=${['light', 'dark'].includes(S.settings.theme) ? S.settings.theme : 'system'} options=${[['system', 'System'], ['light', 'Light'], ['dark', 'Dark']]} onChange=${(theme) => put({ theme })} /><//>
      <${Row} name="Auto-sync" text="Save each edit at once instead of collecting them. Never applies to production."><${Switch} on=${S.settings.autoSync} label="Auto-sync" onClick=${toggleAuto} /><//>
      <${Row} name="Hide private columns" text="Masks emails, phone numbers and the like while you share your screen"><${Switch} on=${S.settings.hide} label="Hide private columns" onClick=${() => put({ hide: !S.settings.hide })} /><//>
      <${Row} name="Rows on a page" text="More rows take longer to load"><${Seg} label="Rows on a page" value=${pageSize()} options=${sizes.map((n) => [n, n])} onChange=${(n) => put({ pageSize: n })} /><//>
    </tbody></table></div>
    <div class="card"><h2>The project’s</h2><table class="list prefs"><tbody>
      <${Row} name="Snapshots kept" text="Automatic copies per database"><span class="mono">${i.keep}</span><//>
      <${Row} name="Largest automatic snapshot" text="Larger databases keep the changed rows instead"><span class="mono">${bytes(i.maxSizeMB * 2 ** 20)}</span><//>
      <${Row} name="Space for all snapshots" text=${`Using ${bytes(i.used)} now, in ${i.stateDir}`}><span class="mono">${bytes(i.maxTotalMB * 2 ** 20)}</span><//>
      <${Row} name="Snapshots follow the Git branch" text=${i.followBranch ? `Now on ${i.branch || 'no branch'}. Switching keeps each branch’s data, and never replaces it by itself.` : 'Off. Set snapshots.followBranch to keep each branch’s data.'}><span class="mono">${i.followBranch ? 'on' : 'off'}</span><//>
      <${Row} name="Migrations" text="Where structure changes are written, and for which tool"><span class="mono">${i.migrations.dir}, ${i.migrations.style}</span><//>
      <${Row} name="Port" text="Tried when dbman starts from this project. The next free one is used when it is busy."><span class="mono">${i.configPort}</span><//>
    </tbody></table></div>
    <div class="card"><h2>${i.config || 'dbman.yaml'}</h2>${file.error ? html`<${Failure} error=${file.error} />` : file.data?.text ? html`<pre class="code">${file.data.text}</pre>` : html`<p class="none">${file.loading ? 'Loading…' : file.data?.error || 'This folder has none yet. Run dbman init, or add a database.'}</p>`}</div>
    <p class="muted small">dbman ${i.version}, by MLabs. <a href="https://github.com/MayR-Labs/dbman-go" target="_blank" rel="noreferrer">Source and docs</a>${isMac && !native && html`<br />Run <code>dbman app</code> in a terminal to make it an app on this Mac, with its own windows and icon.`}</p></div>`
}
