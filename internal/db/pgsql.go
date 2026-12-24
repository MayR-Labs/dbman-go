package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/config"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// identityAlways marks PostgreSQL columns that only take a value with
// OVERRIDING SYSTEM VALUE
const identityAlways = "identity always"

type pgEngine struct {
	pool     *pgxpool.Pool
	to       target
	number   int    // 170002
	release  string // 17.2
	schema   string // where unqualified names go
	readOnly bool
}

// pgVariables are what psql and other programs read from the environment, and
// the options they stand for
var pgVariables = map[string]string{
	"PGPASSFILE": "passfile", "PGSSLMODE": "sslmode", "PGSSLKEY": "sslkey", "PGSSLCERT": "sslcert",
	"PGSSLCERTMODE": "sslcertmode", "PGSSLROOTCERT": "sslrootcert", "PGSSLPASSWORD": "sslpassword", "PGSSLSNI": "sslsni",
	"PGSSLNEGOTIATION": "sslnegotiation", "PGCONNECT_TIMEOUT": "connect_timeout", "PGTARGETSESSIONATTRS": "target_session_attrs",
	"PGSERVICE": "service", "PGSERVICEFILE": "servicefile", "PGTZ": "timezone", "PGOPTIONS": "options",
	"PGMINPROTOCOLVERSION": "min_protocol_version", "PGMAXPROTOCOLVERSION": "max_protocol_version",
	"PGCHANNELBINDING": "channel_binding", "PGREQUIREAUTH": "require_auth",
}

// fill adds what the environment says and the address doesn't. The library
// only looks at this process's own, which isn't the terminal's.
func (t *target) fill(env func(string) (string, bool)) {
	if v, ok := env("PGUSER"); ok && t.user == "" && !t.params.Has("user") {
		t.user = v
	}
	if v, ok := env("PGDATABASE"); ok && t.database == "" && !t.params.Has("dbname") && !t.params.Has("database") {
		t.database = v
	}
	if v, ok := env("PGPASSWORD"); ok && t.password == "" && !t.params.Has("password") {
		t.password = v
	}
	for name, option := range pgVariables {
		if v, ok := env(name); ok && v != "" && !t.params.Has(option) {
			t.params.Set(option, v)
		}
	}
}

func openPgSQL(ctx context.Context, c config.Connection, readOnly bool, env func(string) (string, bool)) (engine, string, error) {
	to, err := targetOf(c, "5432")
	if err != nil {
		return nil, "", err
	}
	if env != nil {
		to.fill(env)
	}
	u := url.URL{Scheme: "postgres", Host: to.addr(), Path: "/" + to.database, RawQuery: to.params.Encode()}
	if to.user != "" {
		u.User = url.UserPassword(to.user, to.password)
	}
	if strings.HasPrefix(to.host, "/") {
		q := to.params
		q.Set("host", to.host)
		q.Set("port", to.port)
		u.Host, u.RawQuery = "", q.Encode()
	}
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, "", errors.New("the PostgreSQL connection settings can't be used: check the host, port and options")
	}
	cfg.MaxConns, cfg.MinConns = 5, 0
	cfg.MaxConnIdleTime = time.Minute
	cfg.ConnConfig.RuntimeParams["application_name"] = "dbman"
	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = 10 * time.Second
	}
	// the options may name another server than the address does
	to.host, to.port = cfg.ConnConfig.Host, strconv.Itoa(int(cfg.ConnConfig.Port))
	if cfg.ConnConfig.Database != "" {
		to.database = cfg.ConnConfig.Database
	}
	pool, err := pgxpool.NewWithConfig(context.WithoutCancel(ctx), cfg)
	if err != nil {
		return nil, "", to.connectError("PostgreSQL", err)
	}
	e := &pgEngine{pool: pool, to: to, readOnly: readOnly}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		pool.Close()
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			err = errors.New(pe.Message)
		}
		return nil, "", to.connectError("PostgreSQL", err)
	}
	s := &pgSession{e: e, conn: conn}
	defer s.end()
	v, err := one(ctx, s, "SELECT current_setting('server_version_num'), current_setting('server_version'), coalesce(current_schema(), ''), current_database()")
	if err != nil {
		pool.Close()
		return nil, "", e.message(err)
	}
	e.number, _ = strconv.Atoi(v[0].V)
	e.release, _, _ = strings.Cut(v[1].V, " ")
	e.schema = v[2].V
	if e.number < 110000 {
		pool.Close()
		return nil, "", fmt.Errorf("dbman needs PostgreSQL 11 or later; this is %s", e.release)
	}
	return e, "pgsql://" + strings.ToLower(to.addr()) + "/" + v[3].V, nil
}

func (e *pgEngine) close() { go e.pool.Close() } // waits for running queries, which end by themselves

type pgSession struct {
	e      *pgEngine
	conn   *pgxpool.Conn
	write  bool
	active bool // in a transaction
	dirty  bool // someone's SQL may have changed the connection's settings
}

