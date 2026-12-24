package app

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The windows are macOS's own web views. This calls AppKit and WebKit without
// a C compiler, so dbman can still be built for every system on any other.

// A Mac only lets the first thread talk to it as an app
func init() { runtime.LockOSThread() }

type (
	id    = objc.ID
	block = objc.Block
	point struct{ X, Y float64 }
	size  struct{ W, H float64 }
	rect  struct {
		Origin point
		Size   size
	}
)

var selectors sync.Map

func sel(name string) objc.SEL {
	if s, ok := selectors.Load(name); ok {
		return s.(objc.SEL)
	}
	s := objc.RegisterName(name)
	selectors.Store(name, s)
	return s
}

func class(name string) id                 { return id(objc.GetClass(name)) }
func send(to id, name string, a ...any) id { return to.Send(sel(name), a...) }
func yes(to id, name string, a ...any) bool {
	return objc.Send[bool](to, sel(name), a...)
}
func object(name string) id { return send(send(class(name), "alloc"), "init") }
func text(s string) id      { return send(class("NSString"), "stringWithUTF8String:", s) }

func fromText(s id) string {
	if s == 0 {
		return ""
	}
	return objc.Send[string](s, sel("UTF8String"))
}

// call runs a block that WebKit gave us. purego only runs its own. In a block,
// the function comes after its class and flags, which are 16 bytes.
func call(b block, args ...uintptr) {
	fn := (*(**[3]uintptr)(unsafe.Pointer(&b)))[2]
	purego.SyscallN(fn, append([]uintptr{uintptr(b)}, args...)...)
}

// What AppKit and WebKit call these
const (
	cancel, allow, keep   = 0, 1, 2 // keep makes a file of it
	okButton, firstButton = 1, 1000
	reloading             = 3

	command, option, shift, control = 1 << 20, 1 << 19, 1 << 17, 1 << 18
)

const waitingPage = `<!doctype html><meta name="color-scheme" content="light dark"><style>
html{height:100%;display:grid;place-items:center;font:15px -apple-system;color:GrayText}</style><p>Starting dbman…</p>`

// file is something a page saves. It is kept aside until all of it is there,
// so that a file it replaces isn't lost to one that failed.
type file struct{ temp, to string }

// win is a window, which shows a project or the home screen
type win struct {
	window, view id

	wants   string // the page it waits for, until that is loaded
	loaded  bool   // the page is dbman's, and not the one to wait with
	unsaved int    // changes on its page
	project string // whose changes they are

	settled func()      // what goes on when the page has finished
	limit   *time.Timer // for a page that doesn't answer
}

type mac struct {
	Host
	app, delegate id

	wins              []*win
	at                string      // host and port of dbman
	files             map[id]file // what is being saved
	leaving, stopping bool

	mu   sync.Mutex
	jobs []func()
}

// Run shows the windows. It only returns if there is a mistake, because the app
// ends with its last window. dbman itself goes on in the background.
func Run(h Host) error {
	refresh()
	for _, name := range []string{"Cocoa", "WebKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return err
		}
	}
	send(class("NSAutoreleasePool"), "new")
	m := &mac{Host: h, files: map[id]file{}, app: send(class("NSApplication"), "sharedApplication")}
	send(m.app, "setActivationPolicy:", 0) // a normal app, with a place in the Dock
	if err := m.newDelegate(); err != nil {
		return err
	}
	send(m.app, "setDelegate:", m.delegate)
	m.menu()
	m.fill(m.open(0), "", true)
	send(m.app, "activateIgnoringOtherApps:", true)
	send(m.app, "run")
	return nil
}

// later runs f on the first thread
func (m *mac) later(f func()) {
	m.mu.Lock()
	m.jobs = append(m.jobs, f)
	m.mu.Unlock()
	send(m.delegate, "performSelectorOnMainThread:withObject:waitUntilDone:", sel("dbmanJobs:"), id(0), false)
}

