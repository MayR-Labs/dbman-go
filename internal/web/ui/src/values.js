// Database values as the API sends them. NULL, booleans, plain text and safe
// integers are themselves; anything JavaScript can't hold exactly is
// {t: kind, v: text}, so nothing is ever rounded on its way through here.

export const isObj = (v) => v !== null && typeof v === 'object'
export const isNumber = (c) => c.class === 'int' || c.class === 'num'
export const isLong = (v) => isObj(v) && !!v.h // only its start was sent

// show is a value as text for reading
export function show(v) {
  if (v === null || v === undefined) return 'NULL'
  if (!isObj(v)) return String(v)
  if (v.t === 'blob') return v.n ? '0x' + v.v.slice(0, 32) + (v.n > 16 ? '…' : '') + ` (${v.n.toLocaleString()} B)` : '0x (empty)'
  if (v.t === 'textx') return v.s
  return v.h ? v.v + '…' : v.v
}

// text is a value as someone would type it
export function text(v) {
  if (v === null || v === undefined) return ''
  if (!isObj(v)) return String(v)
  if (v.t === 'blob') return '0x' + v.v
  if (v.t === 'textx') return v.s
  return v.v
}

// Text that isn't valid UTF-8 can't be edited as text without damaging it
export const editable = (v) => !(isObj(v) && (v.t === 'textx' || (v.t === 'blob' && v.n > 4096)))

// typed is what to send for text that was typed over a value: the old value
// itself when nothing changed
export function typed(s, was) {
  if (was === null || was === undefined) return s === '' ? was ?? null : s
  return !isLong(was) && s === text(was) ? was : s
}

export const oneLine = (s) => (s.length > 300 ? s.slice(0, 300) + '…' : s).replace(/\r?\n/g, '↵')

// ---------- private columns ----------

const sensitive = /(^|_)(e?mails?|phones?|mobile|msisdn|tel|whatsapp|address|street|password|passwd|pwd|pass|secret|token|api_?key|otp|pin|bvn|nin|ssn|passport|dob|birth(day|date)?|date_of_birth|iban|card|pan|cvv|account_(number|no|num)|salary|first_?name|last_?name|full_?name|surname|ip|ip_address)(_|$)/
const snake = (s) => s.replace(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase()

// looksPrivate guesses from a column's name
export const looksPrivate = (name) => sensitive.test(snake(name))
