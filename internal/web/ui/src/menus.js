// What the menus of the Mac app do, and finishing before a window closes
import { native, ask, revive } from './native.js'
import { S, go, routes, open, openSql, closeTab, openWindow, visit, act, fail, resume, countChanges } from './state.js'
import { choosePlace, reload } from './home.js'

const all = () => S.dbs.reduce((n, d) => n + countChanges(d.name), 0)
const saving = () => Object.values(S.saving).some(Boolean)

async function leave() {
  document.activeElement?.blur() // an edit still being typed counts
  if (saving()) {
    ask('wait')
    while (saving()) await new Promise((r) => setTimeout(r, 50))
  }
  report()
  ask('left')
}

// again goes on after dbman was stopped
export const again = act(async () => {
  await revive()
  if (S.info) await resume()
  else if (S.home && !S.fatal) await reload()
  else location.reload()
})

const menus = {
  back: () => { if (S.offline || S.signedOut || S.fatal) again() },
  open: async () => {
    const to = await choosePlace()
    if (to) S.home ? visit(to) : openWindow('', to)
  },
  home: () => visit('/'),
  close: () => (S.info && S.view === 'tab' && S.tab && !S.over ? closeTab(S.tab) : ask('close')),
  query: () => S.db && openSql(S.db),
  palette: () => S.info && open('palette'),
  settings: () => S.info && go(routes.page('settings')),
}

if (native) {
  addEventListener('dbman', ({ detail }) => (detail === 'leave' ? leave().catch(fail) : act(menus[detail])()))
}

let told = ''
// report tells the app about unsaved changes, for the dot in the window's
// close button and the question before it closes
export function report() {
  const now = `unsaved ${S.info ? all() : 0} ${S.info?.project || ''}`
  if (native && now !== told) ask(told = now)
}
