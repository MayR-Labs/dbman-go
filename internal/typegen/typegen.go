// Package typegen writes a database's tables as types for TypeScript, Dart or Go
package typegen

import (
	"fmt"
	"go/format"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/MayR-Labs/dbman-go/internal/db"
)

// Languages that types can be written in
var Languages = []string{"ts", "dart", "go"}

// Language accepts the names people use for one of Languages
func Language(s string) (string, bool) {
	switch strings.ToLower(s) {
	case "ts", "typescript":
		return "ts", true
	case "dart", "flutter":
		return "dart", true
	case "go", "golang":
		return "go", true
	}
	return "", false
}

// Options for Generate
type Options struct {
	Language string
	Tables   []string // all of them when empty
	Package  string   // Go's; "models" when empty
}

// Generate writes one type for each table and view
func Generate(s *db.Schema, o Options) (string, error) {
	var tables []*db.Table
	for _, name := range o.Tables {
		if s.Table(name) == nil {
			return "", fmt.Errorf("there is no table named %q", name)
		}
	}
	for _, t := range s.Tables {
		if len(t.Columns) > 0 && (len(o.Tables) == 0 || slices.Contains(o.Tables, t.Name)) {
			tables = append(tables, t)
		}
	}
	if len(tables) == 0 {
		return "", fmt.Errorf("there are no tables")
	}
	g := &generator{server: s.Type != config.SQLite, mysql: s.Type == config.MySQL, o: o, names: map[string]string{}}
	taken := map[string]bool{}
	for _, t := range tables {
		n := typeName(t.Name, o.Language)
		for s, i := n, 2; taken[n] || taken["New"+n]; i++ { // TypeScript also gets a NewX for each X
			n = s + strconv.Itoa(i)
		}
		taken[n], taken["New"+n] = true, true
		g.names[t.Name] = n
	}
	switch o.Language {
	case "ts":
		return g.typescript(tables), nil
	case "dart":
		return g.dart(tables), nil
	case "go":
		return g.golang(tables)
	}
	return "", fmt.Errorf("the language is one of %s", strings.Join(Languages, ", "))
}

type generator struct {
	server bool // PostgreSQL or MySQL
	mysql  bool
	o      Options
	names  map[string]string
}

// Header starts every file, so that dbman knows its own
const Header = "Written by `dbman types`. Run it again when the database changes."

// ---- names

func parts(s string) []string {
	var out []string
	var b strings.Builder
	end := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	prev := ' '
	for _, r := range s {
		if r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			end()
		} else {
			if unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				end()
			}
			b.WriteRune(unicode.ToLower(r))
		}
		prev = r
	}
	end()
	return out
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func pascal(ps []string, language string) string {
	var b strings.Builder
	for _, p := range ps {
		if language == "go" && initials[p] {
			b.WriteString(strings.ToUpper(p))
		} else {
			b.WriteString(title(p))
		}
	}
	s := b.String()
	if s == "" {
		return "Unnamed"
	}
	if s[0] >= '0' && s[0] <= '9' {
		return "N" + s
	}
	return s
}

func camel(ps []string) string {
	s := pascal(ps, "")
	return strings.ToLower(s[:1]) + s[1:]
}

var initials = map[string]bool{"id": true, "url": true, "uri": true, "api": true, "ip": true, "uuid": true, "json": true, "html": true, "http": true, "sql": true, "sku": true, "os": true, "ui": true}

func typeName(table, language string) string {
	ps := parts(table)
	if n := len(ps); n > 0 {
		ps[n-1] = singular(ps[n-1])
	}
	return pascal(ps, language)
}

