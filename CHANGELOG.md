# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.2.0] - 2026-12-24

### Added

- **dbman as an app on a Mac**, with its own windows and icon. `dbman app` makes it, and other commands ask if you want it. The app starts dbman by itself, so there is no address to remember, and `dbman` opens projects there, each in a window of its own. It updates itself after dbman is updated. `dbman --browser` still opens the browser.
- **A home screen** with the projects you opened before, and a way to open another folder or SQLite file. The name at the top left switches between projects.
- `dbman status` and `dbman stop`.

### Changed

- **One dbman serves all your projects, in the background.** `dbman` no longer holds the terminal: it opens the project and returns, and goes on until `dbman stop`. Running it in a second project opens that beside the first, instead of starting another dbman on another port. Each project still sees the variables of the terminal it was opened from.
- The printed link works once, for 10 minutes. `--no-open` prints a new one each time.
- Unsaved edits survive a stop: the page goes on when dbman runs again.
- A new logo: the tile itself is the database.

## [0.1.0] - 2026-12-23

The first release.

### Added

- **A web UI for SQLite, PostgreSQL, MySQL and MariaDB**, served on this computer only. Several databases open side by side as tabs, or in their own windows.
- **Rows**: a grid with keyboard editing, search, filters, sorting and paging, a drawer with every field of a row, links to and from other tables, edits to many rows at once, and CSV, JSON and SQL export.
- **Review and save**: edits wait until you have seen the exact SQL, then run in one transaction. A row that someone else changed is never overwritten. Auto-sync, off by default, saves each edit at once instead.
- **Undo**: any change to a SQLite database of up to 256 MB (or the size you set), and changes to rows on a server. dbman says before you save when undo won't work.
- **Structure**: create, rename, empty and drop tables; add, rename and drop columns; indexes and foreign keys; and structure changes written as a migration file for plain SQL, goose, golang-migrate or Laravel.
- **SQL editor** with completion, history, Explain, charts, and queries saved in the repo.
- A diagram of the tables, a page of snapshots, a command palette (`Cmd/Ctrl+K`), import with a preview, six accent colours, and light and dark modes.
- **A guard for production**: a red bar, no changes until its name is typed, and no auto-sync.
- **Hide private columns**, such as emails and phone numbers, while you share your screen.
- **`dbman.yaml`**, a config to commit: `dbman init` finds the databases a project already uses, and passwords stay in variables.
- Snapshots that follow the Git branch, if you turn them on.
- Commands for the terminal and scripts: `init`, `add`, `list`, `run`, `sqlite`, `pgsql`, `mysql`, `query`, `export`, `import`, `seed`, `snapshot`, `history`, `undo`, `diff` and `types`.
