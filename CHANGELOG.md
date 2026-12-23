# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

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