// work takes one job at a time: a job that shows a message ends only when that
// is answered, and the others go on meanwhile
func (m *mac) work() {
	for {
		m.mu.Lock()
		if len(m.jobs) == 0 {
			m.mu.Unlock()
			return
		}
		f := m.jobs[0]
		m.jobs = m.jobs[1:]
		m.mu.Unlock()
		f()
	}
}

// ---------- windows ----------

// open makes a window. A page that opens one brings its config.
func (m *mac) open(config id) *win {
	if config == 0 {
		config = object("WKWebViewConfiguration")
		send(send(config, "userContentController"), "addScriptMessageHandlerWithReply:contentWorld:name:",
			m.delegate, send(class("WKContentWorld"), "pageWorld"), text("dbman"))
	}
	before := m.front()
	frame := rect{Size: size{1280, 800}}
	const titled, closable, small, resizable = 1, 2, 4, 8
	w := &win{}
	w.window = send(send(class("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:", frame, titled|closable|small|resizable, 2, false)
	send(w.window, "setReleasedWhenClosed:", false)
	send(w.window, "setTitle:", text(Name))
	send(w.window, "setContentMinSize:", size{480, 360})
	send(w.window, "setTabbingMode:", 2) // no tabs of macOS
	send(w.window, "setDelegate:", m.delegate)
	w.view = send(send(class("WKWebView"), "alloc"), "initWithFrame:configuration:", frame, config)
	send(w.view, "setUIDelegate:", m.delegate)
	send(w.view, "setNavigationDelegate:", m.delegate)
	send(w.view, "addObserver:forKeyPath:options:context:", m.delegate, text("title"), 1, uintptr(0))
	send(w.window, "setContentView:", w.view)
	// It comes back where the last one was. macOS lets one window at a time
	// keep its place under a name.
	if !yes(w.window, "setFrameUsingName:", text("main")) {
		send(w.window, "center")
	}
	send(w.window, "setFrameAutosaveName:", text("main"))
	if before != nil {
		next := objc.Send[point](before.window, sel("cascadeTopLeftFromPoint:"), point{})
		objc.Send[point](w.window, sel("cascadeTopLeftFromPoint:"), next)
	}
	m.wins = append(m.wins, w)
	send(w.window, "makeKeyAndOrderFront:", id(0))
	return w
}

// shut takes a window away. The app ends with the last one.
func (m *mac) shut(w *win) {
	i := slices.Index(m.wins, w)
	if i < 0 {
		return
	}
	m.wins = slices.Delete(m.wins, i, i+1)
	send(w.view, "removeObserver:forKeyPath:", m.delegate, text("title"))
	send(w.view, "setNavigationDelegate:", id(0))
	send(w.view, "setUIDelegate:", id(0))
	send(w.window, "setDelegate:", id(0))
	send(w.window, "close")
	send(w.view, "autorelease")
	send(w.window, "autorelease")
	if len(m.wins) == 0 {
		m.quit()
	}
}

// front is the window that menus are about
func (m *mac) front() *win {
	for _, is := range []string{"isKeyWindow", "isMainWindow"} {
		for _, w := range m.wins {
			if yes(w.window, is) {
				return w
			}
		}
	}
	if n := len(m.wins); n > 0 {
		return m.wins[n-1]
	}
	return nil
}

func (m *mac) of(view id) *win {
	for _, w := range m.wins {
		if w.view == view || w.window == view {
			return w
		}
	}
	return nil
}

// address is what a window shows now
func (w *win) address() *url.URL {
	if u, err := url.Parse(fromText(send(send(w.view, "URL"), "absoluteString"))); err == nil && w.loaded {
		return u
	}
	return &url.URL{}
}

func (w *win) path() string {
	if w.wants != "" {
		return w.wants
	}
	return w.address().Path
}

// showing finds the window that has a page
func (m *mac) showing(path string, but *win) *win {
	for _, w := range m.wins {
		if w != but && w.path() == path {
			return w
		}
	}
	return nil
}

func (m *mac) focus(w *win) {
	send(m.app, "activateIgnoringOtherApps:", true)
	send(w.window, "makeKeyAndOrderFront:", id(0)) // also out of the Dock
}

// fill shows a page in a window, and starts dbman when needed
func (m *mac) fill(w *win, path string, first bool) {
	place := ""
	if path != "" && w.address().Path == path {
		place = w.address().Fragment // the same screen again
	}
	w.wants = path
	if !w.loaded {
		send(w.view, "loadHTMLString:baseURL:", text(waitingPage), id(0))
	}
	go func() {
		p, err := m.Link(path, first)
		m.later(func() {
			if !slices.Contains(m.wins, w) {
				return
			}
			if err == nil {
				m.load(w, p, place)
			} else if m.ask("dbman can’t start", err.Error(), "Try Again", "Close") {
				m.fill(w, path, first)
			} else {
				m.shut(w)
			}
		})
	}()
}

func (m *mac) load(w *win, p Page, place string) {
	if u, err := url.Parse(p.Link); err == nil {
		m.at = u.Host
	}
	if place != "" {
		p.Link += "&" + place
	}
	w.wants, w.loaded = p.Path, true
	send(w.view, "loadRequest:", send(class("NSURLRequest"), "requestWithURL:", send(class("NSURL"), "URLWithString:", text(p.Link))))
}

// wanted shows what a terminal asked for, when the app is opened again
func (m *mac) wanted() {
	go func() {
		p, err := m.Link("", false)
		m.later(func() {
			if err != nil {
				m.ask("dbman can’t start", err.Error(), "OK", "")
				return
			}
			for _, w := range m.wins {
				w.tell("back") // dbman may have been stopped meanwhile
			}
			if !p.Asked {
				return
			}
			w := m.showing(p.Path, nil)
			if w == nil {
				if w = m.showing("/", nil); w == nil {
					w = m.open(0)
				}
				m.load(w, p, "")
			}
			m.focus(w)
		})
	}()
}

// ---------- menus ----------

type item struct {
	title, action, key string
	with               int // modifier keys, besides Command
}

func (m *mac) menu() {
	bar := object("NSMenu")
	add := func(title string, items ...item) id {
		menu := send(send(class("NSMenu"), "alloc"), "initWithTitle:", text(title))
		for _, i := range items {
			if i.title == "" {
				send(menu, "addItem:", send(class("NSMenuItem"), "separatorItem"))
				continue
			}
			x := send(menu, "addItemWithTitle:action:keyEquivalent:", text(i.title), sel(i.action), text(i.key))
			if i.with != 0 {
				send(x, "setKeyEquivalentModifierMask:", command|i.with)
			}
		}
		top := object("NSMenuItem")
		send(top, "setSubmenu:", menu)
		send(bar, "addItem:", top)
		return menu
	}
	line := item{}
	add(Name, item{"About dbman", "orderFrontStandardAboutPanel:", "", 0}, line, item{"Settings…", "dbmanSettings:", ",", 0}, line,
		item{"Hide dbman", "hide:", "h", 0}, item{"Hide Others", "hideOtherApplications:", "h", option}, line,
		item{"Stop dbman and Quit", "dbmanStop:", "q", option}, item{"Quit dbman", "dbmanQuit:", "q", 0})
	add("File", item{"New Window", "dbmanWindow:", "n", 0}, item{"New Query", "dbmanQuery:", "t", 0}, item{"Open Project…", "dbmanOpen:", "o", 0}, line,
		item{"Close Tab", "dbmanClose:", "w", 0}, item{"Close Window", "performClose:", "w", shift})
	add("Edit", item{"Undo", "undo:", "z", 0}, item{"Redo", "redo:", "z", shift}, line,
		item{"Cut", "cut:", "x", 0}, item{"Copy", "copy:", "c", 0}, item{"Paste", "paste:", "v", 0}, item{"Select All", "selectAll:", "a", 0})
	add("View", item{"Go to Table…", "dbmanPalette:", "k", 0}, item{"Projects", "dbmanHome:", "", 0}, line,
		item{"Back", "dbmanBack:", "[", 0}, item{"Forward", "dbmanForward:", "]", 0}, line,
		item{"Actual Size", "dbmanActual:", "0", 0}, item{"Zoom In", "dbmanLarger:", "+", 0}, item{"Zoom Out", "dbmanSmaller:", "-", 0}, line,
		item{"Reload", "dbmanReload:", "r", 0}, line, item{"Enter Full Screen", "toggleFullScreen:", "f", control})
	windows := add("Window", item{"Minimize", "performMiniaturize:", "m", 0}, item{"Zoom", "performZoom:", "", 0})
	send(m.app, "setMainMenu:", bar)
	send(m.app, "setWindowsMenu:", windows)
}

// ask shows a message, and tells whether the person chose the first button
var ask = func(title, message, button, other string) bool {
	alert := object("NSAlert")
	send(alert, "setMessageText:", text(title))
	send(alert, "setInformativeText:", text(message))
	send(alert, "addButtonWithTitle:", text(button))
	if other != "" {
		send(alert, "addButtonWithTitle:", text(other))
	}
	return objc.Send[int](alert, sel("runModal")) == firstButton
}

func (m *mac) ask(title, message, button, other string) bool {
	return ask(title, message, button, other)
}

// tell passes something on to a page
func (w *win) tell(what string) {
	if w != nil && w.loaded {
		send(w.view, "evaluateJavaScript:completionHandler:", text("dispatchEvent(new CustomEvent('dbman', { detail: '"+what+"' }))"), uintptr(0))
	}
}

func (m *mac) zoom(by float64) {
	w := m.front()
	if w == nil {
		return
	}
	to := 1.0
	if by != 0 {
		to = min(3, max(.5, objc.Send[float64](w.view, sel("pageZoom"))*by))
	}
	send(w.view, "setPageZoom:", to)
}

// ---------- unsaved changes ----------

// settle has a page finish what was typed just now, and then goes on. A page
// that doesn't answer isn't waited for.
func (m *mac) settle(w *win, then func()) {
	if !w.loaded {
		then()
		return
	}
	if before := w.settled; before != nil { // it is at it already
		w.settled = func() { before(); then() }
		return
	}
	w.settled = then
	w.limit = time.AfterFunc(time.Second, func() { m.later(w.done) })
	w.tell("leave")
}

func (w *win) done() {
	then := w.settled
	if then == nil {
		return
	}
	w.limit.Stop()
	w.settled = nil
	then()
}

// lose asks before unsaved changes are thrown away
func (m *mac) lose(title, button string, ws ...*win) bool {
	total, in := 0, []string{}
	for _, w := range ws {
		if total += w.unsaved; w.unsaved > 0 && !slices.Contains(in, w.project) {
			in = append(in, w.project)
		}
	}
	if total == 0 {
		return true
	}
	where := in[0]
	if n := len(in); n > 1 {
		where = strings.Join(in[:n-1], ", ") + " and " + in[n-1]
	}
	what := fmt.Sprintf("%d changes in %s aren’t saved. If you go on, they are lost.", total, where)
	if total == 1 {
		what = "A change in " + where + " isn’t saved. If you go on, it is lost."
	}
	return m.ask(title, what, button, "Cancel")
}

func (m *mac) close(w *win) {
	if w == nil || w.settled != nil {
		return
	}
	m.settle(w, func() {
		if m.lose("Close with unsaved changes?", "Discard and Close", w) {
			m.shut(w)
		}
	})
}

// What macOS wants to hear when the app is told to end
const (
	now   = 1
	later = 2
)

// leave has the pages finish before the app ends, whether that was asked for in
// the menu, in the Dock or by logging out
func (m *mac) leave() int {
	if m.leaving {
		return later
	}
	if len(m.wins) == 0 && !m.stopping {
		return now
	}
	m.leaving = true
	waiting := len(m.wins) + 1
	one := func() {
		if waiting--; waiting == 0 {
			m.later(m.left)
		}
	}
	for _, w := range slices.Clone(m.wins) {
		m.settle(w, one)
	}
	one()
	return later
}

// left goes on after leave
func (m *mac) left() {
	end := func(ok bool) {
		m.leaving, m.stopping = false, false
		send(m.app, "replyToApplicationShouldTerminate:", ok)
	}
	if !m.lose("Quit with unsaved changes?", "Discard and Quit", m.wins...) {
		end(false)
		return
	}
	if !m.stopping {
		end(true)
		return
	}
	go func() {
		err := m.Stop()
		m.later(func() {
			if err != nil {
				m.ask("dbman didn’t stop", err.Error(), "OK", "")
			}
			end(err == nil)
		})
	}()
}

func (m *mac) quit() { send(m.app, "terminate:", id(0)) }

func (m *mac) stop() {
	m.stopping = true
	m.quit()
}

// ---------- files ----------

// where asks the person where a file goes
var where = func(name string) string {
	panel := send(class("NSSavePanel"), "savePanel")
	send(panel, "setNameFieldStringValue:", text(name))
	send(panel, "setCanCreateDirectories:", true)
	if objc.Send[int](panel, sel("runModal")) != okButton {
		return ""
	}
	return fromText(send(send(panel, "URL"), "path"))
}

// choose asks the person for a project. A folder ends in a slash.
var choose = func() string {
	panel := send(class("NSOpenPanel"), "openPanel")
	send(panel, "setCanChooseDirectories:", true)
	send(panel, "setMessage:", text("Choose the folder of a project, or a SQLite file"))
	if objc.Send[int](panel, sel("runModal")) != okButton {
		return ""
	}
	at := fromText(send(send(panel, "URL"), "path"))
	if st, err := os.Stat(at); err == nil && st.IsDir() {
		at = strings.TrimSuffix(at, "/") + "/"
	}
	return at
}

func (m *mac) save(name string) (file, error) {
	to := where(name)
	if to == "" {
		return file{}, nil
	}
	dir, err := os.MkdirTemp("", "dbman-")
	if err != nil {
		return file{}, err
	}
	return file{filepath.Join(dir, "file"), to}, nil
}

func (m *mac) saved(download id) error {
	f, ok := m.files[download]
	if !ok {
		return errors.New("nothing arrived")
	}
	delete(m.files, download)
	defer os.RemoveAll(filepath.Dir(f.temp))
	if os.Rename(f.temp, f.to) == nil {
		return nil
	}
	b, err := os.ReadFile(f.temp) // it goes to another disk
	if err != nil {
		return err
	}
	return os.WriteFile(f.to, b, 0o644)
}

func (m *mac) unsaved(why string) { m.ask("The file wasn’t saved", why, "OK", "") }

// ---------- what pages ask of the app ----------

// asked answers a page. The answer may come later, on any thread.
func (m *mac) asked(w *win, what string, answer func(string, error)) {
	what, more, _ := strings.Cut(what, " ")
	switch what {
	case "start": // dbman again, with a new key for this page
		path := w.path()
		go func() {
			p, err := m.Link(path, false)
			answer(p.Link, err)
		}()
		return
	case "show": // a page that another window may have
		if o := m.showing(more, w); o != nil {
			m.focus(o)
			answer("shown", nil)
			return
		}
	case "choose":
		answer(choose(), nil)
		return
	case "paste":
		answer(fromText(send(send(class("NSPasteboard"), "generalPasteboard"), "stringForType:", text("public.utf8-plain-text"))), nil)
		return
	case "unsaved":
		n, name, _ := strings.Cut(more, " ")
		w.unsaved, _ = strconv.Atoi(n)
		w.project = name
		send(w.window, "setDocumentEdited:", w.unsaved > 0) // the dot in its close button
	case "wait": // it is still saving
		if w.settled != nil {
			w.limit.Reset(20 * time.Second)
		}
	case "left":
		m.later(w.done)
	case "close":
		m.later(func() { m.close(w) })
	}
	answer("", nil)
}

// leads tells whether an address leaves dbman, and so belongs in the person's
// browser. Another program on this computer isn't dbman either.
func leads(address, dbman string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return true
	}
	switch strings.ToLower(u.Scheme) {
	case "about", "blob", "data", "":
		return false
	case "http":
		return u.Host != dbman
	}
	return true
}

func elsewhere(address id) {
	switch u, _ := url.Parse(fromText(send(address, "absoluteString"))); {
	case u == nil:
	case u.Scheme == "http", u.Scheme == "https", u.Scheme == "mailto": // and nothing that could open a file or a program
		send(send(class("NSWorkspace"), "sharedWorkspace"), "openURL:", address)
	}
}

// may decides whether a page may go to an address
func (m *mac) may(w *win, action id) int {
	if yes(action, "shouldPerformDownload") {
		return keep
	}
	to, frame := send(send(action, "request"), "URL"), send(action, "targetFrame")
	address := fromText(send(to, "absoluteString"))
	if frame != 0 && leads(address, m.at) {
		elsewhere(to)
		return cancel
	}
	if frame == 0 || !yes(frame, "isMainFrame") || w == nil || w.unsaved == 0 {
		return allow
	}
	u, err := url.Parse(address)
	if err != nil {
		return cancel
	}
	if again := objc.Send[int](action, sel("navigationType")) == reloading; !again && u.Path == w.address().Path {
		return allow // another screen of the same project
	}
	if !m.lose("Leave with unsaved changes?", "Discard and Leave", w) {
		return cancel
	}
	w.unsaved = 0
	return allow
}

func (m *mac) newDelegate() error {
	do := func(name string, f func()) objc.MethodDef {
		return objc.MethodDef{Cmd: sel(name), Fn: func(id, objc.SEL, id) { f() }}
	}
	tell := func(name, what string) objc.MethodDef { return do(name, func() { m.front().tell(what) }) }
	view := func(name, what string) objc.MethodDef {
		return do(name, func() {
			if w := m.front(); w != nil {
				send(w.view, what)
			}
		})
	}
	c, err := objc.RegisterClass("DbmanDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		do("dbmanJobs:", m.work),
		do("dbmanWindow:", func() { m.fill(m.open(0), "/", false) }),
		tell("dbmanQuery:", "query"),
		tell("dbmanOpen:", "open"),
		tell("dbmanClose:", "close"),
		tell("dbmanPalette:", "palette"),
		tell("dbmanHome:", "home"),
		tell("dbmanSettings:", "settings"),
		view("dbmanBack:", "goBack"),
		view("dbmanForward:", "goForward"),
		view("dbmanReload:", "reload"),
		do("dbmanActual:", func() { m.zoom(0) }),
		do("dbmanLarger:", func() { m.zoom(1.1) }),
		do("dbmanSmaller:", func() { m.zoom(1 / 1.1) }),
		do("dbmanQuit:", m.quit),
		do("dbmanStop:", m.stop),

		{Cmd: sel("windowShouldClose:"), Fn: func(_ id, _ objc.SEL, window id) bool { m.close(m.of(window)); return false }},
		{Cmd: sel("applicationShouldTerminate:"), Fn: func(id, objc.SEL, id) int { return m.leave() }},
		{Cmd: sel("applicationShouldHandleReopen:hasVisibleWindows:"), Fn: func(id, objc.SEL, id, bool) bool { m.wanted(); return true }},
		{Cmd: sel("applicationSupportsSecureRestorableState:"), Fn: func(id, objc.SEL, id) bool { return true }},

		{Cmd: sel("observeValueForKeyPath:ofObject:change:context:"), Fn: func(_ id, _ objc.SEL, _, view, _ id, _ uintptr) {
			if title, w := send(view, "title"), m.of(view); w != nil && fromText(title) != "" {
				send(w.window, "setTitle:", title)
			}
		}},
		{Cmd: sel("webView:didCommitNavigation:"), Fn: func(_ id, _ objc.SEL, view, _ id) {
			if w := m.of(view); w != nil && w.loaded {
				w.wants = "" // from here on, its address says it
			}
		}},
		// dbman was stopped, and the page can't be loaded again: start it
		{Cmd: sel("webView:didFailProvisionalNavigation:withError:"), Fn: func(_ id, _ objc.SEL, view, _, err id) {
			const refused, lost = -1004, -1005
			if code := objc.Send[int](err, sel("code")); code == refused || code == lost {
				if w := m.of(view); w != nil {
					m.fill(w, w.path(), false)
				}
			}
		}},
		{Cmd: sel("webViewWebContentProcessDidTerminate:"), Fn: func(_ id, _ objc.SEL, view id) {
			if w := m.of(view); w != nil {
				w.unsaved = 0
				m.fill(w, w.path(), false)
			}
		}},

		// A page opens another window of dbman. Links lead to the person's browser.
		{Cmd: sel("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"), Fn: func(_ id, _ objc.SEL, _, config, action, _ id) id {
			to := send(send(action, "request"), "URL")
			if leads(fromText(send(to, "absoluteString")), m.at) {
				elsewhere(to)
				return 0
			}
			w := m.open(config)
			w.loaded = true
			return w.view
		}},
		{Cmd: sel("webView:decidePolicyForNavigationAction:decisionHandler:"), Fn: func(_ id, _ objc.SEL, view, action id, decide block) {
			call(decide, uintptr(m.may(m.of(view), action)))
		}},

		// Files, in and out
		{Cmd: sel("webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"), Fn: func(_ id, _ objc.SEL, _, options, _ id, done block) {
			panel := send(class("NSOpenPanel"), "openPanel")
			send(panel, "setAllowsMultipleSelection:", yes(options, "allowsMultipleSelection"))
			if objc.Send[int](panel, sel("runModal")) == okButton {
				call(done, uintptr(send(panel, "URLs")))
			} else {
				call(done, 0)
			}
		}},
		{Cmd: sel("webView:navigationAction:didBecomeDownload:"), Fn: func(_ id, _ objc.SEL, _, _, download id) { send(download, "setDelegate:", m.delegate) }},
		{Cmd: sel("download:decideDestinationUsingResponse:suggestedFilename:completionHandler:"), Fn: func(_ id, _ objc.SEL, download, _, name id, done block) {
			f, err := m.save(fromText(name))
			if err != nil {
				m.unsaved(err.Error())
			}
			if f.to == "" {
				call(done, 0)
				return
			}
			m.files[download] = f
			call(done, uintptr(send(class("NSURL"), "fileURLWithPath:", text(f.temp))))
		}},
		{Cmd: sel("downloadDidFinish:"), Fn: func(_ id, _ objc.SEL, download id) {
			if err := m.saved(download); err != nil {
				m.unsaved(err.Error())
			}
		}},
		{Cmd: sel("download:didFailWithError:resumeData:"), Fn: func(_ id, _ objc.SEL, download, err, _ id) {
			f, ok := m.files[download]
			if !ok {
				return // the person chose Cancel
			}
			delete(m.files, download)
			_ = os.RemoveAll(filepath.Dir(f.temp))
			m.unsaved(fromText(send(err, "localizedDescription")))
		}},

		{Cmd: sel("userContentController:didReceiveScriptMessage:replyHandler:"), Fn: func(_ id, _ objc.SEL, _, message id, reply block) {
			reply = reply.Copy()
			answer := func(answer string, err error) {
				m.later(func() {
					if err != nil {
						call(reply, 0, uintptr(text(err.Error())))
					} else {
						call(reply, uintptr(text(answer)), 0)
					}
					reply.Release()
				})
			}
			if w := m.of(send(message, "webView")); w == nil {
				answer("", errors.New("the window is closed"))
			} else {
				m.asked(w, fromText(send(message, "body")), answer)
			}
		}},
	})
	if err != nil {
		return err
	}
	m.delegate = send(send(id(c), "alloc"), "init")
	return nil
}
