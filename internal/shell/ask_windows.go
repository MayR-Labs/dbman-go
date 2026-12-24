package shell

import "os"

// Environ gives the variables for a project that isn't opened from a terminal
func Environ() []string { return os.Environ() }
