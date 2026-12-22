package db

import (
	"strings"
	"unicode"
)

// token of SQL text. Comments and spaces are skipped by the scanner.
type token struct {
	kind       byte // w: word, q: quoted name, s: string, p: punctuation, n: number, x: /*! or its end
	text       string
	start, end int
}

// scanner reads SQL well enough to find where statements end and what they
// start with, in each database's own quoting rules
type scanner struct {
	s    string
	i    int
	kind string // sqlite, pgsql or mysql
	open bool   // inside /*! */, whose content MySQL runs
}

func isWord(c rune) bool {
	return c == '_' || c == '$' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

// quoted returns the end of a quoted run starting at i
func (z *scanner) quoted(i int, q byte, backslash bool) int {
	for i++; i < len(z.s); i++ {
		switch {
		case backslash && z.s[i] == '\\':
			i++
		case z.s[i] == q:
			if i+1 < len(z.s) && z.s[i+1] == q {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(z.s)
}

func (z *scanner) next() (token, bool) {
	s := z.s
	for z.i < len(s) {
		c := s[z.i]
		rest := s[z.i:]
		start := z.i
		done := func(kind byte, end int) (token, bool) {
			end = min(end, len(s))
			z.i = end
			return token{kind, s[start:end], start, end}, true
		}
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			z.i++
		case strings.HasPrefix(rest, "--") && (z.kind != "mysql" || len(rest) == 2 || rest[2] <= ' '), c == '#' && z.kind == "mysql":
			if n := strings.IndexByte(rest, '\n'); n >= 0 {
				z.i += n + 1
			} else {
				z.i = len(s)
			}
		case strings.HasPrefix(rest, "/*"):
			if z.kind == "mysql" && (strings.HasPrefix(rest, "/*!") || strings.HasPrefix(rest, "/*M!")) {
				// MySQL runs what is inside, so only the opening is one token
				end := z.i + strings.IndexByte(rest, '!') + 1
				for end < len(s) && s[end] >= '0' && s[end] <= '9' {
					end++
				}
				z.open = true
				return done('x', end)
			}
			depth := 0
			for z.i < len(s) {
				if strings.HasPrefix(s[z.i:], "/*") && (depth == 0 || z.kind == "pgsql") {
					depth++
					z.i += 2
				} else if strings.HasPrefix(s[z.i:], "*/") {
					depth--
					z.i += 2
					if depth == 0 {
						break
					}
				} else {
					z.i++
				}
			}
		case z.open && strings.HasPrefix(rest, "*/"):
			z.open = false
			return done('x', z.i+2)
		case c == '\'':
			return done('s', z.quoted(z.i, '\'', z.kind == "mysql"))
		case (c == 'e' || c == 'E') && z.kind == "pgsql" && len(rest) > 1 && rest[1] == '\'':
			return done('s', z.quoted(z.i+1, '\'', true))
		case c == '"':
			if z.kind == "mysql" {
				return done('s', z.quoted(z.i, '"', true))
			}
			return done('q', z.quoted(z.i, '"', false))
		case c == '`' && z.kind != "pgsql":
			return done('q', z.quoted(z.i, '`', false))
		case c == '[' && z.kind == "sqlite":
			if n := strings.IndexByte(rest, ']'); n >= 0 {
				return done('q', z.i+n+1)
			}
			return done('q', len(s))
		case c == '$' && z.kind == "pgsql":
			if n := strings.IndexByte(rest[1:], '$'); n >= 0 && !strings.ContainsFunc(rest[1:n+1], func(r rune) bool { return !isWord(r) || r == '$' }) &&
				(n == 0 || rest[1] < '0' || rest[1] > '9') {
				tag := rest[:n+2]
				if e := strings.Index(rest[len(tag):], tag); e >= 0 {
					return done('s', z.i+len(tag)+e+len(tag))
				}
				return done('s', len(s))
			}
			return done('p', z.i+1)
		default:
			end := z.i
			for _, r := range rest {
				if !isWord(r) {
					break
				}
				end += len(string(r))
			}
			if end == z.i {
				_, n := firstRune(rest)
				return done('p', z.i+n)
			}
			if c >= '0' && c <= '9' {
				return done('n', end)
			}
			return done('w', end)
		}
	}
	return token{}, false
}

func firstRune(s string) (rune, int) {
	for i, r := range s {
		_ = i
		return r, len(string(r))
	}
	return 0, 1
}

// statement is one statement of a script
type statement struct {
	SQL   string
	kind  string
	words []string // its first few words, upper case
}

// split breaks a script into statements, keeping trigger and procedure bodies
// whole
func split(s, kind string) []statement {
	z := &scanner{s: s, kind: kind}
	var out []statement
	var words []string
	start, end, depth := -1, 0, 0
	body := false // inside CREATE TRIGGER, PROCEDURE, FUNCTION or EVENT
	known := false
	flush := func() {
		if start >= 0 {
			out = append(out, statement{SQL: strings.TrimSpace(s[start:end]), kind: kind, words: words})
		}
		start, words, depth, body, known = -1, nil, 0, false, false
	}
	prev := ""
	for {
		t, ok := z.next()
		if !ok {
			break
		}
		if t.kind == 'p' && t.text == ";" && depth == 0 {
			flush()
			prev = ""
			continue
		}
		if start < 0 {
			start = t.start
		}
		end = t.end
		w := ""
		if t.kind == 'w' {
			w = strings.ToUpper(t.text)
			if len(words) < 8 {
				words = append(words, w)
			}
		} else if len(words) < 8 && t.kind == 'p' {
			words = append(words, t.text)
		}
		if w != "" && len(words) > 0 && words[0] == "CREATE" && !known {
			switch w {
			case "TRIGGER", "PROCEDURE", "FUNCTION", "EVENT":
				body, known = kind != "pgsql", true
			case "TABLE", "INDEX", "VIEW", "DATABASE", "SCHEMA", "USER", "ROLE", "SERVER":
				known = true
			}
		}
		if body && w != "" {
			switch {
			case w == "BEGIN", w == "CASE" && prev != "END":
				depth++
			case w == "END" && depth > 0:
				depth--
			case (w == "IF" || w == "LOOP" || w == "WHILE" || w == "REPEAT" || w == "CASE") && prev == "END":
				// "END IF" closes something BEGIN didn't open
				if w != "CASE" {
					depth++
				}
			}
		}
		if kind == "pgsql" && len(words) > 0 && words[0] == "CREATE" && w == "ATOMIC" && prev == "BEGIN" {
			body, depth = true, 1
		}
		prev = w
	}
	flush()
	return out
}

func (st statement) first() string {
	for _, w := range st.words {
		if w != "(" {
			return w
		}
	}
	return ""
}

// reads reports statements that only read. The database enforces it as well:
// this decides which kind of transaction to use.
func (st statement) reads() bool {
	switch st.first() {
	case "SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "HELP":
		return !st.has("INTO") || st.kind == "sqlite"
	case "EXPLAIN":
		return !st.has("ANALYZE") && !st.has("ANALYSE") || !st.writesData()
	case "WITH":
		return !st.writesData()
	case "PRAGMA":
		return !strings.Contains(st.SQL, "=") && !pragmaCallWrites(st)
	}
	return false
}

func (st statement) has(word string) bool {
	z := &scanner{s: st.SQL, kind: st.kind}
	for {
		t, ok := z.next()
		if !ok {
			return false
		}
		if t.kind == 'w' && strings.EqualFold(t.text, word) {
			return true
		}
	}
}

func (st statement) writesData() bool {
	for _, w := range []string{"INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE"} {
		if st.has(w) {
			return true
		}
	}
	return false
}

// pragmaCallWrites reports PRAGMA name(value) for pragmas that take a setting
// rather than a table
func pragmaCallWrites(st statement) bool {
	if len(st.words) < 3 || st.words[2] != "(" {
		return false
	}
	switch strings.ToLower(st.words[1]) {
	case "table_info", "table_xinfo", "table_list", "index_list", "index_info", "index_xinfo", "foreign_key_list", "foreign_key_check",
		"integrity_check", "quick_check":
		return false
	}
	return true
}

// changesStructure reports CREATE, ALTER, DROP and the like
func (st statement) changesStructure() bool {
	switch st.first() {
	case "CREATE", "ALTER", "DROP", "RENAME", "COMMENT":
		return true
	}
	return false
}

// commitsAtOnce reports statements MySQL commits by itself, with everything
// before them
func (st statement) commitsAtOnce() bool {
	if st.kind != "mysql" {
		return false
	}
	switch st.first() {
	case "TRUNCATE", "GRANT", "REVOKE", "ANALYZE", "OPTIMIZE", "REPAIR", "FLUSH", "RESET", "LOCK", "UNLOCK", "SET", "LOAD":
		return true
	}
	return st.changesStructure()
}

// refused explains statements dbman doesn't run, or returns ""
func (st statement) refused() string {
	kind := st.kind
	switch st.first() {
	case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE", "ABORT":
		return "dbman runs everything in one transaction itself: leave out " + st.first()
	case "ATTACH", "DETACH":
		if kind == "sqlite" {
			return "open the other file as its own database instead of using " + st.first()
		}
	case "COPY":
		if kind == "pgsql" {
			return "COPY needs psql; use Import or Export here"
		}
	case "USE":
		if kind == "mysql" {
			return "dbman stays on one database: add the other one on the Databases page"
		}
	case "DELIMITER":
		return "DELIMITER belongs to the mysql client; leave it out"
	case "PRAGMA":
		if kind == "sqlite" && len(st.words) > 1 {
			switch strings.ToLower(st.words[1]) {
			case "query_only", "locking_mode", "writable_schema", "foreign_keys", "journal_mode":
				if !st.reads() {
					return "PRAGMA " + strings.ToLower(st.words[1]) + " can't be changed from here"
				}
			}
		}
	}
	return ""
}

// isRawDefault reports default values that are SQL already: numbers, quoted
// text, functions and keywords. Anything else is text to quote.
func isRawDefault(s string) bool {
	s = strings.TrimSpace(s)
	if number.MatchString(s) || strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) > 1 || strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		return true
	}
	switch strings.ToUpper(s) {
	case "NULL", "TRUE", "FALSE", "CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME":
		return true
	}
	name, rest, ok := strings.Cut(s, "(")
	return ok && strings.HasSuffix(rest, ")") && name != "" && !strings.ContainsFunc(name, func(r rune) bool { return !isWord(r) && r != '.' })
}
