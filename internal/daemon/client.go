package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/server"
	"github.com/MayR-Labs/dbman-go/internal/shell"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Client talks to the running daemon
type Client struct {
	Instance
	http *http.Client
}

func client(in Instance) *Client {
	return &Client{Instance: in, http: &http.Client{
		Timeout:   time.Minute, // opening a project connects to its databases,
		Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext},
	}}
}

// Find returns the running daemon, or nil when there is none
func Find(ctx context.Context) (*Client, error) {
	dir, err := home()
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(10 * time.Second); ; {
		in, err := running(dir)
		if err == nil {
			if in == nil {
				return nil, nil
			}
			return client(*in), nil
		}
		if !errors.Is(err, ErrStarting) || time.Now().After(end) {
			return nil, err
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
	}
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(40 * time.Millisecond):
		return nil
	}
}

// Start starts a daemon and waits until it answers. When two start at once,
// one gives way and both callers end up with the other. The caller whose daemon
// gives way waits for that, or it could still come up after a `dbman stop`.
func Start(ctx context.Context, port int) (*Client, error) {
	dir, err := home()
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, LogFile)
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		_ = os.Remove(path)
	}
	logs, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer logs.Close()
	from, _ := logs.Seek(0, io.SeekEnd)
	c := exec.Command(self, "daemon", "--port", strconv.Itoa(port))
	c.Dir = dir // so it doesn't hold on to the folder it was started in
	c.Env = append(shell.Basic(os.Environ()), state.HomeEnv+"="+dir)
	c.Stdout, c.Stderr = logs, logs
	detach(c)
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("can't start in the background: %w", err)
	}
	ended := make(chan struct{})
	go func() { _ = c.Wait(); close(ended) }()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		in, err := running(dir)
		if err != nil && !errors.Is(err, ErrStarting) {
			return nil, err
		}
		if in != nil && in.PID == c.Process.Pid {
			return client(*in), nil
		}
		if err := pause(ctx); err != nil {
			return nil, err
		}
		select {
		case <-ended:
			if in, _ := running(dir); in != nil { // another one was faster
				return client(*in), nil
			}
			b, _ := os.ReadFile(path)
			return nil, fmt.Errorf("dbman didn't start:\n%s", strings.TrimSpace(string(b[min(int(from), len(b)):])))
		default:
		}
	}
	return nil, fmt.Errorf("dbman didn't start in time. Its log is %s", path)
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:"+strconv.Itoa(c.Port)+path, body)
	if err != nil {
		return err
	}
	req.Header.Set(server.TokenHeader, c.Token)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("dbman is running (process %d) but doesn't answer: %w", c.PID, err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		var e struct{ Message string }
		_ = json.NewDecoder(res.Body).Decode(&e)
		if e.Message == "" {
			e.Message = res.Status
		}
		return errors.New(e.Message)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// Status asks how it is doing
func (c *Client) Status(ctx context.Context) (s server.Status, err error) {
	err = c.call(ctx, http.MethodGet, "/api/status", nil, &s)
	return s, err
}

// Open opens a project
func (c *Client) Open(ctx context.Context, r server.Request) (o server.Opened, err error) {
	err = c.call(ctx, http.MethodPost, "/api/open", r, &o)
	return o, err
}

// Link asks for a link to a page. With an empty path it is the one that a
// terminal asked for just now, or the home screen.
func (c *Client) Link(ctx context.Context, path string) (l server.Linked, err error) {
	err = c.call(ctx, http.MethodPost, "/api/link", map[string]any{"path": path}, &l)
	return l, err
}

// Ask is Link for a terminal: the Mac app shows that page when it opens next
func (c *Client) Ask(ctx context.Context, path string) (l server.Linked, err error) {
	err = c.call(ctx, http.MethodPost, "/api/link", map[string]any{"path": path, "ask": true}, &l)
	return l, err
}

// Stop ends the daemon and waits until it is gone. One that doesn't answer is
// made to end. stay means that another one takes its place at once, so that its
// open pages go on.
func (c *Client) Stop(ctx context.Context, stay bool) (s server.Status, err error) {
	dir, err := home()
	if err != nil {
		return s, err
	}
	asked := c.call(ctx, http.MethodPost, "/api/stop", map[string]bool{"stay": stay}, &s)
	forced := asked != nil
	if forced {
		c.kill()
	}
	for end := time.Now().Add(12 * time.Second); ; {
		in, err := running(dir)
		if err == nil && (in == nil || in.PID != c.PID) {
			return s, nil
		}
		if time.Now().After(end) {
			if forced {
				return s, fmt.Errorf("can't stop process %d", c.PID)
			}
			forced = true
			c.kill()
			end = time.Now().Add(3 * time.Second)
		}
		if err := pause(ctx); err != nil {
			return s, err
		}
	}
}

// kill is safe because the lock proved that this process is the daemon
func (c *Client) kill() {
	if p, err := os.FindProcess(c.PID); err == nil {
		_ = p.Kill()
	}
}
