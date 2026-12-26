// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
	"strings"
	"testing"
)

// TestDocsCurrent: the endpoint table in docs/gateway/endpoints.md is what routedoc writes now.
func TestDocsCurrent(t *testing.T) {
	raw, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	want, err := generate(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if want != string(raw) {
		t.Fatal("docs/gateway/endpoints.md's endpoint table is out of date: run go generate ./gateway/internal/routedoc")
	}
	_, rest, _ := strings.Cut(want, begin)
	table, _, _ := strings.Cut(rest, end)
	if n := strings.Count(table, "\n| ") - 1; n < 90 { // less the header row
		t.Fatalf("only %d endpoints in the table", n)
	}
}
