package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Instance says how to reach the running dbman
type Instance struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	Token   string    `json:"token"`
	Version string    `json:"version"`
	Started time.Time `json:"started"`
}

const (
	instanceFile = "daemon.json"
	lockFile     = "daemon.lock"
	// LogFile is where it writes problems
	LogFile = "daemon.log"
)

var (
	// ErrRunning means another one holds the lock
	ErrRunning = errors.New("dbman is already running")
	// ErrStarting means one is there but doesn't answer yet
	ErrStarting = errors.New("dbman is still starting")
)

// home is the folder dbman keeps its state in, readable by this person alone
func home() (string, error) {
	dir, err := state.Home()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// take takes the single place there is. The system lets go of it when the
// process ends, however it ends.
func take(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// running reads how to reach dbman, or returns nil when none is running. A
// file left by one that crashed doesn't count, so nothing is ever sent to
// another program that has taken its port since.
func running(dir string) (*Instance, error) {
	release, err := take(dir)
	if err == nil {
		release()
		return nil, nil
	}
	if !errors.Is(err, ErrRunning) {
		return nil, err
	}
	in := left(dir)
	if in == nil {
		return nil, ErrStarting
	}
	return in, nil
}

// left reads the file, whoever wrote it
func left(dir string) *Instance {
	b, err := os.ReadFile(filepath.Join(dir, instanceFile))
	if err != nil {
		return nil
	}
	var in Instance
	if json.Unmarshal(b, &in) != nil || in.Port == 0 {
		return nil
	}
	return &in
}

// announce says how to reach this one; the caller holds the lock
func announce(dir string, in Instance) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, instanceFile+".*") // made with mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, instanceFile))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func withdraw(dir string) { _ = os.Remove(filepath.Join(dir, instanceFile)) }
