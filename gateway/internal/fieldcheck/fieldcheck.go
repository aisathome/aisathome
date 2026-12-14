// Package fieldcheck holds the checks of single fields that the gateway's own endpoints and its task
// queue (internal/taskq) share: an id, short private text, a number, and the patterns of text that
// must never be public (something key-shaped, an e-mail address).
//
// SPDX-License-Identifier: Apache-2.0
package fieldcheck

import (
	"fmt"
	"math"
	"regexp"

	"github.com/aisathome/aisathome/protocol"
)

var (
	// idRe: an id a client names (a task, a worker, who made a change).
	idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// secretLike: a long unbroken run of key characters (API keys, GitHub tokens, hashes) or a
	// known key prefix. A status never needs one.
	secretLike = regexp.MustCompile(`[A-Za-z0-9_+/=-]{32,}|(?i:\b(?:ak|sk|ghp|gho|ghs|ghu|github_pat|xox[abp])[-_][a-z0-9])|\bAKIA[0-9A-Z]{16}\b|(?i:\bbearer\s)|-----BEGIN`)

	// PublicSecret: key-shaped text (secretLike without its long-run rule: public text quotes long
	// Lean names). A key's body may hold '_' and '-' (base64url), so they count after the prefix.
	// A node token is "nt-<node id>.<secret>" (package protocol; a config token's id is free-form); an
	// account node's ("nt-n-<8 hex>.") and a node's without an account ("nt-a-<8 hex>.", as internal/privacy
	// matches them) count even right after a letter or digit, and so does a connector pilot's
	// credential, "pc-<12 hex>.<secret>".
	PublicSecret = regexp.MustCompile(`(?i:\b(?:ak|sk|ghp|gho|ghs|ghu|github_pat|xox[abp])[-_][a-z0-9_-]{8})` +
		`|(?i:\b` + regexp.QuoteMeta(protocol.NodeTokenPrefix) + `[a-z0-9-]{1,32}` + regexp.QuoteMeta(protocol.SecretSep) + `[a-z0-9_-]{8})` +
		`|` + protocol.NodeTokenPattern(8) + `|` + protocol.PilotCredentialPattern(8) + `|\bAKIA[0-9A-Z]{16}\b|(?i:\bbearer\s)|-----BEGIN`)
	// PublicEmail: an e-mail address, which no public label carries.
	PublicEmail = regexp.MustCompile(`[^\s@]+@[^\s@]+\.[^\s@]+`)
)

// Text accepts short printable text without anything that looks like a secret.
func Text(field, s string, maxLen int) error {
	if len(s) > maxLen {
		return fmt.Errorf("%s: longer than %d bytes", field, maxLen)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s: control characters", field)
		}
	}
	if secretLike.MatchString(s) {
		return fmt.Errorf("%s: looks like a key or token; a status never carries one", field)
	}
	return nil
}

// Num accepts a number from 0 to hi.
func Num(field string, v, hi float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > hi {
		return fmt.Errorf("%s: must be from 0 to %g", field, hi)
	}
	return nil
}

// ID accepts an id: 1-64 letters, digits, '.', '_' or '-', a letter or digit first.
func ID(field, s string) error {
	if !idRe.MatchString(s) {
		return fmt.Errorf("%s: 1-64 letters, digits, '.', '_' or '-'", field)
	}
	return nil
}

// Printable reports whether s holds no control character and no replacement character.
func Printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == 0xfffd {
			return false
		}
	}
	return true
}
