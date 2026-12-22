// The SQL editor (CodeMirror 6): colours, completion from the open database's
// tables, and the keys that run it
import { useEffect, useRef } from 'preact/hooks'
import { EditorState, Compartment, Prec } from '@codemirror/state'
import { EditorView, keymap, lineNumbers, highlightActiveLine, drawSelection, placeholder } from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { syntaxHighlighting, HighlightStyle, bracketMatching, indentOnInput } from '@codemirror/language'
import { sql, SQLite, PostgreSQL, MySQL } from '@codemirror/lang-sql'
import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap } from '@codemirror/autocomplete'
import { tags as t } from '@lezer/highlight'
import { html } from './lib.js'

const highlight = HighlightStyle.define([
  { tag: [t.keyword, t.operatorKeyword], color: 'var(--ink)', fontWeight: '600' },
  { tag: [t.string, t.special(t.string)], color: 'var(--ok)' },
  { tag: [t.number, t.bool, t.null], color: 'var(--warn)' },
  { tag: [t.comment, t.lineComment, t.blockComment], color: 'var(--muted)', fontStyle: 'italic' },
  { tag: t.typeName, color: 'var(--ink)' },
])

const theme = EditorView.theme({
  '&': { height: '100%', fontSize: '14px', backgroundColor: 'var(--panel)', color: 'var(--text)' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': { fontFamily: 'var(--mono)', lineHeight: '1.7' },
  '.cm-content': { padding: '12px 0', caretColor: 'var(--text)' },
  '.cm-line': { padding: '0 20px 0 10px' },
  '.cm-gutters': { backgroundColor: 'var(--panel)', color: 'var(--faint)', border: 'none', paddingLeft: '10px' },
  '.cm-activeLine': { backgroundColor: 'color-mix(in srgb, var(--soft) 45%, transparent)' },
  '.cm-cursor': { borderLeftColor: 'var(--ac)', borderLeftWidth: '2px' },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground': { backgroundColor: 'color-mix(in srgb, var(--ac) 28%, transparent)' },
  '&.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--soft)', outline: '1px solid var(--acl)' },
  '.cm-tooltip': { background: 'var(--panel)', color: 'var(--text)', border: '1px solid var(--line2)', borderRadius: '8px', overflow: 'hidden', boxShadow: '0 10px 30px #0003' },
  '.cm-tooltip-autocomplete > ul': { fontFamily: 'var(--mono)', fontSize: '13px', maxHeight: '240px' },
  '.cm-tooltip-autocomplete > ul > li': { padding: '3px 10px !important' },
  '.cm-tooltip-autocomplete > ul > li[aria-selected]': { background: 'var(--soft)', color: 'var(--text)' },
  '.cm-completionDetail': { color: 'var(--muted)', fontStyle: 'normal', marginLeft: '10px' },
  '.cm-placeholder': { color: 'var(--faint)' },
})

const dialects = { sqlite: SQLite, pgsql: PostgreSQL, mysql: MySQL }

function language(type, schema) {
  const tables = {}
  for (const x of schema?.tables || []) {
    const columns = x.columns.map((c) => ({ label: c.name, type: 'property', detail: c.type.toLowerCase() }))
    tables[type === 'pgsql' ? x.name : x.name.replaceAll('.', '\\.')] = { self: { label: x.name, type: 'type', detail: x.kind }, children: columns }
  }
  return sql({ dialect: dialects[type] || SQLite, schema: tables, upperCaseKeywords: true })
}

// Editor shows t.sql. api gives the caller the text to run: what is selected,
// or everything.
export function Editor({ t, type, schema, onChange, onRun, onSave, api }) {
  const host = useRef(null), view = useRef(null), lang = useRef(new Compartment()), on = useRef({})
  on.current = { onChange, onRun, onSave }
  useEffect(() => {
    const nonce = document.querySelector('meta[name=csp-nonce]')?.content || ''
    const v = new EditorView({
      parent: host.current,
      state: EditorState.create({
        doc: t.sql,
        extensions: [
          EditorView.cspNonce.of(nonce),
          Prec.highest(keymap.of([
            { key: 'Mod-Enter', run: () => { on.current.onRun(); return true } },
            { key: 'Mod-s', run: () => { on.current.onSave(); return true } },
          ])),
          lineNumbers(), history(), drawSelection(), indentOnInput(), bracketMatching(), closeBrackets(), highlightActiveLine(), syntaxHighlighting(highlight),
          autocompletion({ icons: false }),
          keymap.of([...closeBracketsKeymap, ...defaultKeymap, ...historyKeymap, ...completionKeymap, indentWithTab]),
          theme, EditorView.lineWrapping, EditorView.contentAttributes.of({ 'aria-label': 'SQL', spellcheck: 'false' }),
          placeholder('SELECT …'),
          lang.current.of(language(type, schema)),
          EditorView.updateListener.of((u) => { if (u.docChanged) on.current.onChange(u.state.doc.toString()) }),
        ],
      }),
    })
    view.current = v
    api.current = {
      text: () => { const s = v.state.selection.main; return s.empty ? v.state.doc.toString() : v.state.sliceDoc(s.from, s.to) },
      partly: () => !v.state.selection.main.empty,
      focus: () => v.focus(),
    }
    v.focus()
    return () => v.destroy()
  }, [t.id])
  useEffect(() => { view.current?.dispatch({ effects: lang.current.reconfigure(language(type, schema)) }) }, [type, schema])
  useEffect(() => {
    const v = view.current
    if (v && t.sql !== v.state.doc.toString()) v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: t.sql } })
  }, [t.sql])
  return html`<div class="edit" ref=${host}></div>`
}
