# Config reference

dbman reads `dbman.yaml`, `dbman.yml` or `dbman.json` from the current folder (or the file you name with `--config`). It lists the databases your project uses. Commit it: passwords stay outside, in variables.

You don't need a config to open a database once: `dbman sqlite app.db` or `dbman pgsql '<url>'` works anywhere.

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/schema/dbman.schema.json
version: 1

server:
  port: 4050

snapshots:
  keep: 20

connections:
  - name: shop
    type: sqlite
    path: ./data/shop.sqlite

  - name: staging
    type: pgsql
    url: ${STAGING_URL}
    readOnly: true

  - name: production
    type: mysql
    host: ${DB_HOST:-127.0.0.1}
    database: shop
    user: ${DB_USER}
    password: ${DB_PASSWORD}
    production: true
    private: [customers.email, phone]
```

`dbman init` writes this file with comments, and `dbman add` adds to it without touching your comments or layout. Unknown fields are an error, so a typo doesn't go unnoticed. While dbman runs, it reads the file again when it changes; if the new version has a mistake, the last one that worked stays in use and the UI says what is wrong.

## Top level

| Field | Default | |
| :-- | :-- | :-- |
| `version` | required | `1` |
| `server.port` | `4050` | Tried first when dbman starts from this project. When it is busy, the next free port is used. One dbman serves all projects, so a project that is opened later uses the port it has. |
| `envFiles` | `[.env, .env.local]` | Files that variables come from, relative to the config. Later files win, and one that isn't there is skipped. |
| `connections` | required | The databases, below. The list may be empty. |

## Connections

| Field | For | |
| :-- | :-- | :-- |
| `name` | all | What you call it: letters, digits, spaces, `.`, `_` and `-`, up to 64. Two names can't differ only in capitals. |
| `type` | all | `sqlite`, `pgsql` or `mysql` (MariaDB too) |
| `path` | sqlite | The file, relative to the config |
| `url` | pgsql, mysql | `postgres://user:password@host:5432/name` or `mysql://user:password@host:3306/name` |
| `host`, `port`, `database`, `user`, `password` | pgsql, mysql | Instead of `url`. `host` and `database` are required; the port defaults to 5432 or 3306. |
| `readOnly` | all | `true`: nothing can be changed, in the UI or by a command |
| `production` | all | `true`: locked until you type its name. See [production](safety.md#production). |
| `private` | all | Columns to hide while you share your screen. See [private columns](#private-columns). |

PostgreSQL 11 or later is supported. In MySQL and MariaDB, tables whose engine has no transactions (MyISAM, for example) can be read but not changed.

`readOnly`, `production` and `private` belong to the database, not only to its name here: when you open the same file or server by its path or URL (`dbman sqlite data/live.sqlite`), they still apply.

URL options work as each driver has them: `?sslmode=require` for PostgreSQL, `?tls=true` for MySQL.

## Variables

Any text in a connection may contain `${VAR}`, or `${VAR:-default}` for a value to use when the variable is missing or empty. Write `$$` for a plain dollar sign.

Your shell's variables come first, then the ones in `envFiles`. A missing variable only stops the connection that needs it; the others still open.

`dbman add` notices a password typed as plain text and offers to move it to `.env` and refer to it. dbman never prints a password, and the UI never shows one.

## Snapshots

dbman copies a SQLite database before each change, so you can undo it. The copies are kept in your own config folder, never in the project. See [Undo and snapshots](safety.md).

| Field | Default | |
| :-- | :-- | :-- |
| `snapshots.keep` | `20` | Automatic copies kept for each database. Snapshots you take yourself don't count and stay until you delete them. |
| `snapshots.maxSizeMB` | `256` | A database larger than this isn't copied before each change. Edits to rows can still be undone; structure changes can't, and the review says so. |
| `snapshots.maxTotalMB` | `2048` | Disk space for all copies of all databases together. The oldest automatic ones go first. |
| `snapshots.followBranch` | `false` | When you switch Git branch, copy the data as the old branch left it, and offer the data the new branch had. Nothing changes until you click. SQLite only. |

`0` means the default.

## Migrations

The Snapshots page can turn structure changes you made in dbman into a migration file.

| Field | Default | |
| :-- | :-- | :-- |
| `migrations.dir` | `migrations` | A folder inside the project |
| `migrations.style` | `sql` | `sql`: one plain file. `goose`: one file with `-- +goose Up` and `Down`. `golang-migrate`: an `.up.sql` and a `.down.sql`. `laravel`: a PHP migration that runs the statements. |

## Private columns

*Hide private columns* in the UI replaces values with dots, for when you share your screen. It hides columns whose names look personal (emails, phone numbers, passwords, tokens, account numbers and the like), plus the ones you list in `private`:

- `customers.email`: that column
- `phone`: a column with this name in any table

You can also mark or unmark a column from its menu in the grid. That choice is yours alone and isn't written to the config.

This guards against people looking at your screen. It doesn't restrict what you can do: SQL that renames a column (`SELECT email AS x`) shows its values.

## Files dbman writes

| What | Where | Commit it? |
| :-- | :-- | :-- |
| The config | `dbman.yaml` | yes |
| Saved queries | `.dbman/queries/*.sql` | yes |
| Migration files | `migrations/` | yes |
| Your settings, the history and the copies | your own config folder: `~/Library/Application Support/dbman` on macOS, `~/.config/dbman` on Linux, `%AppData%\dbman` on Windows. `DBMAN_HOME` moves it. | no, it is outside the project |

The JSON Schema is [schema/dbman.schema.json](../schema/dbman.schema.json); new files point to it, so editors complete and check them.
