package db

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kinds of Value
const (
	Null  = "null"
	Int   = "int"   // a whole number
	Num   = "num"   // an exact decimal
	Real  = "real"  // a floating-point number
	Bool  = "bool"  // V is "true" or "false"
	Text  = "text"  // valid UTF-8
	Bytes = "textx" // text that isn't valid UTF-8
	Blob  = "blob"
)

// Value is one database value, held exactly. V is its text, or the raw bytes
// for a Blob or Bytes. As JSON, raw bytes are written in hex.
type Value struct {
	T string
	V string
	N int    // the full length, when V is only a preview
	H string // a hash of the full value, when V is only a preview
}

type wireValue struct {
	T string `json:"t"`
	V string `json:"v"`
	N int    `json:"n,omitempty"`
	H string `json:"h,omitempty"`
	S string `json:"s,omitempty"` // readable form of Bytes
}

// MarshalJSON writes raw bytes in hex
func (v Value) MarshalJSON() ([]byte, error) {
	w := wireValue{T: v.T, V: v.V, N: v.N, H: v.H}
	if v.T == Blob || v.T == Bytes {
		w.V = hex.EncodeToString([]byte(v.V))
	}
	if v.T == Bytes {
		w.S = strings.ToValidUTF8(v.V, "\uFFFD")
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads what MarshalJSON writes
func (v *Value) UnmarshalJSON(b []byte) error {
	var w wireValue
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*v = Value{T: w.T, V: w.V, N: w.N, H: w.H}
	if w.T == Blob || w.T == Bytes {
		raw, err := hex.DecodeString(w.V)
		if err != nil {
			return errors.New("binary values are written in hex, such as 00ff10")
		}
		v.V = string(raw)
	}
	return nil
}

const (
	maxSafeInt  = 1<<53 - 1 // the largest integer JavaScript holds exactly
	textPreview = 1000      // characters of a long text sent in a grid
	blobPreview = 32        // bytes of a blob sent in a grid
)

func null() Value           { return Value{T: Null} }
func intv(n int64) Value    { return Value{T: Int, V: strconv.FormatInt(n, 10)} }
func blob(b []byte) Value   { return Value{T: Blob, V: string(b)} }
func realv(f float64) Value { return Value{T: Real, V: formatReal(f)} }

func boolv(b bool) Value { return Value{T: Bool, V: strconv.FormatBool(b)} }

func text(s string) Value {
	if !utf8.ValidString(s) {
		return Value{T: Bytes, V: s}
	}
	return Value{T: Text, V: s}
}

func formatReal(f float64) string {
	return withPoint(strconv.FormatFloat(f, 'g', -1, 64))
}

func withPoint(s string) string {
	if !strings.ContainsAny(s, ".eIN") {
		s += ".0"
	}
	return s
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:12])
}

// Present is a value as the API sends it. NULL, booleans, plain text and
// integers JavaScript can hold are themselves; everything else is a Value, so
// nothing is rounded or lost. Unless full is set, long values are cut short and
// carry their length and hash.
func (v Value) Present(full bool) any {
	switch v.T {
	case Null, "":
		return nil
	case Bool:
		return v.V == "true"
	case Int:
		if n, err := strconv.ParseInt(v.V, 10, 64); err == nil && n <= maxSafeInt && n >= -maxSafeInt {
			return n
		}
		return v
	case Text:
		if !full && len(v.V) > textPreview {
			n := 0
			for i := range v.V {
				if n == textPreview {
					return Value{T: Text, V: v.V[:i], N: utf8.RuneCountInString(v.V), H: hash(v.V)}
				}
				n++
			}
		}
		return v.V
	case Blob, Bytes:
		if !full && len(v.V) > blobPreview {
			return Value{T: v.T, V: v.V[:blobPreview], N: len(v.V), H: hash(v.V)}
		}
		return Value{T: v.T, V: v.V, N: len(v.V)}
	}
	return v
}

// sameAsSent reports whether v is still what the API sent as raw
func (v Value) sameAsSent(raw json.RawMessage) bool {
	b, err := json.Marshal(v.Present(false))
	if err != nil {
		return false
	}
	return jsonEqual(b, raw)
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	da, db := json.NewDecoder(strings.NewReader(string(a))), json.NewDecoder(strings.NewReader(string(b)))
	da.UseNumber()
	db.UseNumber()
	return da.Decode(&x) == nil && db.Decode(&y) == nil && reflect.DeepEqual(x, y)
}

// Plain is a value as text, for CSV files and terminals. Blobs are 0x and hex.
func (v Value) Plain() string {
	switch v.T {
	case Null:
		return ""
	case Blob:
		return "0x" + hex.EncodeToString([]byte(v.V))
	}
	return v.V
}

// JSON is a value for JSON files: numbers keep every digit, blobs are 0x and hex
func (v Value) JSON() []byte {
	switch v.T {
	case Null, "":
		return []byte("null")
	case Bool:
		return []byte(v.V)
	case Int, Num, Real:
		if json.Valid([]byte(v.V)) {
			return []byte(v.V)
		}
	}
	b, _ := marshalPlain(v.Plain())
	return b
}

