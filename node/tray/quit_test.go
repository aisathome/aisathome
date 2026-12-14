// SPDX-License-Identifier: Apache-2.0
package tray

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Quit, Yes: the engine stops (the GPU is free), then the tray closes.
func TestQuitStopsEngine(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if ok, err := e.c.Quit(ctx, QuitStopEngine); !ok || err != nil {
		t.Fatalf("quit, stop engine: %v %v", ok, err)
	}
	if v := FromStatus(e.c.Status(ctx)); v.State != Stopped {
		t.Fatalf("after quit: %+v, want the engine stopped", v)
	}
	// Stopped already: nothing to stop, the tray closes.
	if ok, err := e.c.Quit(ctx, QuitStopEngine); !ok || err != nil {
		t.Fatalf("quit with the engine stopped: %v %v", ok, err)
	}
	if e.links != 1 {
		t.Fatalf("%d sign-in links, want 1", e.links)
	}
}

// Quit, No: the tray closes and the node keeps running; Cancel: nothing happens.
func TestQuitKeepsRunning(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, a := range []QuitAnswer{QuitKeepRunning, QuitCancel} {
		ok, err := e.c.Quit(ctx, a)
		if err != nil || ok != (a == QuitKeepRunning) {
			t.Fatalf("answer %d: close=%v err=%v", a, ok, err)
		}
	}
	if v := FromStatus(e.c.Status(ctx)); v.State != Connected {
		t.Fatalf("after No and Cancel: %+v, want the node still connected", v)
	}
	if e.links != 0 {
		t.Fatalf("%d sign-in links, want none", e.links)
	}
}

// When the engine cannot be stopped the tray stays and says why; No still closes it.
func TestQuitStopFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.c.Link = func() (string, error) { return "", errors.New("this account may not sign in") }
	ok, err := e.c.Quit(ctx, QuitStopEngine)
	if ok || err == nil || !strings.Contains(err.Error(), "may not sign in") {
		t.Fatalf("quit without a session: close=%v err=%v", ok, err)
	}
	if v := FromStatus(e.c.Status(ctx)); v.State != Connected {
		t.Fatalf("after the failed stop: %+v", v)
	}
	if ok, err := e.c.Quit(ctx, QuitKeepRunning); !ok || err != nil {
		t.Fatalf("No after the failed stop: %v %v", ok, err)
	}

	down := NewClient(1, nil)
	if ok, err := down.Quit(ctx, QuitStopEngine); ok || err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Fatalf("quit with the agent down: close=%v err=%v", ok, err)
	}
}
