//go:build race

// SPDX-License-Identifier: Apache-2.0
package modelcheck

// raceEnabled: this test binary runs under the race detector, about 15 times slower on CPU-bound
// code. The few tests that only time such code skip then; ci.yml's test job runs them in a step
// without -race, by name: a test that starts to skip here goes on that list too.
const raceEnabled = true