func marshalPlain(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return []byte(strings.TrimSuffix(b.String(), "\n")), err
}

// ---------- column classes ----------

// Classes group column types by how their values are edited and compared
const (
	ClassInt      = "int"
	ClassNum      = "num" // decimals and floating point
	ClassBool     = "bool"
	ClassText     = "text"
	ClassBlob     = "blob"
	ClassDate     = "date"
	ClassDatetime = "datetime"
	ClassTime     = "time"
	ClassJSON     = "json"
	ClassEnum     = "enum"
	ClassAny      = "any" // a SQLite column with no type
	ClassOther    = "other"
)

var number = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)
var whole = regexp.MustCompile(`^[+-]?\d+$`)

// typed reads a number someone typed; ok is false when it isn't one
func typed(s string) (Value, bool) {
	s = strings.TrimSpace(s)
	switch {
	case whole.MatchString(s):
		return Value{T: Int, V: normalInt(s)}, true
	case number.MatchString(s):
		return Value{T: Num, V: strings.TrimPrefix(s, "+")}, true
	}
	return Value{}, false
}

func normalInt(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(strings.TrimLeft(s, "+-"), "0")
	if s == "" {
		return "0"
	}
	if neg {
		return "-" + s
	}
	return s
}

// input reads a value sent by the UI for column c. A plain string is what
// someone typed, so it becomes a number in a numeric column when it is one.
// was is the value being replaced, if any.
func (c *Column) input(raw json.RawMessage, was *Value) (Value, error) {
	var x any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&x); err != nil {
		return Value{}, fmt.Errorf("%s: %w", c.Name, err)
	}
	switch x := x.(type) {
	case nil:
		return null(), nil
	case bool:
		return boolv(x), nil
	case json.Number:
		if whole.MatchString(x.String()) {
			return Value{T: Int, V: normalInt(x.String())}, nil
		}
		return Value{T: Num, V: x.String()}, nil
	case string:
		return c.FromText(x, was)
	case map[string]any:
		var v Value
		if err := json.Unmarshal(raw, &v); err != nil {
			return Value{}, fmt.Errorf("%s: %w", c.Name, err)
		}
		if v.N > len(v.V) && v.H != "" {
			return Value{}, fmt.Errorf("%s: load the whole value before changing it", c.Name)
		}
		v.N, v.H = 0, ""
		return v, v.check()
	}
	return Value{}, fmt.Errorf("%s: unsupported value", c.Name)
}

// FromText reads what someone typed, or a CSV cell. In a column of numbers or
// dates, nothing at all means NULL.
func (c *Column) FromText(s string, was *Value) (Value, error) {
	switch c.Class {
	case ClassInt, ClassNum, ClassBool, ClassDate, ClassDatetime, ClassTime:
		if strings.TrimSpace(s) == "" {
			return null(), nil
		}
	}
	switch c.Class {
	case ClassInt, ClassNum, ClassBool:
		if v, ok := typed(s); ok {
			return v, nil
		}
		if c.Class == ClassBool {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "true", "t", "yes", "y", "on":
				return boolv(true), nil
			case "false", "f", "no", "n", "off":
				return boolv(false), nil
			}
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "nan", "inf", "+inf", "-inf", "infinity", "-infinity":
			if c.Class == ClassNum {
				return Value{T: Real, V: strings.TrimSpace(s)}, nil
			}
		}
		if was == nil || was.T != Text { // SQLite columns may hold text anyway
			return Value{}, fmt.Errorf("%s: %q is not a number", c.Name, short(s))
		}
	case ClassAny:
		// keep the kind of value that was there
		if was != nil && (was.T == Int || was.T == Num || was.T == Real) {
			if v, ok := typed(s); ok {
				return v, nil
			}
		}
	case ClassBlob:
		if h, ok := strings.CutPrefix(s, "0x"); ok {
			if b, err := hex.DecodeString(h); err == nil {
				return blob(b), nil
			}
		}
	}
	return text(s), nil
}

func short(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}

// check refuses values that aren't what their kind says
func (v Value) check() error {
	switch v.T {
	case Null, Text, Bytes, Blob:
		return nil
	case Int:
		if whole.MatchString(v.V) {
			return nil
		}
		return fmt.Errorf("%q is not a whole number", v.V)
	case Num, Real:
		if number.MatchString(v.V) {
			return nil
		}
		if f, err := strconv.ParseFloat(v.V, 64); err == nil && (math.IsInf(f, 0) || math.IsNaN(f)) {
			return nil
		}
		return fmt.Errorf("%q is not a number", v.V)
	case Bool:
		if v.V == "true" || v.V == "false" {
			return nil
		}
		return fmt.Errorf("%q is not true or false", v.V)
	}
	return fmt.Errorf("unknown value type %q", v.T)
}

// special reports infinities and NaN, which have no number syntax in SQL
func (v Value) special() bool { return (v.T == Real || v.T == Num) && !number.MatchString(v.V) }

func quoteText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func hexOf(s string) string { return hex.EncodeToString([]byte(s)) }

func unhex(s string) ([]byte, error) { return hex.DecodeString(s) }