// singular turns customers into customer and leaves words like status alone
func singular(s string) string {
	switch {
	case s == "people":
		return "person"
	case s == "children":
		return "child"
	case s == "movies":
		return "movie"
	case s == "news", s == "series", len(s) < 4:
		return s
	case strings.HasSuffix(s, "ies"):
		return s[:len(s)-3] + "y"
	case strings.HasSuffix(s, "statuses"), strings.HasSuffix(s, "sses"), strings.HasSuffix(s, "xes"), strings.HasSuffix(s, "ches"), strings.HasSuffix(s, "shes"):
		return s[:len(s)-2]
	case strings.HasSuffix(s, "ss"), strings.HasSuffix(s, "us"), strings.HasSuffix(s, "is"), !strings.HasSuffix(s, "s"):
		return s
	}
	return s[:len(s)-1]
}

func unique(s string, taken map[string]bool) string {
	n := s
	for i := 2; taken[n]; i++ {
		n = s + strconv.Itoa(i)
	}
	taken[n] = true
	return n
}

// ---- types

// element strips a PostgreSQL array's brackets
func element(c *db.Column) (*db.Column, bool) {
	t, ok := strings.CutSuffix(c.Type, "[]")
	if !ok {
		return c, false
	}
	x := *c
	x.Type, x.Class = t, db.ClassText
	switch low := strings.ToLower(t); {
	case strings.Contains(low, "int") && low != "interval":
		x.Class = db.ClassInt
	case low == "boolean":
		x.Class = db.ClassBool
	case strings.HasPrefix(low, "numeric"), low == "real", low == "double precision":
		x.Class = db.ClassNum
	case strings.HasPrefix(low, "json"):
		x.Class = db.ClassJSON
	}
	return &x, true
}

func optional(c *db.Column) bool { return !c.NotNull && c.PK == 0 }

// exact reports a decimal that a floating-point number can't hold exactly
func (g *generator) exact(c *db.Column) bool {
	up := strings.ToUpper(c.Type)
	return g.server && c.Class == db.ClassNum && (strings.HasPrefix(up, "NUMERIC") || strings.HasPrefix(up, "DEC"))
}

func big(c *db.Column) bool { return strings.HasPrefix(strings.ToUpper(c.Type), "BIGINT") }

var plainKey = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

func (g *generator) typescript(tables []*db.Table) string {
	var b strings.Builder
	b.WriteString("// " + Header + "\n")
	b.WriteString("// Dates are strings here; your database driver may give you Date objects instead.\n")
	if g.server {
		b.WriteString("// Most drivers send BIGINT and DECIMAL values as strings, so that no digit is lost.\n")
	}
	key := func(s string) string {
		if plainKey.MatchString(s) {
			return s
		}
		return strconv.Quote(s)
	}
	for _, t := range tables {
		name := g.names[t.Name]
		fmt.Fprintf(&b, "\n/** A row of %s */\nexport interface %s {\n", comment(t.Name), name)
		for i := range t.Columns {
			c := &t.Columns[i]
			null := ""
			if optional(c) {
				null = " | null"
			}
			fmt.Fprintf(&b, "  %s: %s%s;\n", key(c.Name), g.tsType(c), null)
		}
		b.WriteString("}\n")
		if t.Kind != "table" {
			continue
		}
		fmt.Fprintf(&b, "\n/** What a new row of %s needs */\nexport interface New%s {\n", comment(t.Name), name)
		for i := range t.Columns {
			c := &t.Columns[i]
			if c.Generated {
				continue
			}
			mark, null := "", ""
			if optional(c) {
				null = " | null"
			}
			if optional(c) || c.Default != nil || c.Auto {
				mark = "?"
			}
			fmt.Fprintf(&b, "  %s%s: %s%s;\n", key(c.Name), mark, g.tsType(c), null)
		}
		b.WriteString("}\n")
	}
	return b.String()
}

func comment(s string) string {
	return strings.NewReplacer("*/", "* /", "\n", " ", "\r", " ").Replace(s)
}

