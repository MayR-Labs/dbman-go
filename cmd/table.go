package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MayR-Labs/dbman-go/internal/db"
)

const maxCell = 60

// printTable writes columns of text. Widths count characters, not bytes.
func printTable(w io.Writer, head []string, rows [][]string, right []bool) {
	width := make([]int, len(head))
	for i, h := range head {
		width[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, s := range r {
			width[i] = max(width[i], utf8.RuneCountInString(s))
		}
	}
	line := func(cells []string) {
		var b strings.Builder
		for i, s := range cells {
			pad := strings.Repeat(" ", width[i]-utf8.RuneCountInString(s))
			switch {
			case i < len(right) && right[i]:
				b.WriteString(pad + s)
			case i == len(cells)-1:
				b.WriteString(s)
			default:
				b.WriteString(s + pad)
			}
			if i < len(cells)-1 {
				b.WriteString("  ")
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
	line(head)
	rule := make([]string, len(head))
	for i := range rule {
		rule[i] = strings.Repeat("─", width[i])
	}
	line(rule)
	for _, r := range rows {
		line(r)
	}
}

// printable makes text from a database safe for a terminal and one line long
func printable(s string) string {
	n := 0
	var b strings.Builder
	for _, r := range s {
		if n == maxCell-1 && utf8.RuneCountInString(s) > maxCell {
			b.WriteRune('…')
			break
		}
		switch {
		case r == '\n':
			r = '⏎'
		case unicode.IsControl(r), unicode.In(r, unicode.Cf), r == utf8.RuneError:
			r = '·'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// cell is a value of a query's result as text
func cell(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case db.Value:
		s := v.Plain()
		if v.N > len(v.V) && v.T != db.Null {
			s += "…"
		}
		return printable(s)
	case string:
		return printable(v)
	}
	return fmt.Sprint(v)
}

// printJSON writes a result for other programs
func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// count says how many there are of something, such as "1,204 rows"
func count(n int64, one string) string {
	s := grouped(n)
	if n == 1 {
		return s + " " + one
	}
	return s + " " + one + "s"
}

func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
