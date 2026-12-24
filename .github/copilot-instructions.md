# Instructions for AI assistants working on dbman

## Project overview

dbman is a Go CLI with a web UI for the databases a project uses: SQLite,
PostgreSQL, MySQL and MariaDB. `dbman.yaml` lists them and is committed.
`dbman` serves the UI on this computer, from one process in the background for
all projects; the other commands do the same work in
the terminal. Its promise is safety: people see the exact SQL before it runs,
it runs completely or not at all, and undo is offered only where it works. See
README.md and docs/.

## Architecture

```
dbman-go/
├── cmd/                 # Cobra commands only: parse flags, prompt, call internal/, print
│   ├── root.go          # root command, --non-interactive, CI → non-interactive
│   ├── run.go           # open a project in the UI (also sqlite, pgsql and mysql)
│   ├── daemon.go        # status, stop, and the hidden commands of the background process
│   ├── app.go           # the Mac app: making it, asking about it, what its windows need
│   ├── target.go        # which database, the production lock, confirmations
│   ├── prompt.go        # numbered-list prompts on stderr
│   ├── output.go        # emoji + color helpers (stderr)
│   └── table.go         # result tables and JSON (stdout)
├── internal/
│   ├── config/          # dbman.yaml: types, checks, variables, .env, edits that keep comments
│   ├── scan/            # finds SQLite files and .env database settings, for init
│   ├── db/              # everything done to a database (see below)
│   ├── state/           # settings, history, copies: SQLite in the user's config folder
│   ├── workspace/       # the databases of one project: opening, production locks, Git branches
│   ├── daemon/          # the one process in the background: starting, finding, stopping it
│   ├── shell/           # the variables of a terminal
│   ├── server/          # HTTP: token, Host and Origin checks, CSP, the JSON API
│   │                    # (daemon.go: home screen and dbman itself; project.go: one project)
│   ├── app/             # the Mac app: AppKit windows through purego, putting the .app together
│   ├── web/             # the embedded UI (dist/ built from ui/)
│   ├── queries/         # .dbman/queries/*.sql
│   ├── migrate/         # structure changes → migration files
│   ├── seed/            # made-up rows
│   ├── diff/            # compares two databases
│   ├── typegen/         # TypeScript, Dart and Go types
│   ├── git/             # the current branch, whether a file is ignored
│   └── utils/           # atomic writes, reading a password
├── schema/              # dbman.schema.json, for editors
└── main.go
```

`internal/db` has one core and three engines. `engine.go` is the interface an
engine fills: connect, quote, read the schema, write DDL, say what a value is.
`change.go` plans and runs every change; `effects.go` works out what a change
to rows touches (cascades, triggers) and so whether it can be undone;
`history.go` undoes.

## Rules

- **The SQL shown is the SQL that runs.** Statements are built with quoted
  literals, never placeholders. A save builds them again and compares the hash
  with the reviewed plan.
- **Never offer undo that won't work.** When a change can't be fully recorded,
  call `noUndo` with the reason, so the review says so.
- **Values are exact.** Never send a number through a float or a JavaScript
  number: `value.go` writes large integers, decimals, blobs and invalid UTF-8
  as typed JSON objects, and `values.js` reads them.
- Every change is one transaction and checks the old values first. For SQLite,
  take `BEGIN IMMEDIATE`, copy through a second connection, then apply.
- The server enforces production and `readOnly`, not the UI. Keep all of the
  API's checks: loopback listener, token, `Host`, `Origin`.
- Never print, log or return a password. Describe a connection with
  `Display()` or `config.RedactURL`.
- Copies hold real data. They stay in the user's config folder with private
  permissions, never in the project.
- A config field goes in four places: `internal/config/config.go`,
  `schema/dbman.schema.json` (a test compares them), docs/config.md and, if
  people should know about it, the starter in `internal/config/write.go`.
- Prompts go through `cmd/prompt.go` and respect `nonInteractive`. CI must
  never hang on a prompt.
- Status goes to **stderr**; stdout is for results.
- Files are written with `utils.WriteFileAtomic`.
- The background process has no variables of its own. A project gets those of the
  terminal that opened it: read them from `config.Env`, never `os.Getenv`.
- Keep dependencies pure Go (no cgo).
- Tests never touch a real database or the user's config folder: use
  `t.TempDir()` and `DBMAN_HOME`.

## Web UI

The UI (Preact + htm, built with Vite) lives in `internal/web/ui/` and is built
into `internal/web/dist/`, which is committed so `go build` needs no Node.
After changing it run `go generate ./internal/web` and commit `dist/`; CI fails
when they don't match. The build also runs `contrast.mjs`, which fails when a
colour is hard to read or an accent looks like a status colour.

`ui/src` modules: `api.js` (token, fetch), `state.js` (the one state object `S`,
`draw()`, unsaved edits, tabs), `values.js` (typed values), `lib.js` (htm,
icons, logo), `ui.js` (buttons, dialogs, fields), `shell.js` (sidebar, tabs,
banners, palette), `rows.js` (the grid), `dialogs.js` (review, cell, bulk edit,
export…), `import.js`, `structure.js`, `sql.js` with `editor.js` (CodeMirror)
and `chart.js`, `diagram.js`, `history.js` (snapshots, migrations),
`databases.js`, `settings.js`, `home.js` (projects), `native.js` and `menus.js`
(what the Mac app does for a page, and its menus) and `main.js` (routing, keys).
A project's page is at `/p/<id>/`: `api()` asks its own API, `top()` dbman's. The CSP forbids inline styles in HTML strings; set
`style` through Preact.

## Coding standards

- `gofmt`, `go vet`, idiomatic Go; wrap errors with `fmt.Errorf("context: %w", err)`.
- Tests: `go test -race ./...`. Server tests need `DBMAN_TEST_POSTGRES`,
  `DBMAN_TEST_MYSQL` or `DBMAN_TEST_MARIADB`: the URL of an **empty** database
  made for the test. They refuse one that has tables. Run them with `-p 1`.
- Update README.md, docs/ and CHANGELOG.md with user-visible changes.