func (g *generator) tsType(c *db.Column) string {
	if x, many := element(c); many {
		return g.tsType(x) + "[]"
	}
	if len(c.Enum) > 0 {
		q := make([]string, len(c.Enum))
		for i, s := range c.Enum {
			q[i] = strconv.Quote(s)
		}
		return strings.Join(q, " | ")
	}
	switch c.Class {
	case db.ClassInt, db.ClassNum:
		if g.exact(c) || (g.server && big(c)) {
			return "string"
		}
		return "number"
	case db.ClassBool:
		return "boolean"
	case db.ClassBlob:
		return "Uint8Array"
	case db.ClassJSON, db.ClassAny:
		return "unknown"
	}
	return "string"
}

var dartWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`abstract as assert async await base break case catch class const continue covariant default deferred do dynamic else enum export extends extension external factory false final finally for function get hide if implements import in interface is late library mixin new null of on operator part required rethrow return sealed set show static super switch sync this throw true try type typedef var void when while with yield
hashCode runtimeType toString noSuchMethod toMap fromMap`) {
		dartWords[w] = true
	}
}

func (g *generator) dart(tables []*db.Table) string {
	var b strings.Builder
	bytes := false
	for _, t := range tables {
		bytes = bytes || slices.ContainsFunc(t.Columns, func(c db.Column) bool { return c.Class == db.ClassBlob })
	}
	b.WriteString("// " + Header + "\n")
	if bytes {
		b.WriteString("\nimport 'dart:typed_data';\n")
	}
	for _, t := range tables {
		name := g.names[t.Name]
		taken := map[string]bool{}
		fields := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			f := camel(parts(c.Name))
			if dartWords[f] {
				f += "_"
			}
			fields[i] = unique(f, taken)
		}
		fmt.Fprintf(&b, "\n/// A row of %s\nclass %s {\n", comment(t.Name), name)
		for i := range t.Columns {
			fmt.Fprintf(&b, "  final %s %s;\n", g.dartType(&t.Columns[i]), fields[i])
		}
		fmt.Fprintf(&b, "\n  const %s({\n", name)
		for i := range t.Columns {
			need := "required "
			if strings.HasSuffix(g.dartType(&t.Columns[i]), "?") {
				need = ""
			}
			fmt.Fprintf(&b, "    %sthis.%s,\n", need, fields[i])
		}
		fmt.Fprintf(&b, "  });\n\n  factory %s.fromMap(Map<String, Object?> map) => %s(\n", name, name)
		for i := range t.Columns {
			c := &t.Columns[i]
			fmt.Fprintf(&b, "        %s: %s,\n", fields[i], g.dartRead(c, "map["+dartString(c.Name)+"]"))
		}
		b.WriteString("      );\n\n  Map<String, Object?> toMap() => {\n")
		for i := range t.Columns {
			c := &t.Columns[i]
			if c.Generated {
				continue
			}
			fmt.Fprintf(&b, "        %s: %s,\n", dartString(c.Name), g.dartWrite(c, fields[i]))
		}
		b.WriteString("      };\n}\n")
	}
	return b.String()
}

