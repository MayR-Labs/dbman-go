package db

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/MayR-Labs/dbman-go/internal/config"
)

// target is where a server connection goes, from a URL or separate fields
type target struct {
	host, port, user, password, database string
	params                               url.Values
}

func targetOf(c config.Connection, port string) (target, error) {
	t := target{host: c.Host, port: c.Port, user: c.User, password: c.Password, database: c.Database, params: url.Values{}}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || config.OddURL(c.URL) {
			// the error would repeat the URL, and so the password
			return t, errors.New("the database URL can't be read. Characters such as @ # / : % in a password have to be written as %40 %23 %2F %3A %25")
		}
		t.host, t.port, t.user, t.database, t.params = u.Hostname(), u.Port(), u.User.Username(), strings.TrimPrefix(u.Path, "/"), u.Query()
		t.password, _ = u.User.Password()
	}
	if t.host == "" {
		t.host = "127.0.0.1"
	}
	if t.port == "" {
		t.port = port
	}
	return t, nil
}

func (t target) addr() string {
	if strings.HasPrefix(t.host, "/") {
		return t.host // a socket
	}
	return net.JoinHostPort(t.host, t.port)
}

// connectError explains a failed connection without repeating the password
func (t target) connectError(product string, err error) error {
	msg := err.Error()
	var op *net.OpError
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		msg = "there is no server named " + t.host
	case errors.Is(err, os.ErrDeadlineExceeded) || strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "i/o timeout"):
		msg = "it doesn't answer"
	case errors.As(err, &op) && op.Err != nil:
		msg = op.Err.Error()
		if strings.Contains(msg, "refused") {
			msg = "nothing is listening there. Is " + product + " running?"
		}
	}
	return errors.New("can't connect to " + product + " at " + t.addr() + ": " + t.hide(msg))
}

func (t target) hide(s string) string {
	if t.password == "" {
		return s
	}
	for _, p := range []string{t.password, url.QueryEscape(t.password), url.PathEscape(t.password)} {
		s = strings.ReplaceAll(s, p, "••••")
	}
	return s
}

// literalNumber writes a number for column c, quoted unless the column holds
// numbers: comparing text with a bare number gives surprising matches
func literalNumber(v string, c *Column) string {
	if c == nil || c.Class == ClassInt || c.Class == ClassNum || c.Class == ClassAny || c.Class == ClassBool {
		return v
	}
	return quoteText(v)
}
