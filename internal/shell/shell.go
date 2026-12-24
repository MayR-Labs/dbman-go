// Package shell is about the variables of a terminal. dbman runs in the
// background, where it has hardly any of its own.
package shell

import (
	"runtime"
	"strings"
)

// Mark is the variable that `dbman shell-env` prints before its answer
const Mark = "DBMAN_MARK"

const program = "DBMAN_PROGRAM"

var names = set("HOME USER LOGNAME PATH SHELL LANG LANGUAGE TMPDIR TMP TEMP TZ SSH_AUTH_SOCK SSL_CERT_FILE SSL_CERT_DIR " +
	"SYSTEMROOT SYSTEMDRIVE WINDIR COMSPEC PATHEXT APPDATA LOCALAPPDATA PROGRAMDATA ALLUSERSPROFILE PUBLIC USERPROFILE USERNAME USERDOMAIN HOMEDRIVE HOMEPATH COMPUTERNAME OS")

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(s) {
		m[n] = true
	}
	return m
}

// Basic keeps the variables a program needs to run, and nothing of a project:
// what a project needs comes with it
func Basic(environ []string) []string {
	out := []string{}
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		if ok && (names[name] || strings.HasPrefix(name, "LC_") || strings.HasPrefix(name, "DBMAN_")) {
			out = append(out, kv)
		}
	}
	return out
}
