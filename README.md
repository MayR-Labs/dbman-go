<p align="center"><img src="docs/assets/logo.svg" width="72" height="72" alt="dbman logo"></p>

# dbman

<sub>Made by [MLabs](https://opensource.mlabs.ng) · free and open source</sub>

**dbman** opens your project's databases in the browser: SQLite, PostgreSQL, MySQL and MariaDB. Edit rows and tables like a spreadsheet, see the exact SQL before it runs, and undo it if you were wrong.

```bash
dbman sqlite app.db    # open a file
dbman init             # or list the project's databases in dbman.yaml…
dbman                  # …and open them all
```

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/rows.png" alt="The rows of a table, with two edited cells waiting to be saved" width="860"></p>

<table>
<tr>
<td width="50%" valign="top"><a href="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/review.png"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/review.png" alt="The review dialog: two UPDATE statements, and a note that a snapshot is taken first" width="100%"></a><br><b>See the SQL before it runs</b><br><sub>Edits wait until you have read them as SQL.</sub></td>
<td width="50%" valign="top"><a href="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/snapshots.png"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/snapshots.png" alt="The snapshots page: three changes and a named snapshot, each with a button to go back" width="100%"></a><br><b>Undo it if you were wrong</b><br><sub>Every change is in the list, and you can go back wherever undo works.</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><a href="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/sql.png"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/sql.png" alt="The SQL editor in dark mode, with a query's result as a bar chart" width="100%"></a><br><b>Query it and chart it</b><br><sub>With completion, history and queries saved in your repo.</sub></td>
<td width="50%" valign="top"><a href="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/production.png"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/production.png" alt="A production database under a red bar that says it is read-only until you unlock it" width="100%"></a><br><b>Production stays locked</b><br><sub>Nothing changes until you type its name.</sub></td>
</tr>
</table>

---

## ✨ Why dbman?

- **🔍 You see the SQL first.** Edits wait until you press *Review and save*, which shows the exact statements. They run in one transaction, all or nothing. If you prefer, auto-sync saves each edit at once.
- **↩️ Undo.** dbman copies a SQLite database (up to 256 MB, or the size you set) before every change, so anything can be taken back. On a server it records the rows it changes and can put those back. When undo won't work, it tells you before you save, not after.
- **🤝 It never overwrites someone else's change.** If a value changed since you loaded it, the save stops and shows you.
- **📄 One file for the team.** `dbman.yaml` lists the project's databases and is committed; passwords stay in `.env`. Saved queries live in the repo too.
- **🛑 Production is locked.** Mark a database as production and it stays read-only, under a red bar, until you type its name.
- **🗂️ Several databases at once**, in tabs side by side or in separate windows. Several projects too: one dbman serves them all.
- **🖥️ An app on your Mac**, if you like: its own windows and icon, and no address to remember.
- **⌨️ Made for the keyboard.** Arrow keys, `Enter` to edit, copy and paste, and `Cmd/Ctrl+K` to jump anywhere.
- **🙈 Safe to share your screen.** One switch hides emails, phone numbers and other private columns.
- **📦 One small program.** No Docker, no account, nothing sent anywhere. It runs on macOS, Linux and Windows.

---

## 📋 Table of Contents

- [Quick Start](#-quick-start)
- [Installation](#-installation)
- [As an App on a Mac](#️-as-an-app-on-a-mac)
- [The Web UI](#️-the-web-ui)
- [The Config](#-the-config)
- [Commands](#-commands)
- [Undo and Its Limits](#️-undo-and-its-limits)
- [Security](#-security)
- [Development](#️-development)

---

## 🚀 Quick Start

In a project that has a database:

```bash
dbman init
```

dbman looks for SQLite files and for database settings in `.env` (`DATABASE_URL`, Laravel's `DB_*`), and offers to add them. Then:

```bash
dbman
```

```
✅ dbman v0.2.0: shop-api
   shop           ./data/shop.sqlite
   production     db.example.com/shop  production, locked until you type its name

   Open in your browser:  http://localhost:4050/p/shop-api-24b7bc3146/

   Only this computer can reach it. It runs in the background until `dbman stop`.
```

You can close the terminal. Run `dbman` in another project and it opens beside this one; the name at the top left switches between them. In your home folder, `dbman` lists the projects you opened before.

No project? Open something directly:

```bash
dbman sqlite app.db logs.db
dbman pgsql 'postgres://me:${DB_PASSWORD}@localhost/app'
dbman mysql 'mysql://root@localhost/shop'
```

Nothing to try it on? This makes a database with two linked tables, fills it and opens it:

```bash
touch demo.db
dbman query -d demo.db --write "
  CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT UNIQUE, city TEXT);
  CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers(id),
                       total INTEGER NOT NULL, status TEXT, placed_at DATETIME);"
dbman seed -d demo.db --rows 100
dbman sqlite demo.db
```

---

## 🔧 Installation

### Package managers

| With | Run |
|---|---|
| **Homebrew** (macOS, Linux) | `brew install mayr-labs/tap/dbman` |
| **winget** (Windows) | `winget install MayRLabs.dbman` |
| **Go** 1.26+ | `go install github.com/MayR-Labs/dbman-go/cmd/dbman@latest` |

With **Scoop** (Windows):

```powershell
scoop bucket add mayr-labs https://github.com/MayR-Labs/scoop-bucket
scoop install dbman
```

### Install script (Linux, macOS)

```bash
curl -sSL https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/install.sh | bash
```

The script detects your OS and CPU, downloads the latest release, verifies its SHA-256 checksum and installs it to `/usr/local/bin`. Set `INSTALL_DIR` to install somewhere else:

```bash
curl -sSL https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/install.sh | INSTALL_DIR="$HOME/.local/bin" bash
```

### Download a binary

Every [release](https://github.com/MayR-Labs/dbman-go/releases) has binaries for Linux, macOS and Windows, on x64 and ARM64. Check a download's build provenance with the GitHub CLI:

```bash
gh attestation verify dbman-darwin-arm64 --repo MayR-Labs/dbman-go
```

### Build from source

```bash
git clone https://github.com/MayR-Labs/dbman-go && cd dbman-go
go build -o dbman ./cmd/dbman && sudo mv dbman /usr/local/bin/
```

### Verify the installation

```bash
dbman --version
```

---

## 🖥️ As an App on a Mac

```bash
dbman app
```

This makes dbman an app, in the Applications folder of your home folder, and opens it. From then on, open it from Spotlight, Launchpad or the Dock. It starts dbman by itself and shows your projects, each in a window of its own. `dbman` in a project's folder opens that project there instead of in the browser; `dbman --browser` still uses the browser. Without the app, dbman asks if you want it.

The app is put together on your Mac from the program you installed, so there is nothing more to download. After you update dbman, the app updates itself the next time you open it. Closing its windows leaves dbman running; **Stop dbman and Quit** in the menu ends both. `dbman app --remove` takes the app away and keeps your projects, databases and history.

---

## 🖥️ The Web UI

**Rows.** Search, filter, sort and page through a table. Double-click a cell or press `Enter` to edit, `Delete` for NULL, `Space` to select rows and change them together. Links to other tables work in both directions. Every row opens in a drawer with room for long text, JSON and images, and the rows that link to it.

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/details.png" alt="A customer open in the row drawer, with every field and a link to their eleven orders" width="860"></p>

**Review and save** shows the exact SQL your edits come to, and whether undo will work, before anything runs.

**Structure.** Create, rename, empty and drop tables; add, rename and drop columns; manage indexes and foreign keys. Then turn the changes into a migration file for plain SQL, goose, golang-migrate or Laravel. Changing an existing column's type isn't supported yet.

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/structure.png" alt="The structure of the orders table: its columns with their rules, its link to customers and its index" width="860"></p>

**SQL editor.** Completion for your tables and columns, history, Explain, and charts of the result. Saved queries are `.sql` files in `.dbman/queries`, so they are shared and reviewed like code. SQL that changes data is shown for review first.

**Snapshots.** Every change and every copy, newest first, with the SQL that ran. Undo the last one, or go back to any of them.

**Diagram** draws the tables and their links. **Import** adds a CSV or JSON file, with a preview and column matching. Drop a SQLite file anywhere on the page to open it.

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/diagram.png" alt="A diagram of seven tables and the links between them" width="860"></p>

**Jump anywhere.** `Cmd/Ctrl+K` finds tables, databases and actions as you type.

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/palette.png" alt="The command palette, with the tables that match the letters or" width="860"></p>

**Your way.** Pick from six accent colours, and light, dark or your system's mode. It works on a narrow window too.

<p align="center"><img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/settings.png" alt="The settings in dark mode, with six accent colours to pick from" width="600">&nbsp;&nbsp;<img src="https://raw.githubusercontent.com/MayR-Labs/dbman-go/main/docs/assets/screenshots/mobile.png" alt="The rows of a table in a narrow window" width="188"></p>

---

## 📄 The Config

```yaml
# dbman.yaml (commit it)
version: 1
connections:
  - name: shop
    type: sqlite
    path: ./data/shop.sqlite

  - name: production
    type: pgsql                  # or mysql, for MariaDB too
    url: ${DATABASE_URL}         # from your shell or .env
    production: true             # locked until you type its name
    private: [customers.email]   # hidden while you share your screen
```

`dbman init` writes it, and `dbman add` adds to it while keeping your comments. Every field is in [docs/config.md](docs/config.md).

---

## 📖 Commands

| Command | What it does |
| :-- | :-- |
| `dbman`, `dbman run [name…]` | Open the web UI with the project's databases |
| `dbman status`, `dbman stop` | See whether dbman is running, and end it |
| `dbman app` | Make dbman an app on this Mac |
| `dbman sqlite <path…>` | Open one or more SQLite files |
| `dbman pgsql [url]`, `dbman mysql [url]` | Open a server's database |
| `dbman init` | Write `dbman.yaml`, with the databases the project already uses |
| `dbman add` | Add a database to it |
| `dbman list` | List them, and whether each one connects |
| `dbman query "SELECT …"` | Run SQL and print a table, CSV or JSON |
| `dbman export <table>` | Write a table as CSV, JSON or SQL |
| `dbman import <file>` | Add the rows of a CSV or JSON file |
| `dbman seed [table…]` | Fill tables with made-up data that looks real and respects links |
| `dbman snapshot` | Copy a SQLite database, to go back to later |
| `dbman history`, `dbman undo` | See what changed, and take it back |
| `dbman diff <a> <b>` | Compare two databases or snapshots: structure and rows |
| `dbman types <ts\|dart\|go>` | Write the tables as TypeScript, Dart or Go types |

Full reference: [docs/commands.md](docs/commands.md).

---

## ↩️ Undo and Its Limits

| Change | SQLite | PostgreSQL, MySQL, MariaDB |
| :-- | :-- | :-- |
| Rows: edits, imports, `dbman seed` | ✅ | ✅ |
| Structure: tables, columns, indexes, links | ✅ | ❌ |
| SQL you type yourself | ✅ | ❌ |

- Going back on SQLite restores the whole file, including what your app wrote since. dbman warns you when that applies, and copies the current state first.
- A SQLite database over 256 MB isn't copied for each change, so it has a server's limits. You can raise that in the config.
- Copies hold real data. They stay in your own config folder, readable only by you, and never in the project.

The details are in [docs/safety.md](docs/safety.md).

---

## 🔐 Security

- dbman only listens on this computer, and its pages need a random token. After `dbman stop`, the next one is new. Requests from other websites or host names are refused.
- Passwords are never printed or shown, and `dbman add` keeps them out of the config.
- Production databases are locked by the program, not by the page.
- Nothing leaves your computer: no analytics, no update checks, no outside fonts or scripts.

More in [docs/safety.md](docs/safety.md#security).

---

## 🛠️ Development

```bash
go build ./...
go test -race ./...
gofmt -l . && go vet ./...
```

The UI's source is in `internal/web/ui` (Preact + htm, built with Vite). After changing it, rebuild the embedded files and commit them:

```bash
go generate ./internal/web
```

The tests for servers run when you name an empty database made for them:

```bash
DBMAN_TEST_POSTGRES='postgres://…' go test -p 1 -run TestLiveDatabases ./internal/db ./cmd
```

See [.github/copilot-instructions.md](.github/copilot-instructions.md) for the architecture and rules.

---

Made by [MLabs](https://opensource.mlabs.ng), the open-source side of [MLabs Technologies](https://mlabs.ng). MIT licensed.
