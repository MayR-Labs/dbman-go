# Undo and snapshots

dbman's rule: you see the exact SQL before it runs, it runs completely or not at all, and undo is offered only where it works.

## What happens when you save

1. Your edits wait in the browser. **Review and save** shows the SQL they come to.
2. When you save, dbman builds the SQL again and compares it with what you reviewed. If anything is different, nothing runs.
3. Each row is checked first. If another person or program changed a value you are editing, or the row is gone, nothing is saved and you are told what changed.
4. What undo needs is recorded: a copy of a SQLite database, or the rows' old values on a server.
5. The SQL runs in one transaction.

With **auto-sync** on, each edit goes through steps 2 to 5 at once, without a review. It is off by default, it is your own setting rather than the project's, and it never applies to production.

## What can be undone

| Change | SQLite | PostgreSQL | MySQL, MariaDB |
| :-- | :-- | :-- | :-- |
| Adding, editing and deleting rows, imports, `dbman seed` | yes | yes | yes |
| Structure (tables, columns, indexes, links) | yes | no | no |
| SQL you type yourself | yes | no | no |

**SQLite.** dbman copies the whole database before each change. Undo puts the copy back, so everything returns, whatever the change was. For a database larger than `snapshots.maxSizeMB` it works like a server instead: edits to rows can be undone, and structure changes and typed SQL can't.

**PostgreSQL and MySQL.** dbman records the old values of the rows it changes, including rows that a foreign key's cascade changes or deletes, in the same transaction. Undo writes those values back, and refuses if a row has changed since. A structure change on a server can lose data that nothing recorded, so there is no undo for it. MySQL also commits each structure change at once, so a script that fails halfway keeps what already ran. dbman warns about that too.

A few changes to rows on a server can't be undone either: more than 5,000 rows at once, linked rows in a table without a primary key, rows that point to each other in a circle, rows that one delete reaches through two links that share a column, linked rows that spell the key in another way (`abc` for `ABC`, where the database takes them for equal), or a trigger that moves or removes the rows. Triggers can also change other tables, and undo doesn't reach those. Whenever undo won't work, or won't bring everything back, the review says so before you save, with the reason.

MySQL shows a `TIMESTAMP` in the server's time zone. If that zone has summer time, a value from the hour that repeats when the clocks go back can return one hour off. Servers set to UTC don't have this.

Undoing is a change like any other: it is in the history, and it can be reversed.

## Going back when other programs wrote too

Putting a copy of a SQLite database back also removes whatever your app or anyone else wrote after it. dbman notices when that would happen, says so, and copies the current state first, so you can return to it. On the command line, `dbman undo` refuses in this case unless you add `--force`.

When a database file is deleted and made again while dbman has it open, as a "reset the database" script does, dbman opens the new file. It never writes to the old one. Windows doesn't let anything delete a file that is open, so stop dbman there before running such a script.

## Snapshots

**Take a snapshot** (or `dbman snapshot`) copies a SQLite database now, and keeps the copy until you delete it. Compare one with today's data with `dbman diff shop@12 shop`, where 12 is its number in `dbman history`.

Copies hold real data. They are kept in your own config folder, in files only your account can read, and never in the project. The number and total size of automatic copies are capped; the limits are in the [config](config.md#snapshots).

PostgreSQL and MySQL databases can't be copied this way; use `pg_dump` or `mysqldump`.

## Production

Mark a connection with `production: true` and dbman:

- shows a red bar over it
- keeps it read-only until you type its name; the lock returns after 15 minutes
- asks for a review of every change, even with auto-sync on
- needs `--unlock <name>` for commands that write

The program checks this, not the page, so a stale browser tab can't get around it. `readOnly: true` goes further and can't be unlocked at all.

A database whose user can't write is safer still. dbman works with one, and shows the server's own error when it refuses.

## Security

- dbman listens on `127.0.0.1` and `::1` only, so other computers can't reach it.
- The page needs a random token. After `dbman stop`, the next dbman has a new one; it is kept only after a crash or an update, so that open pages go on. Links hold a code that works once, for 10 minutes, after the `#`, which browsers don't send to servers or put in logs. How to reach the running dbman is in a file that only you can read, in your config folder.
- The home screen remembers which folders you opened, never their variables or passwords.
- Requests with another `Host` or `Origin` are refused, which stops other websites and DNS rebinding. A strict content security policy means text from a database can't run as a script.
- Passwords are never printed, shown in the UI, or sent to the page. A connection is described by its host and database name.
- Nothing is sent anywhere: no analytics, no update checks, no fonts or scripts from other sites.
