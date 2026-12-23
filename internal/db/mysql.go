package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/go-sql-driver/mysql"
)

type myEngine struct {
	pool     *sql.DB
	to       target
	maria    bool
	number   int    // 80403
	release  string // MySQL 8.4.3
	readOnly bool
}

func openMySQL(ctx context.Context, c config.Connection, readOnly bool) (engine, string, error) {
	to, err := targetOf(c, "3306")
	if err != nil {
		return nil, "", err
	}
	if to.database == "" {
		return nil, "", errors.New("name the database to open, such as mysql://user@host/shop")
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = to.user, to.password, to.database
	cfg.Net, cfg.Addr = "tcp", to.addr()
	if sock := to.params.Get("socket"); sock != "" {
		to.host = sock
	}
	if strings.HasPrefix(to.host, "/") {
		cfg.Net, cfg.Addr = "unix", to.host
	}
	cfg.ClientFoundRows = true // an update that changes nothing still found its row
	cfg.Timeout = 10 * time.Second
	cfg.Logger = quietLogger{}
	if cfg.TLSConfig, err = myTLS(to.params.Get("tls"), to.params.Get("sslmode"), to.params.Get("ssl-mode")); err != nil {
		return nil, "", err
	}
	open := func() (*sql.DB, error) {
		conn, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, errors.New("the MySQL connection settings can't be used: check the host, port and options")
		}
		return sql.OpenDB(conn), nil
	}
	e := &myEngine{to: to, readOnly: readOnly}
	probe, err := open()
	if err != nil {
		return nil, "", err
	}
	defer probe.Close()
	var version, mode, name string
	if err := probe.QueryRowContext(ctx, "SELECT VERSION(), @@sql_mode, DATABASE()").Scan(&version, &mode, &name); err != nil {
		return nil, "", to.connectError("MySQL", err)
	}
	e.maria = strings.Contains(strings.ToLower(version), "mariadb")
	e.number, e.release = myVersion(version, e.maria)
	// dbman writes literals in the default syntax, and wants bad values
	// refused rather than cut to fit
	cfg.Params = map[string]string{"sql_mode": "'" + myMode(mode) + "'"}
	if e.pool, err = open(); err != nil {
		return nil, "", err
	}
	e.pool.SetMaxOpenConns(5)
	e.pool.SetMaxIdleConns(2)
	e.pool.SetConnMaxIdleTime(time.Minute)
	if err := e.pool.PingContext(ctx); err != nil {
		e.pool.Close()
		return nil, "", to.connectError("MySQL", err)
	}
	return e, "mysql://" + strings.ToLower(to.addr()) + "/" + name, nil
}

type quietLogger struct{}

func (quietLogger) Print(...any) {}

func myTLS(modes ...string) (string, error) {
	for _, m := range modes {
		switch strings.ToLower(m) {
		case "":
			continue
		case "false", "disable", "disabled":
			return "false", nil
		case "true", "verify-ca", "verify-full", "verify_ca", "verify_identity":
			return "true", nil
		case "skip-verify", "require", "required":
			return "skip-verify", nil
		case "preferred", "prefer", "allow":
			return "preferred", nil
		}
		return "", fmt.Errorf("unknown TLS setting %q (use false, preferred, skip-verify or true)", m)
	}
	return "preferred", nil
}

func myVersion(s string, maria bool) (int, string) {
	product := "MySQL "
	if maria {
		product = "MariaDB "
		s = strings.TrimPrefix(s, "5.5.5-")
	}
	s, _, _ = strings.Cut(s, "-")
	n := 0
	parts := strings.Split(s, ".")
	for i := range 3 {
		v := 0
		if i < len(parts) {
			v, _ = strconv.Atoi(parts[i])
		}
		n = n*100 + v
	}
	return n, product + s
}

func myMode(mode string) string {
	keep := []string{}
	for _, m := range strings.Split(strings.ToUpper(mode), ",") {
		switch m {
		case "", "ANSI", "ANSI_QUOTES", "NO_BACKSLASH_ESCAPES", "PIPES_AS_CONCAT", "DB2", "MAXDB", "MSSQL", "ORACLE", "POSTGRESQL", "NO_AUTO_VALUE_ON_ZERO", "STRICT_TRANS_TABLES":
			continue
		}
		keep = append(keep, m)
	}
	return strings.Join(append(keep, "STRICT_TRANS_TABLES", "NO_AUTO_VALUE_ON_ZERO"), ",")
}

func (e *myEngine) close() { e.pool.Close() }

type mySession struct {
	e      *myEngine
	conn   *sql.Conn
	write  bool
	active bool
	dirty  bool
}

func (e *myEngine) begin(ctx context.Context, q string, write bool) (session, error) {
	conn, err := e.pool.Conn(ctx)
	if err != nil {
		return nil, e.to.connectError("MySQL", err)
	}
	s := &mySession{e: e, conn: conn, write: write, active: true}
	if _, err := conn.ExecContext(ctx, q); err != nil {
		s.rollback()
		return nil, err
	}
	return s, nil
}

