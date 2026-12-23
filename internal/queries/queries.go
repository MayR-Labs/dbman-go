// Package queries keeps saved SQL as plain .sql files in the project, so a
// team shares them through the repo and any other tool can run them.
package queries

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/MayR-Labs/dbman-go/internal/utils"
)

// Dir is where saved queries live, inside the project
const Dir = ".dbman/queries"

// Query is one saved file. Its first line is its name, as a comment.
type Query struct {
	File string `json:"file"`
	Name string `json:"name"`
	SQL  string `json:"sql"`
}

// ErrExists means another query already uses that file
var ErrExists = errors.New("there is already a saved query with that name")

var validFile = regexp.MustCompile(`^[^/\\:*?"<>|\x00-\x1f.][^/\\:*?"<>|\x00-\x1f]*\.sql$`)

const maxSize = 1 << 20

// List reads every saved query of the project in root, sorted by name
func List(root string) ([]Query, error) {
	out := []Query{}
	files, err := os.ReadDir(filepath.Join(root, Dir))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.IsDir() || !validFile.MatchString(f.Name()) {
			continue
		}
		if st, err := f.Info(); err != nil || st.Size() > maxSize {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, Dir, f.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, parse(f.Name(), string(b)))
	}
	slices.SortFunc(out, func(a, b Query) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

func parse(file, s string) Query {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	q := Query{File: file, SQL: strings.TrimSpace(s)}
	if first, rest, _ := strings.Cut(q.SQL, "\n"); strings.HasPrefix(first, "-- ") {
		// only a comment that matches the file's name is the name
		if name := strings.TrimSpace(first[3:]); fileFor(name) == file {
			q.Name, q.SQL = name, strings.TrimSpace(rest)
		}
	}
	if q.Name == "" {
		words := strings.Join(strings.FieldsFunc(strings.TrimSuffix(file, ".sql"), func(r rune) bool { return r == '-' || r == '_' }), " ")
		if r := []rune(words); len(r) > 0 {
			q.Name = string(unicode.ToUpper(r[0])) + string(r[1:])
		}
	}
	return q
}

// fileFor turns a name into a file name
func fileFor(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() >= 80 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return ""
	}
	return s + ".sql"
}

// Save writes a query under name. old is the file it had before, if any;
// saving over any other file is refused.
func Save(root, old, name, sql string) (Query, error) {
	name = strings.Join(strings.Fields(name), " ")
	file := fileFor(name)
	if file == "" {
		return Query{}, errors.New("give the query a name")
	}
	if strings.TrimSpace(sql) == "" {
		return Query{}, errors.New("there is no SQL to save")
	}
	if len(sql) > maxSize {
		return Query{}, errors.New("that is too long to save")
	}
	if old != "" && !validFile.MatchString(old) {
		return Query{}, fmt.Errorf("%q isn't a saved query", old)
	}
	dir := filepath.Join(root, Dir)
	if old != "" { // a file that someone named by hand keeps that name
		if b, err := os.ReadFile(filepath.Join(dir, old)); err == nil && parse(old, string(b)).Name == name {
			file = old
		}
	}
	path := filepath.Join(dir, file)
	if a, err := os.Stat(path); err == nil && file != old {
		b, err := os.Stat(filepath.Join(dir, old))
		if old == "" || err != nil || !os.SameFile(a, b) {
			return Query{}, ErrExists
		}
		// only capitals changed, and this disk doesn't tell those apart
		if err := os.Rename(filepath.Join(dir, old), path); err != nil {
			return Query{}, err
		}
		old = file
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Query{}, err
	}
	text := strings.TrimSpace(sql) + "\n"
	if fileFor(name) == file { // otherwise the name comes from the file's
		text = "-- " + name + "\n" + text
	}
	if err := utils.WriteFileAtomic(path, []byte(text), 0o644); err != nil {
		return Query{}, err
	}
	if old != "" && old != file {
		if err := os.Remove(filepath.Join(dir, old)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Query{}, err
		}
	}
	return Query{File: file, Name: name, SQL: strings.TrimSpace(sql)}, nil
}

// Delete removes a saved query's file
func Delete(root, file string) error {
	if !validFile.MatchString(file) {
		return fmt.Errorf("%q isn't a saved query", file)
	}
	return os.Remove(filepath.Join(root, Dir, file))
}
