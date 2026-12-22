package typegen

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

func schema(kind string) *db.Schema {
	one := "1"
	return &db.Schema{Type: kind, Tables: []*db.Table{
		{Name: "order_items", Kind: "table", Columns: []db.Column{
			{Name: "id", Type: "BIGINT", Class: db.ClassInt, PK: 1, Auto: true},
			{Name: "unit price", Type: "DECIMAL(10,2)", Class: db.ClassNum, NotNull: true},
			{Name: "is_gift", Type: "BOOLEAN", Class: db.ClassBool, NotNull: true, Default: &one},
			{Name: "wrapped", Type: "BOOLEAN", Class: db.ClassBool},
			{Name: "createdAt", Type: "DATETIME", Class: db.ClassDatetime, NotNull: true},
			{Name: "sent_on", Type: "DATE", Class: db.ClassDate},
			{Name: "class", Type: "TEXT", Class: db.ClassText},
			{Name: "photo", Type: "BLOB", Class: db.ClassBlob},
			{Name: "meta", Type: "JSON", Class: db.ClassJSON},
			{Name: "size", Type: "enum('s','m')", Class: db.ClassEnum, NotNull: true, Enum: []string{"s", "m"}},
			{Name: "weight", Type: "DOUBLE", Class: db.ClassNum},
			{Name: "2fa", Type: "", Class: db.ClassAny},
			{Name: "twice", Type: "INTEGER", Class: db.ClassInt, Generated: true},
			{Name: "TWICE", Type: "INTEGER", Class: db.ClassInt},
		}},
		{Name: "categories", Kind: "view", Columns: []db.Column{{Name: "tags", Type: "text[]", Class: db.ClassOther, NotNull: true}, {Name: "ns", Type: "integer[]", Class: db.ClassOther}}},
		{Name: "empty", Kind: "table"},
	}}
}

func generate(t *testing.T, kind string, o Options) string {
	t.Helper()
	s, err := Generate(schema(kind), o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func contains(t *testing.T, s string, want ...string) {
	t.Helper()
	flat := strings.Join(strings.Fields(s), " ")
	for _, w := range want {
		if !strings.Contains(flat, w) {
			t.Errorf("%q is missing from\n%s", w, s)
		}
	}
}

func TestTypeScript(t *testing.T) {
	s := generate(t, "sqlite", Options{Language: "ts"})
	contains(t, s, "export interface OrderItem { id: number;", `"unit price": number;`, "is_gift: boolean;", "createdAt: string;", "photo: Uint8Array | null;", `size: "s" | "m";`, `"2fa": unknown | null;`,
		"export interface NewOrderItem { id?: number;", "is_gift?: boolean;", "wrapped?: boolean | null;", "export interface Category { tags: string[]; ns: number[] | null;")
	if strings.Contains(s, "NewCategory") || strings.Contains(s[strings.Index(s, "NewOrderItem"):], "  twice") {
		t.Errorf("views and computed columns can't be written:\n%s", s)
	}
	contains(t, generate(t, "pgsql", Options{Language: "ts"}), "id: string;", `"unit price": string;`, "weight: number | null;")
}

func TestDart(t *testing.T) {
	s := generate(t, "sqlite", Options{Language: "dart"})
	contains(t, s, "import 'dart:typed_data';", "class OrderItem {", "final int id;", "final double unitPrice;", "final String? class_;", "final Object? meta;", "final Object? n2fa;", "final int? twice;", "final int? twice2;",
		"required this.id,", "this.sentOn,", "unitPrice: (map['unit price'] as num).toDouble(),", "isGift: map['is_gift'] == true || map['is_gift'] == 1,", "'is_gift': isGift ? 1 : 0,", "'sent_on': sentOn?.toIso8601String().substring(0, 10),",
		"tags: (map['tags'] as List).cast<String>(),")
	contains(t, generate(t, "pgsql", Options{Language: "dart"}), "final String unitPrice;", "'is_gift': isGift,")
	if got := dartString(`a'b$c\`); got != `'a\'b\$c\\'` {
		t.Error(got)
	}
}

func TestGo(t *testing.T) {
	for _, kind := range []string{"sqlite", "mysql"} {
		s := generate(t, kind, Options{Language: "go", Package: "store"})
		contains(t, s, "package store", "type OrderItem struct {", "ID int64 `db:\"id\" json:\"id\"`", "CreatedAt time.Time", "SentOn *time.Time", "Photo []byte", "N2fa any", "Twice2 *int64")
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", s, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (&types.Config{Importer: importer.ForCompiler(fset, "source", nil)}).Check("store", fset, []*ast.File{f}, nil); err != nil {
			t.Errorf("%v in\n%s", err, s)
		}
	}
	contains(t, generate(t, "mysql", Options{Language: "go"}), "UnitPrice string", "Meta *json.RawMessage", "parseTime")
	if _, err := Generate(schema("sqlite"), Options{Language: "go", Package: "My Pkg"}); err == nil {
		t.Error("a bad package name was accepted")
	}
	if _, err := Generate(schema("sqlite"), Options{Language: "go", Tables: []string{"nope"}}); err == nil {
		t.Error("an unknown table was accepted")
	}
}

func TestSingular(t *testing.T) {
	for in, want := range map[string]string{"customers": "customer", "categories": "category", "addresses": "address", "status": "status", "news": "news", "people": "person", "boxes": "box", "branches": "branch", "movies": "movie", "analysis": "analysis", "houses": "house", "bus": "bus", "order": "order"} {
		if got := singular(in); got != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
	}
}
