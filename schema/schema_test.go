// Package schema holds the JSON Schema of dbman.yaml, for editors.
package schema

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

type node struct {
	Properties map[string]*node `json:"properties"`
	Enum       []any            `json:"enum"`
	Default    any              `json:"default"`
	Defs       map[string]*node `json:"definitions"`
}

// UnmarshalJSON lets a schema be true or false too
func (n *node) UnmarshalJSON(b []byte) error {
	if s := string(b); s == "true" || s == "false" {
		return nil
	}
	type plain node
	return json.Unmarshal(b, (*plain)(n))
}

// The schema and the config's types have to name the same fields and defaults
func TestSchemaMatchesConfig(t *testing.T) {
	data, err := os.ReadFile("dbman.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s node
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	same := func(where string, v any, n *node) {
		t.Helper()
		var want, got []string
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("yaml"), ",")
			want = append(want, name)
		}
		for k := range n.Properties {
			got = append(got, k)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Errorf("%s: the config has %v, the schema %v", where, want, got)
		}
	}
	p := s.Properties
	same("top level", config.File{}, &s)
	same("server", config.Server{}, p["server"])
	same("snapshots", config.Snapshots{}, p["snapshots"])
	same("migrations", config.Migrations{}, p["migrations"])
	same("connection", config.Connection{}, s.Defs["connection"])

	styles := []string{}
	for _, v := range p["migrations"].Properties["style"].Enum {
		styles = append(styles, v.(string))
	}
	if !slices.Equal(styles, config.MigrationStyles) {
		t.Errorf("migration styles: %v and %v", styles, config.MigrationStyles)
	}
	for _, c := range []struct {
		n    *node
		want any
	}{
		{p["server"].Properties["port"], float64(config.DefaultPort)},
		{p["snapshots"].Properties["keep"], float64(config.DefaultKeep)},
		{p["snapshots"].Properties["maxSizeMB"], float64(config.DefaultMaxSizeMB)},
		{p["snapshots"].Properties["maxTotalMB"], float64(config.DefaultMaxTotalMB)},
		{p["migrations"].Properties["dir"], config.DefaultMigrationsDir},
		{p["migrations"].Properties["style"], config.MigrationStyles[0]},
	} {
		if c.n.Default != c.want {
			t.Errorf("a default is %v in the schema and %v in dbman", c.n.Default, c.want)
		}
	}
	if !strings.Contains(string(data), config.SchemaURL) {
		t.Error("the schema's $id isn't the address configs point to")
	}
}
