// Package app is dbman as an app of its own on a Mac: a folder in Applications
// with a copy of this program, which shows projects in windows instead of
// browser tabs. It is made on the person's own computer, so there is nothing
// to download and macOS has no reason to stop it.
package app

import (
	"errors"
	"os"
	"path/filepath"
)

const (
	// Name is what people see
	Name = "dbman"
	// ID is what macOS knows the app by. It stays the same forever: windows
	// keep their size and what pages saved by it.
	ID = "ng.mlabs.dbman"
)

// ErrOther means that this isn't a Mac
var ErrOther = errors.New("the dbman app is only for Macs. Here, dbman opens in your browser")

// Page is a page of dbman, and a link that opens it once
type Page struct {
	Link  string
	Path  string // of the page, to find a window that shows it
	Asked bool   // a terminal asked for it just now
}

// Host is what the windows need from the rest of dbman
type Host struct {
	// Link starts dbman if it isn't running, and returns a link to a page.
	// Without a path, that is the page a terminal asked for just now, or the
	// home screen. first is true when the app was just opened.
	Link func(path string, first bool) (Page, error)
	// Stop ends dbman
	Stop func() error
}

// source says which program an app was copied from, and how that looked then
type source struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

func look(program string) (source, error) {
	st, err := os.Stat(program) // through links
	if err != nil {
		return source{}, err
	}
	return source{program, st.Size(), st.ModTime().UnixNano()}, nil
}

func write(file string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, b, mode)
}
