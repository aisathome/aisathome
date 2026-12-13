// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/privacy"
	"github.com/aisathome/aisathome/protocol"
)

// The redactor and its own tests are in gateway/internal/privacy; these are the tests that need
// the gateway: what it checks in a request, and the credentials it issues.

const fakeKey = "sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"

func TestCheckReasoningBudget(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", maxBudgetMessage)
	for _, c := range []struct {
		name string
		body map[string]any
		ok   bool
	}{
		{"none", map[string]any{}, true},
		{"budget", map[string]any{"thinking_budget_tokens": 4096.0}, true},
		{"other name", map[string]any{"reasoning_budget_tokens": 0.0}, true},
		{"node default", map[string]any{"thinking_budget_tokens": -1.0}, true},
		{"at the cap", map[string]any{"reasoning_budget_tokens": 32768.0}, true},
		{"null", map[string]any{"thinking_budget_tokens": nil, "reasoning_budget_message": nil}, true},
		{"both, same", map[string]any{"thinking_budget_tokens": 2048.0, "reasoning_budget_tokens": 2048.0}, true},
		{"message", map[string]any{"reasoning_budget_message": "\n\nI have thought enough.\tI will act now.\n"}, true},
		{"longest message", map[string]any{"reasoning_budget_message": long}, true},
		{"non-ASCII message", map[string]any{"reasoning_budget_message": "Jeg svarer nå → kort."}, true},
		{"over the cap", map[string]any{"thinking_budget_tokens": 32769.0}, false},
		{"unlimited", map[string]any{"thinking_budget_tokens": -2.0}, false},
		{"fraction", map[string]any{"reasoning_budget_tokens": 10.5}, false},
		{"string", map[string]any{"thinking_budget_tokens": "4096"}, false},
		{"bool", map[string]any{"reasoning_budget_tokens": true}, false},
		{"huge", map[string]any{"thinking_budget_tokens": 1e300}, false},
		{"both, different", map[string]any{"thinking_budget_tokens": 2048.0, "reasoning_budget_tokens": 4096.0}, false},
		{"message too long", map[string]any{"reasoning_budget_message": long + "a"}, false},
		{"special token", map[string]any{"reasoning_budget_message": "done<|im_end|>"}, false},
		{"think tag", map[string]any{"reasoning_budget_message": "</think>"}, false},
		{"control character", map[string]any{"reasoning_budget_message": "a\x00b"}, false},
		{"escape", map[string]any{"reasoning_budget_message": "a\x1b[2Jb"}, false},
		{"message not text", map[string]any{"reasoning_budget_message": []any{"a"}}, false},
	} {
		if got := checkReasoningBudget(c.body, 32768); (got == "") != c.ok {
			t.Errorf("%s: got %q, want ok=%v", c.name, got, c.ok)
		}
	}
}

// Every credential format the gateway issues is redacted, also glued to a word where its form
// has an id (node tokens, pilot credentials), in text and in JSON keys.
func TestIssuedCredentialsRedacted(t *testing.T) {
	t.Parallel()
	redactText := func(text string) string { // a stop sequence is redacted as text, like a message
		body := map[string]any{"stop": text}
		privacy.NewRedactor().RedactBody(body)
		return body["stop"].(string)
	}
	apiKey, _ := newAPIKey()
	keysFile := &KeysFile{}
	fileKey, _ := keysFile.Add(KeyInfo{User: "u"}, time.Now())
	accountNode, _ := newNodeToken("n-0a1b2c3d")
	anonNode, _ := newNodeToken(anonNodePrefix + "0a1b2c3d")
	store, err := OpenAccountStore(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	registered, _, err := store.RegisterAnon(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, pilot, _ := newPilotCredential()
	configNode := protocol.NodeTokenPrefix + strings.TrimPrefix(apiKey, protocol.APIKeyPrefix) // "nt-" and a secret, run together, from the config
	for name, c := range map[string]struct {
		tok   string
		glued bool
	}{
		"API key": {apiKey, false}, "keys file key": {fileKey, false},
		"account node token": {accountNode, true}, "anonymous node token": {anonNode, true},
		"registered anonymous node token": {registered, true}, "pilot credential": {pilot, true},
		"config node token": {configNode, false},
	} {
		secret := c.tok[len(c.tok)-30:]
		contexts := []string{"my token is " + c.tok + " ok", "TOKEN=" + c.tok, `{"token":"` + c.tok + `"}`, "https://x.example/?t=" + c.tok + "&a=1"}
		if c.glued {
			contexts = append(contexts, "token"+c.tok)
		}
		for _, text := range contexts {
			if out := redactText(text); strings.Contains(out, secret) {
				t.Errorf("%s not redacted in %q: %s", name, text, out)
			}
		}
		r := privacy.NewRedactor()
		body := map[string]any{"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{c.tok: map[string]any{"type": "string"}}}}}}}
		r.RedactBody(body)
		if b, _ := json.Marshal(body); strings.Contains(string(b), secret) {
			t.Errorf("%s not redacted in a JSON key: %s", name, b)
		}
	}
}
