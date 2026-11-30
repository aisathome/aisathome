// SPDX-License-Identifier: Apache-2.0
package testkit

import (
	"math/rand/v2"
	"net"
	"strconv"
	"testing"
)

// The ports FreePort picks from: below the ephemeral ranges (Linux 32768-60999, Windows and macOS
// 49152-65535), so that no listener on port 0, in this process or another test process, is handed the
// port between FreePort and its use. Above the ports services usually take.
const (
	portLow  = 20000
	portHigh = 32000
)

// FreePort returns a port on 127.0.0.1 that is free now, for a server the test starts later on a port
// it must know in advance. A port from net.Listen(":0") closed and reused can be given to another
// process's listener in between; one from below the ephemeral range only to a program that asks for
// that very port.
func FreePort(t testing.TB) int {
	t.Helper()
	for range 200 {
		p := portLow + rand.IntN(portHigh-portLow)
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			l.Close()
			return p
		}
	}
	t.Fatalf("no free port in %d-%d", portLow, portHigh)
	return 0
}