// Settings that make every value arrive as exact text. They last for one
// transaction, so a connection pooler can't leak them or lose them.
const pgSettings = "; SET LOCAL extra_float_digits = 3; SET LOCAL standard_conforming_strings = on; SET LOCAL bytea_output = hex; SET LOCAL DateStyle = 'ISO, YMD'"

func (e *pgEngine) begin(ctx context.Context, sql string, write bool) (session, error) {
	conn, err := e.pool.Acquire(ctx)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			err = errors.New(pe.Message)
		}
		return nil, e.to.connectError("PostgreSQL", err)
	}
	s := &pgSession{e: e, conn: conn, write: write, active: true}
	if _, err := conn.Conn().PgConn().Exec(ctx, sql+pgSettings).ReadAll(); err != nil {
		s.rollback()
		return nil, err
	}
	return s, nil
}

func (e *pgEngine) read(ctx context.Context) (session, error) {
	return e.begin(ctx, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY", false)
}

func (e *pgEngine) console(ctx context.Context) (session, error) {
	s, err := e.read(ctx)
	if err == nil {
		s.(*pgSession).dirty = true
	}
	return s, err
}

func (e *pgEngine) write(ctx context.Context) (session, error) {
	if e.readOnly {
		return nil, ErrReadOnly
	}
	return e.begin(ctx, "BEGIN READ WRITE; SET LOCAL lock_timeout = '10s'", true)
}

func (s *pgSession) writes() bool { return s.write }

func (s *pgSession) taint() { s.dirty = true }

func (s *pgSession) end() {
	if s.conn == nil {
		return
	}
	if s.dirty {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.conn.Conn().Close(cctx) // the pool replaces it
		cancel()
	}
	s.conn.Release()
	s.conn = nil
}

func (s *pgSession) commit(ctx context.Context) error {
	r, err := s.conn.Conn().PgConn().Exec(ctx, "COMMIT").ReadAll()
	s.active = false
	if err == nil && (len(r) != 1 || r[0].CommandTag.String() != "COMMIT") {
		err = errors.New("PostgreSQL rolled the change back")
	}
	s.end()
	return err
}

func (s *pgSession) rollback() {
	if s.conn == nil {
		return
	}
	if s.active {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := s.conn.Conn().PgConn().Exec(cctx, "ROLLBACK").ReadAll()
		cancel()
		s.dirty = s.dirty || err != nil
		s.active = false
	}
	s.end()
}

func (s *pgSession) run(ctx context.Context, sql string) *pgconn.ResultReader {
	// ExecParams takes one statement only, and gives every value as text
	return s.conn.Conn().PgConn().ExecParams(ctx, sql, nil, nil, nil, nil)
}

func (s *pgSession) exec(ctx context.Context, sql string) (result, error) {
	if w := strings.ToUpper(strings.TrimSpace(sql)); strings.HasPrefix(w, "SET") || strings.HasPrefix(w, "RESET") || strings.HasPrefix(w, "DISCARD") {
		s.dirty = true
	}
	tag, err := s.run(ctx, sql).Close()
	return result{affected: tag.RowsAffected()}, err
}

func (s *pgSession) query(ctx context.Context, sql string, head func([]ResultColumn), row func([]Value) error) error {
	r := s.run(ctx, sql)
	fields := r.FieldDescriptions()
	oids := make([]uint32, len(fields))
	cols := make([]ResultColumn, len(fields))
	for i, f := range fields {
		oids[i] = f.DataTypeOID
		cols[i] = ResultColumn{Name: f.Name}
		if t, ok := s.conn.Conn().TypeMap().TypeForOID(f.DataTypeOID); ok {
			cols[i].Type = t.Name
			cols[i].Class = pgClass(t.Name)
		}
	}
	if head != nil && len(fields) > 0 {
		head(cols)
	}
	for r.NextRow() {
		vals := make([]Value, len(oids))
		for i, b := range r.Values() {
			vals[i] = fromPg(oids[i], b)
		}
		if err := row(vals); err != nil {
			if !errors.Is(err, errStop) { // nothing more will run here, so don't read what is left
				cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = s.conn.Conn().PgConn().CancelRequest(cctx)
				cancel()
			}
			_, _ = r.Close()
			return err
		}
	}
	_, err := r.Close()
	return err
}

// limited is query for SQL that may return far more than is wanted
func (s *pgSession) limited(ctx context.Context, st statement, n int, head func([]ResultColumn), row func([]Value) error) error {
	switch st.first() {
	case "SELECT", "VALUES", "TABLE", "WITH":
		if st.writesData() || st.has("INTO") {
			break
		}
		if _, err := s.exec(ctx, "DECLARE dbman_rows NO SCROLL CURSOR FOR "+st.SQL); err != nil {
			return err
		}
		if err := s.query(ctx, fmt.Sprintf("FETCH FORWARD %d FROM dbman_rows", n), head, row); err != nil && !errors.Is(err, errStop) {
			return err
		}
		_, err := s.exec(ctx, "CLOSE dbman_rows")
		return err
	}
	return s.query(ctx, st.SQL, head, row)
}

func fromPg(oid uint32, b []byte) Value {
	if b == nil {
		return null()
	}
	s := string(b)
	switch oid {
	case pgtype.BoolOID:
		return boolv(s == "t")
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.OIDOID:
		return Value{T: Int, V: s}
	case pgtype.NumericOID:
		return Value{T: Num, V: s}
	case pgtype.Float4OID, pgtype.Float8OID:
		return Value{T: Real, V: s}
	case pgtype.ByteaOID:
		if raw, err := unhex(strings.TrimPrefix(s, `\x`)); err == nil {
			return blob(raw)
		}
	}
	return text(s)
}

func pgClass(name string) string {
	switch {
	case strings.HasSuffix(name, "[]") || strings.HasPrefix(name, "_"):
		return ClassOther
	case strings.HasPrefix(name, "bit"), name == "varbit", strings.HasPrefix(name, "interval"), name == "oid", strings.HasSuffix(name, "range"):
		return ClassOther
	case name == "name", name == "citext", name == "xml", name == "bpchar":
		return ClassText
	}
	return classOf(name)
}

func (e *pgEngine) kind() string { return "pgsql" }

func (e *pgEngine) quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (e *pgEngine) rel(t *Table) string {
	if t.schema == "" || t.schema == e.schema {
		return e.quote(t.rel0())
	}
	return e.quote(t.schema) + "." + e.quote(t.rel)
}

func (e *pgEngine) lock() string { return " FOR UPDATE" }

func (e *pgEngine) expr(c *Column, _ bool) string { return e.quote(c.Name) }

// compare is the column as filters and sorting use it. Some types have no
// order of their own.
func (e *pgEngine) compare(c *Column) string {
	switch c.Type {
	case "json", "jsonb", "xml", "point", "line", "lseg", "box", "path", "polygon", "circle":
		return e.quote(c.Name) + "::text"
	}
	return e.quote(c.Name)
}

func (e *pgEngine) like(c *Column, pattern string) string {
	return e.quote(c.Name) + "::text ILIKE " + quoteText(pattern) + " ESCAPE '|'"
}

func (e *pgEngine) types() []string {
	return []string{"text", "varchar(255)", "integer", "bigint", "numeric(12,2)", "double precision", "boolean", "timestamptz", "date", "uuid", "jsonb", "bytea"}
}

func (e *pgEngine) literal(v Value, c *Column) (string, error) {
	switch v.T {
	case Null:
		return "NULL", nil
	case Bool:
		return strings.ToUpper(v.V), nil
	case Int:
		if c != nil && c.Class == ClassBool && (v.V == "0" || v.V == "1") {
			return map[string]string{"0": "FALSE", "1": "TRUE"}[v.V], nil
		}
		return literalNumber(v.V, c), nil
	case Num, Real:
		if f, err := strconv.ParseFloat(v.V, 64); v.special() || err == nil && f == 0 && math.Signbit(f) {
			return quoteText(v.V), nil // a bare -0 loses its sign
		}
		return literalNumber(v.V, c), nil
	case Text:
		if strings.IndexByte(v.V, 0) >= 0 {
			return "", errors.New("PostgreSQL text can't hold a zero byte")
		}
		return quoteText(v.V), nil
	case Bytes:
		return "", errors.New("this text isn't valid UTF-8, so PostgreSQL won't take it")
	case Blob:
		return `'\x` + hexOf(v.V) + `'::bytea`, nil
	}
	return "", fmt.Errorf("unknown value type %q", v.T)
}

func (e *pgEngine) version(context.Context, session) string { return "PostgreSQL " + e.release }

func (e *pgEngine) size(ctx context.Context, s session) int64 {
	v, err := one(ctx, s, "SELECT pg_database_size(current_database())")
	if err != nil {
		return 0
	}
	n, _ := toInt(v[0])
	return n
}

func (e *pgEngine) explain(ctx context.Context, s session, q string) (string, error) {
	rows, err := all(ctx, s, "EXPLAIN "+q)
	if err != nil {
		return "", err
	}
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = r[0].V
	}
	return strings.Join(lines, "\n"), nil
}

func (e *pgEngine) message(err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) {
		if err != nil && e.to.password != "" && strings.Contains(err.Error(), e.to.password) {
			return errors.New(e.to.hide(err.Error()))
		}
		return err
	}
	msg := pe.Message
	switch pe.Code {
	case "55P03":
		msg = "someone else is changing the same rows or table: try again in a moment"
	case "25006":
		msg = "this only reads: " + msg
	}
	if pe.Detail != "" {
		msg += ". " + strings.TrimSuffix(pe.Detail, ".")
	}
	if pe.Hint != "" {
		msg += ". " + strings.TrimSuffix(pe.Hint, ".")
	}
	return &serverError{msg, err}
}

// serverError shows a readable message and keeps the driver's error
type serverError struct {
	msg string
	err error
}

func (e *serverError) Error() string { return e.msg }
func (e *serverError) Unwrap() error { return e.err }
