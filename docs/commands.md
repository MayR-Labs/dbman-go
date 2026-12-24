# Command reference

Global flags:

| Flag | |
| :-- | :-- |
| `-c`, `--config <file>` | The config to use. Default: `dbman.yaml`, `dbman.yml` or `dbman.json` in the current folder. |
| `--non-interactive` | Never prompt. On automatically when `CI=true`. Without a terminal dbman doesn't prompt either. |

Results go to stdout and everything else to stderr, so `dbman query … --format csv > file.csv` holds only the rows. Commands end with exit code 1 when something fails.

**Which database?** Commands that work on one take `-d`, `--db`: a name from the config, a SQLite file, or a database URL. When the config has only one database you can leave it out; with several, dbman asks.

**Commands that write** (`query --write`, `import`, `seed`, `undo`) show what they will do and ask first. `-y`, `--yes` skips the question, and so does running without a terminal, as in a script. A production database also needs its name: type it when asked, or pass `--unlock <name>`.

## Open the web UI

### `dbman`, `dbman run [name...]`

Opens the web UI with the databases in the config, or only the named ones. In your home folder, `dbman` shows the projects you opened before.

dbman runs in the background, once, for all your projects: running it in another folder opens that project beside the others. It goes on when you close the terminal, until `dbman stop`. Each project sees the variables of the terminal it was opened from. One that is opened from the home screen or the Mac app sees those of a new terminal.

```bash
dbman
dbman run shop analytics
dbman run --port 5000 --no-open
```

| Flag | Default | |
| :-- | :-- | :-- |
| `-p`, `--port` | the config's, or `4050` | Tried first when dbman starts. When it is busy, the next free port is used. To move one that is running, run `dbman stop` first. |
| `--no-open` | off | Print a link that works once, without opening the app or the browser |
| `--browser` | off | Open the browser, even if you have the Mac app |

### `dbman sqlite <path...>`

Opens one or more SQLite files, with or without a config. It offers to create a file that doesn't exist.

| Flag | |
| :-- | :-- |
| `--create` | Create missing files without asking |
| `--read-only` | Never change anything |
| `-p`, `--port`, `--no-open`, `--browser` | As above |

### `dbman pgsql [url]`, `dbman mysql [url]`

Opens a PostgreSQL, MySQL or MariaDB database. In single quotes, the address may hold variables, which keeps the password out of your shell's history: `dbman pgsql 'postgres://me:${DB_PASSWORD}@localhost/app'`. Without an address, `DATABASE_URL` is used. The flags are those of `sqlite`, apart from `--create`.

### `dbman status`

Shows whether dbman is running, its address, the open projects and where its log is. `--json` prints JSON.

### `dbman stop`

Ends the dbman in the background and closes its databases. `kill`, `close`, `quit` and `end` do the same. Unsaved edits stay on their page: run `dbman` again and the page goes on.

### `dbman app`

Makes dbman an app on this Mac, in the Applications folder of your home folder, and opens it. The app starts dbman by itself. It updates itself when you open it after an update of dbman. macOS may then ask again whether it may use folders such as Documents.

| Flag | |
| :-- | :-- |
| `--remove` | Delete the app. Your projects, databases and history stay. |
| `--no-open` | Make the app without opening it |

Without the app, dbman asks if you want it, until you answer *yes* or *never*. It doesn't ask in scripts, in CI, over SSH or when `DBMAN_HOME` is set.

## Set up a project

### `dbman init`

Writes a commented `dbman.yaml`. It first looks through the project for SQLite files and for database settings in `.env` files (`DATABASE_URL` and similar, Prisma's `file:` paths, Laravel's `DB_*`), and offers to add what it finds. The config refers to the variables, so no password is copied into it.

| Flag | Default | |
| :-- | :-- | :-- |
| `--json` | off | Write `dbman.json` |
| `--no-scan` | off | Don't look for databases |
| `--port` | `4050` | Port for the web UI |
| `-y`, `--yes` | off | Add everything found, without asking |

### `dbman add [name]`

Adds a database to the config and keeps the file's comments. Without flags it asks.

```bash
dbman add shop --path ./data/shop.sqlite
dbman add live --url '${DATABASE_URL}' --type pgsql --production
dbman add reports --type mysql --host db.local --database reports --user me --password '${REPORTS_PASSWORD}'
```

