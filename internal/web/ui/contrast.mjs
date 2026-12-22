// Checks the colours in style.css: text needs a contrast of 4.5 with what is
// behind it, and shapes that mean something need 3. Run by `npm run build`.
import { readFileSync } from 'node:fs'

const css = readFileSync(new URL('src/style.css', import.meta.url), 'utf8')
const both = (block) => Object.fromEntries([...block.matchAll(/--([\w]+): light-dark\((#\w+), (#\w+)\)/g)].map((m) => [m[1], [m[2], m[3]]]))
const base = both(css.slice(css.indexOf(':root'), css.indexOf('[data-accent')))
const accents = [...css.matchAll(/\[data-accent=(\w+)\] \{([^}]*)\}/g)].map((m) => [m[1], both(m[2])])
const rgb = (h) => (h.length === 4 ? [...h.slice(1)].map((c) => c + c) : h.slice(1).match(/../g)).map((x) => parseInt(x, 16) / 255).map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
const light = (h) => { const [r, g, b] = rgb(h); return 0.2126 * r + 0.7152 * g + 0.0722 * b }
const ratio = (a, b) => { const [x, y] = [light(a), light(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05) }
const lab = (h) => {
  const [r, g, b] = rgb(h)
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b), m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b), s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s, 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s]
}
const apart = (a, b) => { const p = lab(a), q = lab(b); return 100 * Math.hypot(p[0] - q[0], p[1] - q[1], p[2] - q[2]) }

const text = [['text', 'bg panel raised sunken soft okbg warnbg dangerbg'], ['muted', 'bg panel raised sunken'], ['faint', 'bg panel raised sunken'], ['ink', 'bg panel raised sunken soft'], ['on', 'ac'], ['ok', 'bg panel raised okbg'], ['warn', 'bg panel raised warnbg'], ['danger', 'bg panel raised dangerbg']]
const bad = []
let least = 99
for (const [name, accent] of accents) {
  const c = { ...base, ...accent }
  for (const mode of [0, 1]) {
    const check = (a, b, need) => {
      const r = ratio(c[a][mode], c[b][mode])
      if (need === 4.5) least = Math.min(least, r)
      if (r < need) bad.push(`${name} ${mode ? 'dark' : 'light'}: ${a} on ${b} is ${r.toFixed(2)}, below ${need}`)
    }
    for (const [a, on] of text) for (const b of on.split(' ')) check(a, b, 4.5)
    for (const b of ['bg', 'panel', 'raised', 'sunken']) check('ac', b, 3)
    for (const s of ['ok', 'warn', 'danger']) {
      const d = apart(c.ac[mode], c[s][mode])
      if (d < 12) bad.push(`${name} ${mode ? 'dark' : 'light'}: the accent looks like ${s} (${d.toFixed(1)} apart, at least 12 is needed)`)
    }
  }
}
if (bad.length) {
  console.error([...new Set(bad)].join('\n'))
  process.exit(1)
}
console.log(`contrast: ${accents.length} accents in both modes, text at least ${least.toFixed(2)}`)
