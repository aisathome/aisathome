// The credentials a gateway issues (PROTOCOL.md, "Credentials"), defined once: the gateway mints them,
// recognises them and redacts them by this grammar, and a node parses them by it before it sends one in
// an Authorization header or writes one to a file.
//
//	API key           "ak-" secret
//	node token        "nt-" node-id "." secret
//	pilot credential  "pc-" 12 lowercase hex digits "." secret
//	node id           ("n-" | "a-") 8 lowercase hex digits   (an account's node | a node without an account)
//	pilot id          "p-" the credential's 12 hex digits     (also the pilot's node id)
//	secret            32 random bytes in unpadded base64url (RFC 4648 section 5): 43 characters
//
// A node token from the gateway's config is the exception: its id and secret are free-form, and none of
// the functions here takes one for issued.
//
// SPDX-License-Identifier: Apache-2.0
package protocol

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
)

// The parts of the grammar.
const (
	APIKeyPrefix          = "ak-" // an API key: APIKeyPrefix and a secret
	NodeTokenPrefix       = "nt-" // a node token: NodeTokenPrefix, the node id, SecretSep and a secret
	PilotCredentialPrefix = "pc-" // a pilot's credential: PilotCredentialPrefix, PilotIDHexLen hex digits, SecretSep and a secret

	// The node ids the gateway assigns: AccountNodeIDPrefix (an account's node) or AnonNodeIDPrefix (a
	// node without an account), and NodeIDHexLen lowercase hex digits.
	AccountNodeIDPrefix = "n-"
	AnonNodeIDPrefix    = "a-"
	NodeIDHexLen        = 8

	// A pilot's id, which is also its node id: PilotIDPrefix and the PilotIDHexLen lowercase hex digits
	// of its credential.
	PilotIDPrefix = "p-"
	PilotIDHexLen = 12

	// SecretSep ends the id of a node token or pilot credential; the secret follows it.
	SecretSep = "."
	// SecretBytes random bytes make an issued secret, SecretLen characters of unpadded base64url.
	SecretBytes = 32
	SecretLen   = 43
	// SecretMinLen is the shortest secret the gateway takes in a node token or a pilot credential it
	// looks up (of any characters; one it did not issue matches no stored hash), and the shortest run of
	// base64url characters its redaction takes for a secret.
	SecretMinLen = 40
)

// Kind is a kind of credential the gateway issues.
type Kind int

// The kinds of credential.
const (
	KindNone            Kind = iota // none of the prefixes below (a config node token may still be one)
	KindAPIKey                      // APIKeyPrefix
	KindNodeToken                   // NodeTokenPrefix
	KindPilotCredential             // PilotCredentialPrefix
)

// KindOf names the kind of credential s claims to be by its prefix alone; the Split functions check
// the rest.
func KindOf(s string) Kind {
	switch {
	case strings.HasPrefix(s, APIKeyPrefix):
		return KindAPIKey
	case strings.HasPrefix(s, NodeTokenPrefix):
		return KindNodeToken
	case strings.HasPrefix(s, PilotCredentialPrefix):
		return KindPilotCredential
	}
	return KindNone
}

// ---------------------------------------------------------------- minting