| Flag | |
| :-- | :-- |
| `--type` | `sqlite`, `pgsql` or `mysql`. Worked out from `--path` or the start of `--url` when it can be. |
| `--path` | A SQLite file, from the config's folder |
| `--url`, or `--host`, `--port`, `--database`, `--user`, `--password` | Where the server is |
| `--production`, `--read-only` | See the [config reference](config.md#connections) |
| `--private <column>` | A column to hide while you share your screen. Repeat it for more. |
| `--plain-password` | Write the password into the config. Without this, a plain password is refused, or moved to `.env` when you type it. |

### `dbman list`

Lists the databases in the config, how many tables and how much data each holds, and whether it connects. `--json` prints JSON; `--check` ends with exit code 1 when one doesn't connect.

## Work with data

### `dbman query "SELECT …"`

Runs SQL and prints the result. Use `-` to read the SQL from standard input.

```bash
dbman query "SELECT city, COUNT(*) FROM customers GROUP BY city"
dbman query --db shop --file report.sql --format csv > report.csv
dbman query --write "UPDATE orders SET status = 'paid' WHERE id = 7"
```

Only SQL that reads is allowed, and the database is opened so that it can't be changed. With `--write` anything runs, in one transaction.

| Flag | Default | |
| :-- | :-- | :-- |
| `-f`, `--format` | `table` | `table`, `csv` or `json` |
| `--limit` | `200` | Most rows to show in a table. CSV and JSON always give every row. |
| `--file` | | Read the SQL from a file |
| `--write` | off | Allow SQL that changes the database |

### `dbman export <table>`

Writes every row as CSV, JSON or SQL `INSERT` statements, to stdout or to a file.

| Flag | Default | |
| :-- | :-- | :-- |
| `-f`, `--format` | the file's extension, or `csv` | `csv`, `json` or `sql`. The SQL is for the same kind of database. |
| `-o`, `--out` | stdout | Write to this file |
| `--force` | off | Replace the file if it exists |

To export part of a table, use `dbman query` with `--format csv` or `json`.

### `dbman import <file>`

Adds the rows of a CSV file with a header, a JSON list of objects, or a file with one JSON object per line. It shows the first rows, then adds every row or none. Use `-` for standard input.

```bash
dbman import customers.csv
dbman import people.json --table customers --map "full name=name" --map notes=
```

| Flag | Default | |
| :-- | :-- | :-- |
| `-t`, `--table` | the file's name | The table to add to |
| `--create` | off | Make the table, with column types worked out from the data |
| `--map from=to` | | Put a column somewhere else. `from=` leaves it out. Repeat it for more. |
| `-f`, `--format` | from the file | `csv` or `json` |
| `--dry-run` | off | Show what would be added and stop |

### `dbman seed [table...]`

Fills the named tables, or every table, with made-up rows that suit each column's name and type. Links point to rows that exist, and unique columns stay unique.

Names, cities, phone numbers and banks are a mix of Nigerian ones and others; `--locale ng` or `--locale world` gives one kind. Email addresses use `example.com`, and phone and account numbers are made so that they can't belong to anyone.

| Flag | Default | |
| :-- | :-- | :-- |
| `-n`, `--rows` | `20` | Rows for each table |
| `--locale` | `mixed` | `mixed`, `ng` or `world` |
| `--seed` | a new one | A number that gives the same data each time |
| `--dry-run` | off | Show what would be added and stop |

## Go back

### `dbman history`

Lists the changes and snapshots dbman kept, newest first. `-n` sets how many (`0` for all), and `--json` prints JSON. `dbman history delete <number...>` deletes entries and the copies they hold.

### `dbman undo [number]`

Undoes the last change made with dbman, whether on the command line or in the browser. Run it again to undo the one before. With a number from `dbman history`, it goes back to how the database was before that change, or when that snapshot was taken. Undoing can itself be reversed; dbman prints the number that does it.

| Flag | |
| :-- | :-- |
| `--force` | Go back even if that removes what other programs wrote since |

What can be undone depends on the database and the change: see [Undo and snapshots](safety.md).

### `dbman snapshot`

Copies a SQLite database now and keeps the copy until you delete it. `-m`, `--note` names it.

## Compare and generate

### `dbman diff <a> <b>`

Says what is different in `b`, as seen from `a`: tables, columns, indexes, links and rows. Each side is a name from the config, a SQLite file, a database URL, or `name@number`: a SQLite database as it was at that entry of its history.

```bash
dbman diff shop@12 shop          # what changed since entry 12
dbman diff staging production --schema
```

| Flag | Default | |
| :-- | :-- | :-- |
| `--schema` | off | Compare the structure only |
| `-t`, `--table` | every table | Only these tables |
| `-n`, `--number` | `5` | Different rows to show of each kind, for each table |
| `--exit-code` | off | End with exit code 1 when they differ |
| `--json` | off | Print JSON |

Rows are matched by primary key, or as a whole when there is none. Between two kinds of database, such as SQLite and PostgreSQL, types and values are compared by what they mean, and defaults, indexes and links are left out. The rows of a table with more than 500,000 aren't compared, and the output says so.

### `dbman types <ts|dart|go> [table...]`

Writes the tables as TypeScript interfaces, Dart classes with `fromMap` and `toMap`, or Go structs with `db` and `json` tags.

```bash
dbman types ts > src/db.ts
dbman types go --package store --out internal/store/models.go
```

`-o`, `--out` writes to a file, and replaces it only if dbman wrote it before, unless you add `--force`. `--package` names the Go package (default `models`).

## Shell completion

`dbman completion bash`, `zsh`, `fish` or `powershell` prints a completion script; `dbman completion zsh --help` says where to put it.
