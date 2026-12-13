// SPDX-License-Identifier: Apache-2.0
package protocol

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
)

// secret43 is an issued secret's shape, with every kind of base64url character.
var secret43 = "AZaz09-_" + strings.Repeat("x", 35)

func TestSecretLen(t *testing.T) {
	if n := base64.RawURLEncoding.EncodedLen(SecretBytes); n != SecretLen || len(secret43) != SecretLen {
		t.Fatalf("SecretLen %d, %d bytes encode to %d", SecretLen, SecretBytes, n)
	}
	if SecretMinLen > SecretLen {
		t.Fatal("an issued secret is shorter than SecretMinLen")
	}
}

// Each kind the gateway mints parses back to its id, is issued-shaped, and is named by KindOf.
func TestCredentialRoundTrips(t *testing.T) {
	key, err := NewAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, APIKeyPrefix) || !IssuedSecret(strings.TrimPrefix(key, APIKeyPrefix)) || KindOf(key) != KindAPIKey {
		t.Errorf("API key %q", key)
	}

	for _, id := range []string{AccountNodeIDPrefix + "0a1b2c3d", AnonNodeIDPrefix + "ffffffff"} {
		tok, err := NewNodeToken(id)
		if err != nil {
			t.Fatal(err)
		}
		if got, secret, ok := SplitNodeToken(tok); !ok || got != id || !IssuedSecret(secret) {
			t.Errorf("SplitNodeToken(%q) = %q %q %v", tok, got, secret, ok)
		}
		if got, ok := NodeTokenID(tok); !ok || got != id {
			t.Errorf("NodeTokenID(%q) = %q %v", tok, got, ok)
		}
		if got, ok := IssuedNodeTokenID(tok); !ok || got != id {
			t.Errorf("IssuedNodeTokenID(%q) = %q %v", tok, got, ok)
		}
		if KindOf(tok) != KindNodeToken || AnonNodeID(id) != strings.HasPrefix(id, AnonNodeIDPrefix) {
			t.Errorf("%q: kind %v, anon %v", tok, KindOf(tok), AnonNodeID(id))
		}
	}

	pid, cred, err := NewPilotCredential()
	if err != nil {
		t.Fatal(err)
	}
	if !ValidPilotID(pid) || KindOf(cred) != KindPilotCredential {
		t.Errorf("pilot %q, credential %q", pid, cred)
	}
	if got, secret, ok := SplitPilotCredential(cred); !ok || got != pid || !IssuedSecret(secret) {
		t.Errorf("SplitPilotCredential(%q) = %q %q %v", cred, got, secret, ok)
	}
	if got, ok := IssuedPilotCredentialID(cred); !ok || got != pid {
		t.Errorf("IssuedPilotCredentialID(%q) = %q %v", cred, got, ok)
	}
}

// The Split functions check the id, not the secret; the Issued ones check both.
func TestSplitLeavesSecret(t *testing.T) {
	for _, tok := range []string{"nt-n-0123abcd.", "nt-a-0123abcd.short", "nt-n-0123abcd.with space.and dots"} {
		if _, ok := NodeTokenID(tok); !ok {
			t.Errorf("NodeTokenID(%q) refused", tok)
		}
		if _, ok := IssuedNodeTokenID(tok); ok {
			t.Errorf("IssuedNodeTokenID(%q) accepted", tok)
		}
	}
	for _, cred := range []string{"pc-0123456789ab.", "pc-0123456789ab.short"} {
		if id, _, ok := SplitPilotCredential(cred); !ok || id != "p-0123456789ab" {
			t.Errorf("SplitPilotCredential(%q) = %q %v", cred, id, ok)
		}
		if _, ok := IssuedPilotCredentialID(cred); ok {
			t.Errorf("IssuedPilotCredentialID(%q) accepted", cred)
		}
	}
}

func TestNodeTokenNearMisses(t *testing.T) {
	s := secret43
	for _, bad := range []string{
		"", "nt-", "nt-n-0123abcd", // no dot
		"nt-n-0123abc." + s, "nt-n-0123abcde." + s, // id length
		"nt-n-0123ABCD." + s, "nt-n-0123abcg." + s, // upper-case and non-hex
		"nt-x-0123abcd." + s, "nt-p-0123456789ab." + s, "nt--0123abcd." + s, "nt-0123abcd." + s, // id prefix
		"nt_n-0123abcd." + s, "NT-n-0123abcd." + s, "pc-0123456789ab." + s, "ak-" + s, " nt-n-0123abcd." + s, // token prefix
	} {
		if id, ok := NodeTokenID(bad); ok {
			t.Errorf("NodeTokenID(%q) = %q", bad, id)
		}
		if id, ok := IssuedNodeTokenID(bad); ok {
			t.Errorf("IssuedNodeTokenID(%q) = %q", bad, id)
		}
	}
	for _, bad := range []string{
		"nt-n-0123abcd." + s[:42], "nt-n-0123abcd." + s + "A", // secret length
		"nt-n-0123abcd." + s[:42] + "=", "nt-n-0123abcd." + s[:42] + "+", "nt-n-0123abcd." + s[:42] + "/",
		"nt-n-0123abcd." + s[:42] + ".", "nt-n-0123abcd." + s[:42] + " ", "nt-n-0123abcd." + s[:42] + "\n",
		"nt-n-0123abcd." + s[:41] + "é", "nt-n-0123abcd." + s + "\nX=1",
	} {
		if id, ok := IssuedNodeTokenID(bad); ok {
			t.Errorf("IssuedNodeTokenID(%q) = %q", bad, id)
		}
	}
}

