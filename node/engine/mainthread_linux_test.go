// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"runtime"
	"testing"
)

// The test binary's main goroutine stays on the main thread (locked in init, as Go documents), and
// runs functions there for the tests (onMain) while the tests run in other goroutines.
func init() { runtime.LockOSThread() }

var mainCalls = make(chan func())

// onMain runs f on the main thread, in the main goroutine, and waits for it. f may unlock the
// thread; it is locked again afterwards.
func onMain(f func()) {
	done := make(chan struct{})
	mainCalls <- func() {
		defer close(done)
		f()
	}
	<-done
}

func runTests(m *testing.M) int {
	code := make(chan int, 1)
	go func() { code <- m.Run() }()
	for {
		select {
		case c := <-code:
			return c
		case f := <-mainCalls:
			f()
			runtime.LockOSThread() // again, should f have unlocked it
		}
	}
}
