// dbman as an app on a Mac. Its windows do what a page can't.
import { trade } from './api.js'

const app = window.webkit?.messageHandlers?.dbman

export const native = !!app // false in a browser
export const isMac = /^Mac/.test(navigator.platform) && !navigator.maxTouchPoints

export const ask = (what) => app.postMessage(what)

let going = null
// revive starts dbman again, or finds the one that is running, and gets a new
// key for this page
export const revive = () => (going ||= (async () => {
  const at = new URL(await ask('start'))
  if (at.origin !== location.origin) location.href = at // its port was taken meanwhile
  else await trade(at.hash.replace('#code=', ''))
})().finally(() => { going = null }))