func TestPilotCredentialNearMisses(t *testing.T) {
	s := secret43
	for _, bad := range []string{
		"", "pc-", "pc-0123456789ab", // no dot
		"pc-0123456789a." + s, "pc-0123456789abc." + s[1:], // hex length
		"pc-0123456789AB." + s, "pc-0123456789ag." + s, // upper-case and non-hex
		"pc-p-0123456789ab." + s, "PC-0123456789ab." + s, "nt-n-0123abcd." + s, "Bearer pc-0123456789ab." + s, // prefix
	} {
		if id, _, ok := SplitPilotCredential(bad); ok {
			t.Errorf("SplitPilotCredential(%q) = %q", bad, id)
		}
		if id, ok := IssuedPilotCredentialID(bad); ok {
			t.Errorf("IssuedPilotCredentialID(%q) = %q", bad, id)
		}
	}
	for _, bad := range []string{
		"pc-0123456789ab." + s[:42], "pc-0123456789ab." + s + "A",
		"pc-0123456789ab." + s[:42] + "=", "pc-0123456789ab." + s[:42] + "/", "pc-0123456789ab." + s[:42] + "\n",
	} {
		if id, ok := IssuedPilotCredentialID(bad); ok {
			t.Errorf("IssuedPilotCredentialID(%q) = %q", bad, id)
		}
	}
}

func TestIDs(t *testing.T) {
	for id, want := range map[string]bool{
		"n-0123abcd": true, "a-0123abcd": true, "n-0123ABCD": false, "n-0123abc": false, "n-0123abcde": false,
		"p-0123abcd": false, "x-0123abcd": false, "n0123abcd": false, "": false,
	} {
		if ValidNodeID(id) != want {
			t.Errorf("ValidNodeID(%q) = %v", id, !want)
		}
	}
	if AnonNodeID("n-0123abcd") || !AnonNodeID("a-0123abcd") || AnonNodeID("a-xyz") {
		t.Error("AnonNodeID")
	}
	for id, want := range map[string]bool{
		"p-0123456789ab": true, "p-0123456789AB": false, "p-0123456789a": false, "p-0123456789abc": false,
		"n-0123456789ab": false, "p-0123456789ab\n": false, "": false,
	} {
		if ValidPilotID(id) != want {
			t.Errorf("ValidPilotID(%q) = %v", id, !want)
		}
	}
	for s, want := range map[string]Kind{"ak-x": KindAPIKey, "nt-x": KindNodeToken, "pc-x": KindPilotCredential, "dev-node-token": KindNone, "": KindNone, "NT-x": KindNone} {
		if got := KindOf(s); got != want {
			t.Errorf("KindOf(%q) = %v, want %v", s, got, want)
		}
	}
}

// The pattern sources match every shape the gateway issues, whole and glued to a word, at the secret
// lengths the gateway and its checks use; they do not match the near misses.
func TestCredentialPatterns(t *testing.T) {
	key, _ := NewAPIKey()
	account, _ := NewNodeToken(AccountNodeIDPrefix + "0a1b2c3d")
	anon, _ := NewNodeToken(AnonNodeIDPrefix + "0a1b2c3d")
	_, pilot, _ := NewPilotCredential()
	for _, min := range []int{8, SecretMinLen, SecretLen} {
		for _, c := range []struct {
			pattern string
			tok     string
		}{
			{APIKeyPattern(min), key},
			{NodeTokenPattern(min), account},
			{NodeTokenPattern(min), anon},
			{PilotCredentialPattern(min), pilot},
		} {
			whole := regexp.MustCompile(`^(?:` + c.pattern + `)$`)
			if !whole.MatchString(c.tok) {
				t.Errorf("%s does not match %q", c.pattern, c.tok)
			}
			if got := regexp.MustCompile(c.pattern).FindString("token" + c.tok + " ok"); got != c.tok {
				t.Errorf("%s finds %q glued to a word, want %q", c.pattern, got, c.tok)
			}
		}
	}
	s := secret43
	for pattern, misses := range map[string][]string{
		APIKeyPattern(SecretMinLen):          {"ak-" + s[:SecretMinLen-1], "AK-" + s, "ak_" + s},
		NodeTokenPattern(SecretMinLen):       {"nt-n-0123ABCD." + s, "nt-n-0123abcd" + s, "nt-n-0123abc." + s, "nt-x-0123abcd." + s, "nt-n-0123abcd." + s[:SecretMinLen-1]},
		PilotCredentialPattern(SecretMinLen): {"pc-0123456789AB." + s, "pc-0123456789ab" + s, "pc-0123456789a." + s, "pc-0123456789ab." + s[:SecretMinLen-1]},
	} {
		re := regexp.MustCompile(pattern)
		for _, m := range misses {
			if re.MatchString(m) {
				t.Errorf("%s matches %q", pattern, m)
			}
		}
	}
}