func (e *myEngine) read(ctx context.Context) (session, error) {
	return e.begin(ctx, "START TRANSACTION READ ONLY", false)
}

func (e *myEngine) console(ctx context.Context) (session, error) {
	s, err := e.read(ctx)
	if err == nil {
		s.(*mySession).dirty = true
	}
	return s, err
}

func (e *myEngine) write(ctx context.Context) (session, error) {
	if e.readOnly {
		return nil, ErrReadOnly
	}
	s, err := e.begin(ctx, "START TRANSACTION", true)
	if err == nil {
		// the default is most of a minute. Not every MySQL lookalike has it.
		_, _ = s.(*mySession).conn.ExecContext(ctx, "SET SESSION innodb_lock_wait_timeout = 10")
	}
	return s, err
}

func (s *mySession) writes() bool { return s.write }

func (s *mySession) taint() { s.dirty = true }

// undoing lets a row with a date such as 0000-00-00 come back as it was. New
// ones are still refused, unless the server's own settings allow them.
func (s *mySession) undoing(ctx context.Context) error {
	s.dirty = true
	_, err := s.conn.ExecContext(ctx, "SET SESSION sql_mode = (SELECT REPLACE(REPLACE(@@sql_mode, 'NO_ZERO_IN_DATE', ''), 'NO_ZERO_DATE', ''))")
	return err
}

func (s *mySession) end() {
	if s.conn == nil {
		return
	}
	if s.dirty { // someone's SQL may have changed the connection's settings
		_ = s.conn.Raw(func(any) error { return errBadConn })
	}
	_ = s.conn.Close()
	s.conn = nil
}

func (s *mySession) commit(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, "COMMIT")
	s.active = false
	s.dirty = s.dirty || err != nil
	s.end()
	return err
}

func (s *mySession) rollback() {
	if s.conn == nil {
		return
	}
	if s.active {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := s.conn.ExecContext(cctx, "ROLLBACK")
		cancel()
		s.dirty = s.dirty || err != nil
		s.active = false
	}
	s.end()
}

func (s *mySession) exec(ctx context.Context, q string) (result, error) {
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "SET") {
		s.dirty = true
	}
	r, err := s.conn.ExecContext(ctx, q)
	if err != nil {
		return result{}, err
	}
	n, _ := r.RowsAffected()
	id, _ := r.LastInsertId()
	return result{affected: n, lastID: id}, nil
}

func (s *mySession) query(ctx context.Context, q string, head func([]ResultColumn), row func([]Value) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rows, err := s.conn.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	kinds := make([]string, len(types))
	cols := make([]ResultColumn, len(types))
	for i, t := range types {
		kinds[i] = strings.TrimPrefix(t.DatabaseTypeName(), "UNSIGNED ")
		cols[i] = ResultColumn{Name: t.Name(), Type: strings.ToLower(t.DatabaseTypeName()), Class: myClass(strings.ToLower(kinds[i]))}
	}
	if head != nil && len(cols) > 0 {
		head(cols)
	}
	into := make([]any, len(kinds))
	at := make([]any, len(kinds))
	for i := range into {
		at[i] = &into[i]
	}
	for rows.Next() {
		if err := rows.Scan(at...); err != nil {
			return err
		}
		vals := make([]Value, len(kinds))
		for i := range into {
			vals[i] = fromMy(kinds[i], into[i])
		}
		if err := row(vals); err != nil {
			if !errors.Is(err, errStop) { // nothing more will run here, so don't read what is left
				s.dirty = true
				cancel()
			}
			return err
		}
	}
	return rows.Err()
}

// limited is query for SQL that may return far more than is wanted
func (s *mySession) limited(ctx context.Context, st statement, n int, head func([]ResultColumn), row func([]Value) error) error {
	if _, err := s.conn.ExecContext(ctx, fmt.Sprintf("SET SESSION sql_select_limit = %d", n)); err == nil {
		defer s.conn.ExecContext(context.WithoutCancel(ctx), "SET SESSION sql_select_limit = DEFAULT")
	}
	return s.query(ctx, st.SQL, head, row)
}

func fromMy(kind string, v any) Value {
	switch v := v.(type) {
	case nil:
		return null()
	case int64:
		return intv(v)
	case float32:
		return Value{T: Real, V: withPoint(strconv.FormatFloat(float64(v), 'g', -1, 32))}
	case float64:
		return realv(v)
	case string:
		return text(v)
	case time.Time:
		return text(v.Format("2006-01-02 15:04:05.999999"))
	case []byte:
		switch kind {
		case "BIGINT", "INT", "MEDIUMINT", "SMALLINT", "TINYINT", "YEAR":
			return Value{T: Int, V: string(v)}
		case "DECIMAL":
			return Value{T: Num, V: string(v)}
		case "BIT":
			var n uint64
			for _, b := range v {
				n = n<<8 | uint64(b)
			}
			return Value{T: Int, V: strconv.FormatUint(n, 10)}
		case "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "GEOMETRY", "VECTOR":
			return blob(slices.Clone(v))
		}
		return text(string(v))
	}
	return text(fmt.Sprint(v))
}

