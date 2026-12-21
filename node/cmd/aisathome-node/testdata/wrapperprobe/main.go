// Command wrapperprobe stands in for `aisathome-node pilot` under BOINC's real Windows wrapper
// (wrapper_windows_test.go): it records what the wrapper gave it (arguments, environment) and
// whether the network works after pilot.PrepareEnv, into probe.json in its working folder (the
// slot). With "sleep" as its first argument it instead waits a minute, writing "interrupted" into
// probe.json if a console event or signal reaches it first (it does not: the wrapper ends a task
// with TerminateProcess). With "postpone" it postpones the task as a slow pilot does on Windows: the
// postponement in the slot, then the wrapper ended (pilot.EndWrapper), and "ended" or the error in
// probe.json; run again after that (the client's restart), it writes "ran again".
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aisathome/aisathome/node/pilot"
)

type probe struct {
	Args    []string `json:"args"`
	Env     []string `json:"env"`     // as the wrapper started it
	EnvSet  []string `json:"env_set"` // what PrepareEnv set
	Network string   `json:"network"` // "ok" or the error, after PrepareEnv
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "sleep" {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt, syscall.SIGTERM)
		os.WriteFile("probe.json", []byte(`"sleeping"`), 0o644)
		select {
		case <-c:
			os.WriteFile("probe.json", []byte(`"interrupted"`), 0o644)
		case <-time.After(time.Minute):
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "postpone" {
		if _, err := os.Stat("probe.json"); err == nil {
			os.WriteFile("probe.json", []byte(`"ran again"`), 0o644)
			return
		}
		os.WriteFile("boinc_temporary_exit", []byte("60\nslow\n"), 0o644)
		res := "ended"
		if err := pilot.EndWrapper(os.Getppid()); err != nil {
			res = err.Error()
		}
		b, _ := json.Marshal(res)
		os.WriteFile("probe.json", b, 0o644)
		return
	}
	p := probe{Args: os.Args[1:], Env: os.Environ()}
	p.EnvSet = pilot.PrepareEnv()
	p.Network = network()
	b, _ := json.Marshal(p)
	os.WriteFile("probe.json", b, 0o644)
}

func network() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "listen: " + err.Error()
	}
	defer l.Close()
	c, err := net.DialTimeout("tcp", l.Addr().String(), 5*time.Second)
	if err != nil {
		return "dial: " + err.Error()
	}
	c.Close()
	if _, err := net.DefaultResolver.LookupHost(context.Background(), "localhost"); err != nil {
		return "lookup: " + err.Error()
	}
	return "ok"
}