func newSecret(b []byte) (string, error) {
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewAPIKey makes an API key: APIKeyPrefix and a fresh secret.
func NewAPIKey() (string, error) {
	s, err := newSecret(make([]byte, SecretBytes))
	if err != nil {
		return "", err
	}
	return APIKeyPrefix + s, nil
}

// NewNodeToken makes a token for the node id nodeID (one ValidNodeID takes, as the gateway assigns it):
// NodeTokenPrefix, nodeID, SecretSep and a fresh secret.
func NewNodeToken(nodeID string) (string, error) {
	s, err := newSecret(make([]byte, SecretBytes))
	if err != nil {
		return "", err
	}
	return NodeTokenPrefix + nodeID + SecretSep + s, nil
}

// NewPilotCredential makes a pilot's id and its credential: PilotCredentialPrefix, PilotIDHexLen fresh
// lowercase hex digits, SecretSep and a fresh secret; the id is PilotIDPrefix and the same digits.
func NewPilotCredential() (pilotID, cred string, err error) {
	b := make([]byte, PilotIDHexLen/2+SecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	h := hex.EncodeToString(b[:PilotIDHexLen/2])
	return PilotIDPrefix + h, PilotCredentialPrefix + h + SecretSep + base64.RawURLEncoding.EncodeToString(b[PilotIDHexLen/2:]), nil
}

// ---------------------------------------------------------------- parsing

// lowerHex reports whether s is n lowercase hex digits.
func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidNodeID reports whether id is a node id the gateway assigns: AccountNodeIDPrefix or
// AnonNodeIDPrefix, and NodeIDHexLen lowercase hex digits.
func ValidNodeID(id string) bool {
	h, ok := strings.CutPrefix(id, AccountNodeIDPrefix)
	if !ok {
		h, ok = strings.CutPrefix(id, AnonNodeIDPrefix)
	}
	return ok && lowerHex(h, NodeIDHexLen)
}

// AnonNodeID reports whether id is a node id the gateway assigns a node without an account.
func AnonNodeID(id string) bool { return ValidNodeID(id) && strings.HasPrefix(id, AnonNodeIDPrefix) }

// ValidPilotID reports whether id is a pilot's id: PilotIDPrefix and PilotIDHexLen lowercase hex digits.
func ValidPilotID(id string) bool {
	h, ok := strings.CutPrefix(id, PilotIDPrefix)
	return ok && lowerHex(h, PilotIDHexLen)
}

// SplitNodeToken splits a node token with an id the gateway assigns: NodeTokenPrefix, a node id
// ValidNodeID takes, SecretSep, and the rest, the secret, which it does not check (it may be empty).
// IssuedNodeTokenID checks the secret too.
func SplitNodeToken(token string) (nodeID, secret string, ok bool) {
	rest, ok := strings.CutPrefix(token, NodeTokenPrefix)
	if !ok {
		return "", "", false
	}
	id, secret, ok := strings.Cut(rest, SecretSep)
	if !ok || !ValidNodeID(id) {
		return "", "", false
	}
	return id, secret, true
}

// NodeTokenID is SplitNodeToken without the secret.
func NodeTokenID(token string) (nodeID string, ok bool) {
	id, _, ok := SplitNodeToken(token)
	return id, ok
}

// SplitPilotCredential splits a pilot's credential: PilotCredentialPrefix, PilotIDHexLen lowercase hex
// digits, SecretSep, and the rest, the secret, which it does not check (it may be empty). The id it
// returns is the pilot's, PilotIDPrefix and those digits. IssuedPilotCredentialID checks the secret too.
func SplitPilotCredential(cred string) (pilotID, secret string, ok bool) {
	rest, ok := strings.CutPrefix(cred, PilotCredentialPrefix)
	if !ok {
		return "", "", false
	}
	h, secret, ok := strings.Cut(rest, SecretSep)
	if !ok || !lowerHex(h, PilotIDHexLen) {
		return "", "", false
	}
	return PilotIDPrefix + h, secret, true
}

// IssuedSecret reports whether s has exactly the form of an issued secret: SecretLen characters of
// unpadded base64url.
func IssuedSecret(s string) bool {
	if len(s) != SecretLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// IssuedNodeTokenID returns the node id of a token that has exactly the form the gateway issues, of
// either kind of node: SplitNodeToken's, with a secret IssuedSecret takes.
func IssuedNodeTokenID(token string) (nodeID string, ok bool) {
	id, secret, ok := SplitNodeToken(token)
	if !ok || !IssuedSecret(secret) {
		return "", false
	}
	return id, true
}

// IssuedPilotCredentialID returns the pilot id of a credential that has exactly the form the gateway
// issues: SplitPilotCredential's, with a secret IssuedSecret takes.
func IssuedPilotCredentialID(cred string) (pilotID string, ok bool) {
	id, secret, ok := SplitPilotCredential(cred)
	if !ok || !IssuedSecret(secret) {
		return "", false
	}
	return id, true
}

// ---------------------------------------------------------------- finding them in text

// The patterns below are regular expression sources (RE2, package regexp), for finding credentials in
// text: the gateway's redaction of requests and its checks of public text. They are unanchored and
// have no word boundary, so they match a credential glued to a word as well; a caller adds `\b` or
// anchors where it wants them. secretMin is the fewest secret characters a match needs.

// SecretPattern matches a run of at least secretMin base64url characters.
func SecretPattern(secretMin int) string {
	return `[A-Za-z0-9_\-]{` + strconv.Itoa(secretMin) + `,}`
}

// APIKeyPattern matches an API key with a secret of at least secretMin characters.
func APIKeyPattern(secretMin int) string {
	return regexp.QuoteMeta(APIKeyPrefix) + SecretPattern(secretMin)
}

// NodeTokenPattern matches a node token with an id the gateway assigns (either kind of node) and a
// secret of at least secretMin characters. A config node token's free-form id does not match.
func NodeTokenPattern(secretMin int) string {
	return regexp.QuoteMeta(NodeTokenPrefix) + `(?:` + regexp.QuoteMeta(AccountNodeIDPrefix) + `|` + regexp.QuoteMeta(AnonNodeIDPrefix) + `)` +
		hexPattern(NodeIDHexLen) + regexp.QuoteMeta(SecretSep) + SecretPattern(secretMin)
}

// PilotCredentialPattern matches a pilot's credential with a secret of at least secretMin characters.
func PilotCredentialPattern(secretMin int) string {
	return regexp.QuoteMeta(PilotCredentialPrefix) + hexPattern(PilotIDHexLen) + regexp.QuoteMeta(SecretSep) + SecretPattern(secretMin)
}

func hexPattern(n int) string { return `[0-9a-f]{` + strconv.Itoa(n) + `}` }
