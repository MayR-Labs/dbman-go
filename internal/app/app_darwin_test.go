package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Windows need the first thread, so their test runs this program once more
func TestMain(m *testing.M) {
	at := os.Getenv("APP_TEST_LINK")
	if at == "" {
		os.Exit(m.Run())
	}
	tell := func(what string) {
		res, err := http.Post(at+"/said", "text/plain", strings.NewReader(what))
		if err == nil {
			res.Body.Close()
		}
	}
	where = func(name string) string { return filepath.Join(os.Getenv("HOME"), name) }
	chosen := false
	choose = func() string {
		if !chosen {
			chosen = true
			return "/some/folder/"
		}
		go func() { // the page wants to end: do that the way the Dock does, or by the menu
			to, what := send(class("NSApplication"), "sharedApplication"), os.Getenv("APP_TEST_END")
			if what != "terminate:" {
				to = send(to, "delegate")
			}
			send(to, "performSelectorOnMainThread:withObject:waitUntilDone:", sel(what), id(0), false)
		}()
		return ""
	}
	answers := strings.Split(os.Getenv("APP_TEST_ANSWERS"), "")
	ask = func(title, message, button, _ string) bool {
		tell(title + " " + message)
		yes := answers[0] == "y"
		answers = answers[1:]
		return yes
	}
	asked := "/p/one/"
	err := Run(Host{
		Link: func(path string, first bool) (Page, error) {
			p := Page{Path: path}
			if path == "" {
				p.Path, p.Asked = asked, true
			}
			p.Link = at + p.Path + "#code=1"
			return p, nil
		},
		Stop: func() error { tell("stopped"); return nil },
	})
	fmt.Println(err)
	os.Exit(1)
}