func dartString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`, "$", `\$`, "\n", `\n`, "\r", `\r`).Replace(s) + "'"
}

func (g *generator) dartBase(c *db.Column) string {
	if x, many := element(c); many {
		return "List<" + g.dartBase(x) + ">"
	}
	switch c.Class {
	case db.ClassInt:
		return "int"
	case db.ClassNum:
		if g.exact(c) {
			return "String"
		}
		return "double"
	case db.ClassBool:
		return "bool"
	case db.ClassDate, db.ClassDatetime:
		return "DateTime"
	case db.ClassBlob:
		return "Uint8List"
	case db.ClassJSON, db.ClassAny:
		return "Object?"
	}
	return "String"
}

func (g *generator) dartType(c *db.Column) string {
	s := g.dartBase(c)
	if optional(c) && !strings.HasSuffix(s, "?") {
		return s + "?"
	}
	return s
}

func (g *generator) dartRead(c *db.Column, from string) string {
	base := g.dartBase(c)
	null := from + " == null ? null : "
	if !optional(c) {
		null = ""
	}
	switch base {
	case "Object?":
		return from
	case "double":
		if optional(c) {
			return "(" + from + " as num?)?.toDouble()"
		}
		return "(" + from + " as num).toDouble()"
	case "bool": // SQLite has no booleans: they are 1 and 0
		return null + from + " == true || " + from + " == 1"
	case "DateTime":
		return null + from + " is DateTime ? " + from + " as DateTime : DateTime.parse(" + from + " as String)"
	}
	if strings.HasPrefix(base, "List<") {
		return null + "(" + from + " as List).cast<" + strings.TrimSuffix(strings.TrimPrefix(base, "List<"), ">") + ">()"
	}
	return from + " as " + g.dartType(c)
}

func (g *generator) dartWrite(c *db.Column, field string) string {
	q := ""
	if optional(c) {
		q = "?"
	}
	if g.server {
		return field // drivers take the values as they are
	}
	switch c.Class {
	case db.ClassBool:
		if q != "" {
			return field + " == null ? null : (" + field + "! ? 1 : 0)"
		}
		return field + " ? 1 : 0"
	case db.ClassDatetime:
		return field + q + ".toIso8601String()"
	case db.ClassDate:
		return field + q + ".toIso8601String().substring(0, 10)"
	}
	return field
}

func (g *generator) golang(tables []*db.Table) (string, error) {
	pkg := g.o.Package
	if pkg == "" {
		pkg = "models"
	}
	if !regexp.MustCompile(`^[a-z_][a-z0-9_]*$`).MatchString(pkg) {
		return "", fmt.Errorf("%q isn't a Go package name", pkg)
	}
	var b strings.Builder
	imports := map[string]bool{}
	for _, t := range tables {
		fmt.Fprintf(&b, "\n// %s is a row of %s\ntype %s struct {\n", g.names[t.Name], comment(t.Name), g.names[t.Name])
		taken := map[string]bool{}
		for i := range t.Columns {
			c := &t.Columns[i]
			kind := g.goType(c)
			switch {
			case strings.Contains(kind, "time."):
				imports["time"] = true
			case strings.Contains(kind, "json."):
				imports["encoding/json"] = true
			}
			tag := ""
			if !strings.ContainsAny(c.Name, "`\"\\,\n") {
				tag = fmt.Sprintf(" `db:%q json:%q`", c.Name, c.Name)
			}
			fmt.Fprintf(&b, "%s %s%s\n", unique(pascal(parts(c.Name), "go"), taken), kind, tag)
		}
		b.WriteString("}\n")
	}
	head := "// " + Header + "\n"
	if imports["time"] && g.mysql {
		head += "// Add parseTime=true to the connection's address, so that dates arrive as time.Time.\n"
	}
	head += "\npackage " + pkg + "\n"
	if len(imports) > 0 {
		head += "\nimport (\n"
		for _, p := range []string{"encoding/json", "time"} {
			if imports[p] {
				head += strconv.Quote(p) + "\n"
			}
		}
		head += ")\n"
	}
	out, err := format.Source([]byte(head + b.String()))
	if err != nil {
		return "", fmt.Errorf("couldn't write these tables as Go: %w", err)
	}
	return string(out), nil
}

func (g *generator) goType(c *db.Column) string {
	if _, many := element(c); many {
		return "any" // drivers differ in how they read arrays
	}
	s := "string"
	switch c.Class {
	case db.ClassInt:
		s = "int64"
		if up := strings.ToUpper(c.Type); g.server && !big(c) && strings.Contains(up, "UNSIGNED") {
			s = "uint32"
		} else if strings.Contains(up, "UNSIGNED") {
			s = "uint64"
		}
	case db.ClassNum:
		if s = "float64"; g.exact(c) {
			s = "string"
		}
	case db.ClassBool:
		s = "bool"
	case db.ClassDate, db.ClassDatetime:
		s = "time.Time"
	case db.ClassBlob:
		return "[]byte"
	case db.ClassJSON:
		if s = "json.RawMessage"; !g.server {
			s = "string"
		}
	case db.ClassAny:
		return "any"
	}
	if optional(c) {
		return "*" + s
	}
	return s
}
