package daemon

import (
	"errors"
	"testing"
	"time"
)

func TestOneInstance(t *testing.T) {
	dir := t.TempDir()
	if in, err := running(dir); in != nil || err != nil {
		t.Fatalf("nothing runs yet: %v %v", in, err)
	}
	release, err := take(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := take(dir); !errors.Is(err, ErrRunning) {
		t.Errorf("a second one got in: %v", err)
	}
	if _, err := running(dir); !errors.Is(err, ErrStarting) {
		t.Errorf("not announced yet: %v", err)
	}
	if err := announce(dir, Instance{Port: 5, Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if in, err := running(dir); err != nil || in.Port != 5 {
		t.Errorf("%+v %v", in, err)
	}
	release() // as a crash would: its file stays
	if in, err := running(dir); in != nil || err != nil {
		t.Errorf("a crashed one counts as running: %+v %v", in, err)
	}
}

func TestTakeOver(t *testing.T) {
	// hold is another process with the lock, for as long as it takes
	for _, c := range []struct {
		name      string
		announced bool
		hold      time.Duration
		withdraws bool
		want      error
	}{
		{"nobody is there", false, 0, false, nil},
		{"a crashed one left its file", true, 0, false, nil},
		{"someone only looks", false, 60 * time.Millisecond, false, nil},
		{"someone only looks, next to a crashed one's file", true, 40 * time.Millisecond, false, nil},
		{"one is there to stay", true, time.Second, false, ErrRunning},
		{"one is told to stop meanwhile", true, 40 * time.Millisecond, true, ErrRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if c.announced {
				if err := announce(dir, Instance{PID: 1, Port: 1}); err != nil {
					t.Fatal(err)
				}
			}
			let := make(chan struct{})
			if c.hold == 0 {
				close(let)
			} else {
				release, err := take(dir)
				if err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(c.hold, func() {
					if c.withdraws {
						withdraw(dir)
					}
					release()
					close(let)
				})
			}
			release, err := takeOver(dir)
			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if err == nil {
				release()
			}
			<-let
		})
	}
}