func compile(t *testing.T, dir, prints string) string {
	t.Helper()
	at := filepath.Join(dir, "dbman")
	from := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(from, []byte("package main\nfunc main() { print(\""+prints+"\") }"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", at, from).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return at
}

func TestBuild(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	program, at := compile(t, t.TempDir(), "one"), filepath.Join(h, "Applications", "dbman.app")
	if err := build(program, at, "v1.2.3-0.2026+dirty"); err != nil {
		t.Fatal(err)
	}
	if Find() != at {
		t.Errorf("found %q", Find())
	}
	if out, err := exec.Command("codesign", "--verify", "--strict", at).CombinedOutput(); err != nil {
		t.Errorf("macOS says: %s", out)
	}
	if out, err := exec.Command("plutil", "-extract", "CFBundleVersion", "raw", filepath.Join(at, "Contents/Info.plist")).Output(); err != nil || strings.TrimSpace(string(out)) != "1.2.3" {
		t.Errorf("version %s %v", out, err)
	}
	if stale(at) != "" {
		t.Error("a new app is old already")
	}

	compile(t, filepath.Dir(program), "another") // an update
	if stale(at) != program {
		t.Error("the update wasn't noticed")
	}
	if err := build(program, at, "dev"); err != nil {
		t.Fatal(err)
	}
	if out, _ := exec.Command(filepath.Join(at, inside)).CombinedOutput(); string(out) != "another" || stale(at) != "" {
		t.Errorf("not updated: %s", out)
	}
	if left, _ := os.ReadDir(filepath.Dir(at)); len(left) != 1 {
		t.Errorf("something was left behind: %v", left)
	}

	os.Remove(program)
	if stale(at) != "" {
		t.Error("it can't be made again from a program that is gone")
	}
	if was, err := Remove(); err != nil || was != at || Find() != "" {
		t.Errorf("%s %v", was, err)
	}
}

func TestSomeoneElses(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	other := filepath.Join(h, "Applications", "dbman.app", "Contents")
	if err := write(filepath.Join(other, "Info.plist"), []byte("<string>com.example.other</string>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if Find() != "" {
		t.Skip("this Mac has the app")
	}
	if _, err := Install("v1.0.0"); err == nil {
		t.Error("it replaced another app")
	}
}

func TestLeads(t *testing.T) {
	for address, want := range map[string]bool{
		"http://localhost:4050/#x": false, "about:blank": false, "blob:http://localhost:4050/1": false,
		"http://localhost:4051/": true, "http://localhost/": true, "https://localhost:4050/": true, "https://example.com": true, "file:///etc/passwd": true, "mailto:a@b.c": true,
	} {
		if leads(address, "localhost:4050") != want {
			t.Errorf("%s: %v", address, !want)
		}
	}
}

const page = `<!doctype html><title>PATH</title><script>
const app = (what) => webkit.messageHandlers.dbman.postMessage(what)
const say = (what) => fetch('/said', { method: 'POST', body: what })
const wait = (n) => new Promise((r) => setTimeout(r, n))
addEventListener('dbman', async ({ detail }) => {
  if (detail !== 'leave') return say(location.pathname + ' ' + detail)
  await app('left')
})
addEventListener('load', async () => {
  await say(location.pathname + location.hash)
  if (location.pathname === '/p/one/') one()
  else {
    await app('unsaved 1 two')
    CLOSES
  }
})
SCRIPT</script>`

// One window opens another, and each knows about the other. Unsaved changes
// are asked about, and a file is saved.
const script = `
async function one() {
  if (sessionStorage.been) return say('left with ' + sessionStorage.been)
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob(['the new rows']))
  a.download = 'rows.csv'
  a.click()
  await say('chose ' + await app('choose'))
  await say('started ' + await app('start'))
  await say('nowhere ' + await app('show /p/two/'))
  open(location.origin + '/p/two/#x', '_blank', 'popup')
  while (await app('show /p/two/') !== 'shown') await wait(20)
  await app('unsaved 3 one')
  history.pushState(null, '', '#screen')
  sessionStorage.been = 'yes'
  location.href = '/p/three/' // the answer is no
  await wait(300)
  await say('still here')
  END
}`

func TestWindows(t *testing.T) {
	link := "http://localhost:PORT"
	begin := []string{"/p/one/#code=1", "chose /some/folder/", "started " + link + "/p/one/#code=1", "nowhere ", "/p/two/#x",
		"Leave with unsaved changes? 3 changes in one aren’t saved. If you go on, they are lost.", "still here"}
	quit := "Quit with unsaved changes? 4 changes in one and two aren’t saved. If you go on, they are lost."
	t.Run("quit", func(t *testing.T) { windows(t, "terminate:", "nny", append(begin, quit, quit)...) })
	t.Run("stop", func(t *testing.T) { windows(t, "dbmanStop:", "nny", append(begin, quit, quit, "stopped")...) })
	// Closing the windows one by one ends the app too
	t.Run("close", func(t *testing.T) {
		windows(t, "", "nyy", append(begin, "Close with unsaved changes? 3 changes in one aren’t saved. If you go on, they are lost.",
			"Close with unsaved changes? A change in two isn’t saved. If you go on, it is lost.")...)
	})
}

func windows(t *testing.T, how, answers string, wants ...string) {
	t.Parallel()
	said := make(chan string, 99)
	end, closes := "await app('choose'); await wait(500); await app('choose')", ""
	if how == "" {
		end, closes = "await app('close')", "while (await app('show /p/one/') === 'shown') await wait(100); await app('close')"
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			said <- string(b)
			return
		}
		fmt.Fprint(w, strings.NewReplacer("PATH", r.URL.Path, "CLOSES", closes, "SCRIPT", strings.Replace(script, "END", end, 1)).Replace(page))
	}))
	defer s.Close()
	link := strings.Replace(s.URL, "127.0.0.1", "localhost", 1)
	exe, _ := os.Executable()
	c := exec.Command(exe)
	h := t.TempDir() // WebKit keeps things by the name of the program
	if err := os.WriteFile(filepath.Join(h, "rows.csv"), []byte("the old rows, which were longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Env = append(os.Environ(), "APP_TEST_LINK="+link, "APP_TEST_ANSWERS="+answers, "APP_TEST_END="+how, "HOME="+h, "CFFIXED_USER_HOME="+h)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	limit := time.After(30 * time.Second)
	for _, want := range wants {
		want = strings.Replace(want, "http://localhost:PORT", link, 1)
		select {
		case got := <-said:
			if got != want {
				t.Errorf("%q, not %q", got, want)
			}
		case err := <-ended:
			t.Fatalf("the app ended before %q: %v", want, err)
		case <-limit:
			c.Process.Kill()
			t.Fatalf("it didn't say %q", want)
		}
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
		if b, err := os.ReadFile(filepath.Join(h, "rows.csv")); err != nil || string(b) != "the new rows" {
			t.Errorf("the file has %q, %v", b, err)
		}
	case <-limit:
		c.Process.Kill()
		t.Error("the app didn't end")
	}
}
