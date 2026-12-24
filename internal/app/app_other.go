//go:build !darwin

package app

// Opened tells whether this program was opened as an app
func Opened() bool { return false }

// Run shows the windows
func Run(Host) error { return ErrOther }

// Find returns where the app is, or nothing
func Find() string { return "" }

// Install makes the app
func Install(string) (string, error) { return "", ErrOther }

// Remove deletes the app
func Remove() (string, error) { return "", ErrOther }

// Open opens the app, or brings it to the front
func Open(string) error { return ErrOther }
