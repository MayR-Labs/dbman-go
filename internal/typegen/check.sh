#!/usr/bin/env bash
# Generates types for a table of every kind and has each language's own tools
# check them. CI runs it; locally it needs sqlite3, Node and Docker (or dart).
set -euo pipefail
cd "$(dirname "$0")/../.."
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
export DBMAN_HOME="$dir/home" CI=true

sqlite3 "$dir/app.sqlite" <<'SQL'
CREATE TABLE customers (
  id INTEGER PRIMARY KEY, "full name" TEXT NOT NULL, class TEXT, email VARCHAR(80) NOT NULL UNIQUE,
  is_active BOOLEAN NOT NULL DEFAULT 1, balance DECIMAL(12,2), score REAL NOT NULL, photo BLOB,
  settings JSON, born DATE, created_at DATETIME NOT NULL, "2fa" TEXT, "new" INTEGER
);
CREATE TABLE order_items (order_id BIGINT NOT NULL, line INTEGER NOT NULL, quantity INTEGER, PRIMARY KEY (order_id, line));
CREATE TABLE "Weird-Table" ("if" TEXT, "toJson" TEXT);
CREATE VIEW big AS SELECT id, balance FROM customers WHERE balance > 1000;
INSERT INTO customers VALUES (1, 'Ada', NULL, 'ada@example.com', 1, 12.5, 1, x'00ff', '{"a":1}', '1990-01-02', '2026-01-02 03:04:05', NULL, 7);
SQL

go build -o "$dir/dbman" ./cmd/dbman
for lang in ts dart; do "$dir/dbman" types "$lang" -d "$dir/app.sqlite" --out "$dir/types.$lang"; done

echo "== TypeScript"
npx --yes -p typescript@5 tsc --noEmit --strict --target es2022 "$dir/types.ts"

echo "== Dart"
cat > "$dir/main.dart" <<'DART'
import 'dart:io';
import 'dart:typed_data';
import 'types.dart';

// A row as SQLite drivers give it has to come out of the class as it went in
void main() {
  final row = <String, Object?>{
    'id': 1, 'full name': 'Ada', 'class': null, 'email': 'ada@example.com', 'is_active': 1,
    'balance': 12, 'score': 1, 'photo': Uint8List.fromList([0, 255]), 'settings': '{"a":1}',
    'born': '1990-01-02', 'created_at': '2026-01-02 03:04:05', '2fa': null, 'new': 7,
  };
  final again = Customer.fromMap(row).toMap();
  row['created_at'] = '2026-01-02T03:04:05.000';
  for (final key in row.keys) {
    if (again[key] != row[key]) {
      stderr.writeln('$key was ${row[key]} and is now ${again[key]}');
      exit(1);
    }
  }
  if (Customer.fromMap({...row, 'is_active': 0}).isActive) exit(1);
  print('${row.length} columns went through and back');
}
DART
if command -v dart >/dev/null; then
  (cd "$dir" && dart analyze --fatal-warnings . && dart run main.dart)
else
  docker run --rm -v "$dir:/work" -w /work dart:stable sh -c 'dart analyze --fatal-warnings . && dart run main.dart'
fi
