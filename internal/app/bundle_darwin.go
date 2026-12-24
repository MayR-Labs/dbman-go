package app

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Made from icon.svg by icon.sh
//
//go:embed icon.icns
var icon []byte

const (
	inside     = "Contents/MacOS/dbman"
	sourceFile = "Contents/Resources/source.json"
	refreshed  = "DBMAN_REFRESHED" // set after a refresh, so that it happens once
)

// bundleOf returns the app that a program is in, or nothing
func bundleOf(program string) string {
	dir, ok := strings.CutSuffix(program, "/"+inside)
	if !ok || !strings.HasSuffix(dir, ".app") {
		return ""
	}
	return dir
}

func self() string {
	exe, _ := os.Executable()
	return exe
}

// Opened tells whether this program was opened as an app, from the Finder or
// the Dock. In a terminal the same program works like any other.
func Opened() bool { return bundleOf(self()) != "" && os.Getppid() == 1 && len(os.Args) == 1 }

// home is where the app goes. It needs no password, and Spotlight looks there.
func home() (string, error) {
	h, err := os.UserHomeDir()
	return filepath.Join(h, "Applications", Name+".app"), err
}

// Find returns where the app is, or nothing. People may have moved it to the
// Applications folder that everyone on the computer shares.
func Find() string {
	places := []string{"/Applications/" + Name + ".app"}
	if h, err := home(); err == nil {
		places = append([]string{h}, places...)
	}
	for _, dir := range places {
		if ours(dir) {
			return dir
		}
	}
	return ""
}

// ours tells our app from another one with the same name
func ours(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "Contents/Info.plist"))
	return err == nil && bytes.Contains(b, []byte("<string>"+ID+"</string>"))
}

// Install makes the app, or makes it again from this program. It returns where
// the app is.
func Install(version string) (string, error) {
	program, at := self(), Find()
	if at != "" && bundleOf(program) == at {
		return at, nil // it can't be made from itself
	}
	if at == "" {
		var err error
		if at, err = home(); err != nil {
			return "", err
		}
		if _, err := os.Lstat(at); err == nil {
			return "", fmt.Errorf("there is another app at %s. Move it away first", at)
		}
	}
	return at, build(program, at, version)
}

// build puts the app together beside its place and then swaps it in, so there
// is never half an app. One that is open keeps running.
func build(program, at, version string) error {
	from, err := look(program)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	parent := filepath.Dir(at)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".dbman-")
	if err != nil {
		return fmt.Errorf("can't write in %s: %w", parent, err)
	}
	defer os.RemoveAll(work)
	made := filepath.Join(work, Name+".app")
	note, err := json.Marshal(from)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
		mode os.FileMode
	}{{inside, b, 0o755}, {"Contents/Info.plist", info(version), 0o644}, {"Contents/Resources/icon.icns", icon, 0o644}, {sourceFile, note, 0o644}} {
		if err := write(filepath.Join(made, f.name), f.data, f.mode); err != nil {
			return err
		}
	}
	// A signature without a name on it. It is free, every Mac can make it, and
	// Apple's own processors run nothing without one.
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--identifier", ID, made).CombinedOutput(); err != nil {
		return fmt.Errorf("can't sign the app: %w\n%s", err, bytes.TrimSpace(out))
	}
	old := filepath.Join(work, "old")
	err = os.Rename(at, old)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	had := err == nil
	if err := os.Rename(made, at); err != nil {
		if had {
			_ = os.Rename(old, at)
		}
		return err
	}
	return nil
}

func info(version string) []byte {
	number := "0" // Apple only knows numbers
	if m := regexp.MustCompile(`^v?(\d+(\.\d+)*)`).FindStringSubmatch(version); m != nil {
		number = m[1]
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	add := func(key, value string) { fmt.Fprintf(&b, "\t<key>%s</key>\n\t%s\n", key, value) }
	str := func(key, value string) {
		var v bytes.Buffer
		_ = xml.EscapeText(&v, []byte(value)) // a buffer never fails
		add(key, "<string>"+v.String()+"</string>")
	}
	str("CFBundleDevelopmentRegion", "en")
	str("CFBundleDisplayName", Name)
	str("CFBundleExecutable", filepath.Base(inside))
	str("CFBundleIconFile", "icon.icns")
	str("CFBundleIdentifier", ID)
	str("CFBundleInfoDictionaryVersion", "6.0")
	str("CFBundleName", Name)
	str("CFBundlePackageType", "APPL")
	str("CFBundleShortVersionString", number)
	str("CFBundleVersion", number)
	str("LSApplicationCategoryType", "public.app-category.developer-tools")
	str("LSMinimumSystemVersion", "12.0")
	add("NSAppTransportSecurity", "<dict><key>NSAllowsLocalNetworking</key><true/></dict>") // it has no HTTPS
	add("NSHighResolutionCapable", "<true/>")
	b.WriteString("</dict>\n</plist>\n")
	return b.Bytes()
}

// Remove deletes the app and returns where it was. Projects and databases stay.
func Remove() (string, error) {
	at := Find()
	if at == "" {
		return "", nil
	}
	return at, os.RemoveAll(at)
}

// Open opens the app, or brings it to the front. An app whose own program is
// gone, because dbman was installed elsewhere, is made again from this one.
func Open(version string) error {
	at := Find()
	if at == "" {
		return errors.New("there's no dbman app")
	}
	if from, err := origin(at); err != nil || !exists(from.Path) {
		_, _ = Install(version) // the old one still opens
	}
	if out, err := exec.Command("/usr/bin/open", "-a", at).CombinedOutput(); err != nil {
		return fmt.Errorf("can't open %s: %w\n%s", at, err, bytes.TrimSpace(out))
	}
	return nil
}

func exists(file string) bool { _, err := os.Stat(file); return err == nil }

func origin(at string) (from source, err error) {
	b, err := os.ReadFile(filepath.Join(at, sourceFile))
	if err == nil {
		err = json.Unmarshal(b, &from)
	}
	return from, err
}

// stale returns the program that the app was made from, if that has been
// replaced since, as an update does
func stale(at string) string {
	from, err := origin(at)
	if err != nil {
		return ""
	}
	now, err := look(from.Path)
	if err != nil || now == from {
		return ""
	}
	return from.Path
}

// refresh makes the app again after an update, and goes on as the new one.
// When that doesn't work, the old one goes on.
func refresh() {
	at := bundleOf(self())
	program := stale(at)
	if program == "" || os.Getenv(refreshed) != "" {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	if exec.CommandContext(ctx, program, "app", "--no-open").Run() != nil || stale(at) != "" {
		return
	}
	_ = syscall.Exec(self(), os.Args, append(os.Environ(), refreshed+"=1"))
}
