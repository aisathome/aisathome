// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/gateway/internal/jsonkeys"
)

// configDocs are the documents that describe the gateway's config file: the pages of
// docs/gateway/, and docs/modelcheck.md for model_check.
func configDocs(t *testing.T) []string {
	pages, err := filepath.Glob("../docs/gateway/*.md")
	if err != nil || len(pages) < 10 {
		t.Fatalf("the pages of docs/gateway/ are missing (%d found): %v", len(pages), err)
	}
	return append(pages, "../docs/modelcheck.md")
}

// TestConfigKeysDocumented: every key the gateway reads from its config file (each json tag below
// Config) is named in the docs, so a setting cannot exist only in the code. A key counts as named
// when its own name (the last part of its path) stands as a whole word in code: between backticks or
// in a fenced block, as `idle_timeout_seconds`, `accounts.admins` or "admins": [...] in an example.
// A word runs over letters, digits, "_", "-" and "/", so the "operator" of /operator-terms or the
// "rpm" of the flag -rpm name no key. That is deliberately no more than a name check: it cannot tell two keys of the same name apart
// (`id`, `file`), nor say whether the text is right; it catches the key nobody wrote down.
//
// A new key fails here until it is documented; there is no list of exceptions to add it to.
func TestConfigKeysDocumented(t *testing.T) {
	t.Parallel()
	var code strings.Builder
	docs := configDocs(t)
	for _, path := range docs {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(raw), "`")%2 != 0 { // else prose after the odd one would count as code
			t.Fatalf("%s has an odd number of backticks: one is not closed", path)
		}
		for i, part := range strings.Split(string(raw), "`") { // odd parts are inside backticks (a fence's too)
			if i%2 == 1 {
				code.WriteString(part)
				code.WriteByte('\n')
			}
		}
	}
	words := map[string]bool{}
	for _, w := range regexp.MustCompile(`[A-Za-z0-9_/-]+`).FindAllString(code.String(), -1) {
		words[w] = true
	}
	keys := jsonkeys.Keys(reflect.TypeFor[Config]())
	if len(keys) < 100 {
		t.Fatalf("only %d config keys found: the list is broken", len(keys))
	}
	for _, k := range keys {
		if name := k[strings.LastIndexAny(k, ".]")+1:]; !words[name] {
			t.Errorf("config key %s is not in %s: describe it there, naming it in backticks (`%s`)", k, "docs/gateway/ or docs/modelcheck.md", name)
		}
	}
}
