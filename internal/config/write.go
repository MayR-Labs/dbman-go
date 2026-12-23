package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Add appends a connection to the config file at path. In YAML every other
// line, comment and blank line stays as it is.
func Add(path string, c Connection) error {
	path = behindLink(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, err := appended(data, c, strings.EqualFold(filepath.Ext(path), ".json"))
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	perm := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	return utils.WriteFileAtomic(path, out, perm)
}

// behindLink is the file a symbolic link leads to. Writing a file replaces it,
// and that would leave the shared one as it was.
func behindLink(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

// appended returns the config data with c added
func appended(data []byte, c Connection, asJSON bool) ([]byte, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	f, err := Decode(data)
	if err != nil {
		return nil, err
	}
	for _, have := range f.Connections {
		if strings.EqualFold(have.Name, c.Name) {
			return nil, fmt.Errorf("there is already a connection named %q", have.Name)
		}
	}
	want := *f
	want.Connections = append(append([]Connection{}, f.Connections...), c)
	if asJSON {
		return encodeJSON(&want)
	}
	// Add the lines as text first; when the file's layout is unusual, let the
	// YAML library rewrite it (which keeps comments but not blank lines).
	for _, how := range []func([]byte, Connection) ([]byte, error){insertYAML, rewriteYAML} {
		out, err := how(data, c)
		if err != nil {
			continue
		}
		if got, err := Decode(out); err == nil && reflect.DeepEqual(got.Connections, want.Connections) {
			return out, nil
		}
	}
	return nil, errors.New("couldn't add to this file: add the connection by hand")
}

func encodeJSON(f *File) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(f)
	return buf.Bytes(), err
}

func connectionsNode(root *yaml.Node) (key, list *yaml.Node) {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "connections" {
			return root.Content[i], root.Content[i+1]
		}
	}
	return nil, nil
}

// itemLines writes c as a list item, indented
func itemLines(c Connection, indent int) ([]string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	enc.Close()
	pad := strings.Repeat(" ", indent)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	for i, l := range lines {
		if i == 0 {
			lines[i] = pad + "- " + l
		} else {
			lines[i] = pad + "  " + l
		}
	}
	return lines, nil
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

// insertYAML adds the item's lines after the last connection
func insertYAML(data []byte, c Connection) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	key, list := connectionsNode(doc.Content[0])
	var at, indent int // insert before lines[at]
	switch {
	case key == nil:
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		lines = append(lines, "connections:", "")
		at, indent = len(lines)-1, 2
	case list.Kind == yaml.SequenceNode && len(list.Content) > 0:
		if list.Style&yaml.FlowStyle != 0 {
			return nil, errors.New("flow style")
		}
		indent = list.Column - 1
		at = list.Content[len(list.Content)-1].Line
		for i := at; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == "" || strings.HasPrefix(t, "#") && indentOf(lines[i]) <= indent {
				continue
			}
			if indentOf(lines[i]) <= indent {
				break
			}
			at = i + 1
		}
	default: // "connections: []" or nothing after the colon
		line := lines[key.Line-1]
		_, rest, _ := strings.Cut(line, ":")
		rest = strings.TrimSpace(rest)
		if r, ok := strings.CutPrefix(rest, "[]"); ok {
			rest = strings.TrimSpace(r)
		}
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return nil, errors.New("unexpected layout")
		}
		lines[key.Line-1] = strings.TrimRight("connections: "+rest, " ")
		at, indent = key.Line, 2
	}
	item, err := itemLines(c, indent)
	if err != nil {
		return nil, err
	}
	out := append(append(append([]string{}, lines[:at]...), item...), lines[at:]...)
	s := strings.Join(out, eol)
	if !strings.HasSuffix(s, eol) {
		s += eol
	}
	return []byte(s), nil
}

func rewriteYAML(data []byte, c Connection) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	var item yaml.Node
	if err := item.Encode(c); err != nil {
		return nil, err
	}
	key, list := connectionsNode(root)
	if list == nil {
		list = &yaml.Node{}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "connections"}, list)
	}
	if list.Kind != yaml.SequenceNode {
		foot := list.FootComment
		*list = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", FootComment: foot}
	}
	if list.Style&yaml.FlowStyle != 0 && key != nil && key.LineComment == "" {
		key.LineComment, list.LineComment = list.LineComment, "" // it would be dropped
	}
	list.Style = 0
	list.Content = append(list.Content, &item)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

// Starter returns the file `dbman init` writes
func Starter(port int, asJSON bool, envFiles []string, conns []Connection) ([]byte, error) {
	if asJSON {
		f := &File{Schema: SchemaURL, Version: 1, Server: Server{Port: port}, EnvFiles: envFiles, Connections: conns}
		if f.Connections == nil {
			f.Connections = []Connection{}
		}
		return encodeJSON(f)
	}
	out := []byte(strings.ReplaceAll(starterYAML, "{{PORT}}", strconv.Itoa(port)))
	if len(envFiles) > 0 {
		out = bytes.Replace(out, []byte("# envFiles: [.env, .env.development]   # default: .env and .env.local"), []byte("envFiles: ["+strings.Join(envFiles, ", ")+"]"), 1)
	}
	for _, c := range conns {
		var err error
		if out, err = appended(out, c, false); err != nil {
			return nil, err
		}
	}
	return out, nil
}

const starterYAML = `# yaml-language-server: $schema=` + SchemaURL + `
#
# dbman config: the databases this project uses. Commit it.
# Keep passwords in the environment: ${VAR} and ${VAR:-default} are filled in
# from your shell, .env or .env.local when dbman runs.
# Docs: https://github.com/MayR-Labs/dbman-go/blob/main/docs/config.md
version: 1

server:
  port: {{PORT}} # the next free port is used when this one is busy

# envFiles: [.env, .env.development]   # default: .env and .env.local

# dbman copies a SQLite database before each change, so you can undo it
# snapshots:
#   keep: 20              # automatic copies kept per database
#   maxSizeMB: 256        # larger databases are changed without a copy
#   maxTotalMB: 2048      # disk space for all copies together
#   followBranch: false   # offer a branch's own data when you switch Git branch

# Structure changes made in dbman can be saved as migration files
# migrations:
#   dir: migrations
#   style: sql            # sql, goose, golang-migrate or laravel

# Add more with: dbman add
#   - name: app
#     type: sqlite
#     path: ./data/app.sqlite
#   - name: production
#     type: pgsql
#     url: ${DATABASE_URL}
#     production: true    # locked until you type its name
#     private: [customers.email]
connections: []
`
