// Package daemon runs dbman in the background, and talks to it.
//
// There is one per person, for all projects. The first `dbman` starts it,
// later ones hand it their folder, and it lives on when the terminal closes,
// until `dbman stop`.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MayR-Labs/dbman-go/internal/server"
	"github.com/MayR-Labs/dbman-go/internal/shell"
	"github.com/MayR-Labs/dbman-go/internal/state"
)

// Run is the daemon itself. It returns when it is asked to stop.
func Run(ctx context.Context, version string, port int) error {
	dir, err := home()
	if err != nil {
		return err
	}
	release, err := takeOver(dir)
	if err != nil {
		return err
	}
	defer release()
	// One that crashed, or made room for this version, left its file. Pages it
	// had open go on with the same port and token: they may hold unsaved
	// changes. `dbman stop` takes the file away, so the next one starts afresh.
	before := left(dir)
	withdraw(dir)

	st, err := state.Open(dir)
	if err != nil {
		return err
	}
	defer st.Close()
	s := server.New(st, version, shell.Environ)
	if before != nil {
		s.Keep(before.Token)
		port = before.Port
	}
	if port == 0 {
		port = server.DefaultPort
	}
	if err := s.Listen(port); err != nil {
		return err
	}
	defer s.Close()
	if err := announce(dir, Instance{PID: os.Getpid(), Port: s.Port, Token: s.Token(), Version: version, Started: time.Now()}); err != nil {
		return err
	}
	defer func() {
		if !s.Stays() {
			withdraw(dir)
		}
	}()
	log.Printf("dbman %s listens on port %d", version, s.Port)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := s.Serve(ctx); err != nil {
		return fmt.Errorf("the server ended: %w", err)
	}
	log.Print("dbman stopped")
	return nil
}

// takeOver takes the lock, or gives way to a daemon that has it.
//
// Someone who only looks whether a daemon is there holds the lock for a moment
// too, and may do so next to the file of a daemon that crashed. So this tries
// for a while, but gives way when a daemon turns out to be there to stay, and
// never takes the place of one that was told to stop meanwhile.
func takeOver(dir string) (release func(), err error) {
	there, seen := 0, false
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if release, err = take(dir); err == nil {
			if seen && left(dir) == nil { // it was alive, and took its file with it
				release()
				return nil, ErrRunning
			}
			return release, nil
		}
		if in, _ := running(dir); in != nil {
			there, seen = there+1, true
		} else {
			there = 0
		}
		if !errors.Is(err, ErrRunning) || there == 4 || time.Now().After(end) {
			return nil, err
		}
	}
}