func myClass(name string) string {
	switch {
	case strings.HasPrefix(name, "enum("):
		return ClassEnum
	case strings.HasPrefix(name, "enum"), strings.HasPrefix(name, "set"):
		return ClassText
	case strings.HasPrefix(name, "point"), strings.HasPrefix(name, "vector"):
		return ClassOther
	}
	return classOf(name)
}

func (e *myEngine) kind() string { return "mysql" }

func (e *myEngine) quote(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

func (e *myEngine) rel(t *Table) string { return e.quote(t.Name) }

func (e *myEngine) lock() string { return " FOR UPDATE" }

func (e *myEngine) expr(c *Column, exact bool) string {
	if exact && strings.HasPrefix(c.Type, "float") {
		// MySQL shortens a FLOAT to six digits; as a double it is exact
		return "(" + e.quote(c.Name) + " + 0e0)"
	}
	return e.quote(c.Name)
}

func (e *myEngine) compare(c *Column) string {
	if c.Class == ClassJSON {
		return "CAST(" + e.quote(c.Name) + " AS CHAR)"
	}
	return e.quote(c.Name)
}

func (e *myEngine) like(c *Column, pattern string) string {
	lit, _ := e.literal(text(pattern), nil)
	return "CAST(" + e.quote(c.Name) + " AS CHAR) COLLATE utf8mb4_general_ci LIKE " + lit + " ESCAPE '|'"
}

func (e *myEngine) types() []string {
	return []string{"VARCHAR(255)", "TEXT", "INT", "BIGINT", "BIGINT UNSIGNED", "DECIMAL(12,2)", "DOUBLE", "BOOLEAN", "DATETIME", "DATE", "JSON", "BLOB"}
}

var myEscape = strings.NewReplacer(`\`, `\\`, `'`, `''`, "\x00", `\0`, "\x1a", `\Z`)

func (e *myEngine) literal(v Value, c *Column) (string, error) {
	switch v.T {
	case Null:
		return "NULL", nil
	case Bool:
		return map[string]string{"true": "1", "false": "0"}[v.V], nil
	case Int:
		return literalNumber(v.V, c), nil
	case Num, Real:
		if v.special() {
			return "", errors.New("MySQL has no " + v.V)
		}
		if f, err := strconv.ParseFloat(v.V, 64); err == nil && f == 0 && math.Signbit(f) && v.T == Real {
			return "-0e0", nil
		}
		return literalNumber(v.V, c), nil
	case Text:
		return "'" + myEscape.Replace(v.V) + "'", nil
	case Bytes:
		return "", errors.New("this text isn't valid UTF-8, so MySQL won't take it")
	case Blob:
		return "X'" + hexOf(v.V) + "'", nil
	}
	return "", fmt.Errorf("unknown value type %q", v.T)
}

func (e *myEngine) version(context.Context, session) string { return e.release }

func (e *myEngine) size(ctx context.Context, s session) int64 {
	v, err := one(ctx, s, "SELECT CAST(coalesce(sum(DATA_LENGTH + INDEX_LENGTH), 0) AS CHAR) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()")
	if err != nil || len(v) == 0 {
		return 0
	}
	n, _ := toInt(v[0])
	return n
}

func (e *myEngine) explain(ctx context.Context, s session, q string) (string, error) {
	if !e.maria && e.number >= 80016 {
		if v, err := all(ctx, s, "EXPLAIN FORMAT=TREE "+q); err == nil && len(v) == 1 && !strings.Contains(v[0][0].V, "not executable") {
			return strings.TrimRight(v[0][0].V, "\n"), nil
		}
	}
	var lines [][]string
	err := s.query(ctx, "EXPLAIN "+q, func(c []ResultColumn) {
		var names []string
		for _, x := range c {
			names = append(names, x.Name)
		}
		lines = append(lines, names)
	}, func(v []Value) error {
		var vals []string
		for _, x := range v {
			vals = append(vals, x.Plain())
		}
		lines = append(lines, vals)
		return nil
	})
	return columns(lines), err
}

// columns lines text up in columns
func columns(lines [][]string) string {
	var widths []int
	for _, l := range lines {
		for i, s := range l {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], len([]rune(s)))
		}
	}
	var b strings.Builder
	for _, l := range lines {
		row := ""
		for i, s := range l {
			row += s + strings.Repeat(" ", widths[i]-len([]rune(s))+2)
		}
		b.WriteString(strings.TrimRight(row, " ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (e *myEngine) message(err error) error {
	var me *mysql.MySQLError
	if !errors.As(err, &me) {
		if err != nil && e.to.password != "" && strings.Contains(err.Error(), e.to.password) {
			return errors.New(e.to.hide(err.Error()))
		}
		return err
	}
	msg := me.Message
	switch me.Number {
	case 1451:
		msg = "other rows still point to this one"
	case 1452:
		msg = "a link between tables would break: a row points to one that doesn't exist"
	case 1205:
		msg = "someone else is changing the same rows: try again in a moment"
	case 1213:
		msg = "someone else was changing the same rows, so nothing was changed: try again"
	}
	return &serverError{msg, err}
}
