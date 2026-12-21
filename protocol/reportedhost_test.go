// SPDX-License-Identifier: Apache-2.0
package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"  NVIDIA GeForce RTX 4090 ":    "NVIDIA GeForce RTX 4090",
		"Linux\r\n\tUbuntu":             "Linux Ubuntu",
		"a\x00b\x1b[0mc\x7f":            "ab[0mc",
		"evil\u202eexe.txt\u200b\ufeff": "evilexe.txt", // bidi override, zero-width space, BOM
		"bad\xff\xfeutf8":               "badutf8",
		"line\u2028sep\u00a0nbsp":       "line sep nbsp",
		"\ue000private":                 "private",
		"":                              "",
		" \t\n ":                        "",
	} {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
	// Cut to the bound on a character's boundary.
	long := strings.Repeat("é", ReportedHostTextMax) // 2 bytes each
	if got := cleanText(long); len(got) != ReportedHostTextMax || !utf8.ValidString(got) {
		t.Errorf("cut: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	if got := cleanText(strings.Repeat("x", ReportedHostTextMax-1) + " é"); len(got) > ReportedHostTextMax || !utf8.ValidString(got) {
		t.Errorf("cut at a space: %q", got)
	}
}

// The largest ReportedHost that Clean can give fits ReportedHostBodyMax, whatever the characters.
func TestReportedHostBound(t *testing.T) {
	t.Parallel()
	worst := strings.Repeat("<", 1000) // JSON escapes each as \u003c, six bytes
	g := ReportedGPU{Type: worst, Model: worst, Count: ReportedHostCountMax, VRAMMiB: ReportedHostVRAMMax, Driver: worst}
	h := ReportedHost{PlanClass: worst, AppVersion: worst, Platform: worst, OS: worst, OSVersion: worst, Client: worst,
		GPUs: []ReportedGPU{g, g, g, g, g, g}}.Clean()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > ReportedHostBodyMax || len(h.GPUs) != ReportedHostGPUsMax {
		t.Fatalf("%d bytes (bound %d), %d cards", len(b), ReportedHostBodyMax, len(h.GPUs))
	}
	// Out of range: left out; a card with nothing left: dropped; nothing left at all: Empty.
	h = ReportedHost{OS: "\x00", GPUs: []ReportedGPU{{Count: -1, VRAMMiB: ReportedHostVRAMMax + 1}, {Count: ReportedHostCountMax + 1}}}.Clean()
	if !h.Empty() || h.GPUs != nil {
		t.Fatalf("not empty: %+v", h)
	}
}
