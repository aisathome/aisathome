// SPDX-License-Identifier: Apache-2.0
package manifest

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	h1 = "1111111111111111111111111111111111111111111111111111111111111111"
	h2 = "2222222222222222222222222222222222222222222222222222222222222222"
)

const sampleManifest = header + `
version v0.12.0
released 2027-01-05T10:00:00Z
expires 2027-07-04T10:00:00Z
sha256sums ` + h1 + ` 1234
file linux-amd64 aisathome-node-bundle-linux-amd64.tar.xz ` + h2 + ` 512000000
file windows-amd64 AIsAtHome-node-setup-v0.12.0.exe ` + h1 + ` 90000000
model big Qwen3.8-27B-UD-IQ4_XS.gguf ` + h2 + ` 14252845984
model standard Qwen3.8-27B-UD-Q3_K_XL.gguf ` + h1 + ` 13146393504
flag later_flag
`

func TestParseRoundTrip(t *testing.T) {
	m, err := Parse([]byte(sampleManifest))
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "v0.12.0" || m.Files["linux-amd64"].Size != 512000000 || m.Models["big"].Name != "Qwen3.8-27B-UD-IQ4_XS.gguf" ||
		m.SHA256SUMS.SHA256 != h1 || m.Expires.Sub(m.Released) != 180*24*time.Hour {
		t.Fatalf("%+v", m)
	}
	if got := string(m.Marshal()); got != sampleManifest {
		t.Fatalf("Marshal:\n%s\nwant\n%s", got, sampleManifest)
	}
}

func TestParseRefuses(t *testing.T) {
	repl := func(old, new string) string {
		if !strings.Contains(sampleManifest, old) {
			t.Fatalf("sample has no %q", old)
		}
		return strings.Replace(sampleManifest, old, new, 1)
	}
	for _, c := range []struct{ name, in string }{
		{"empty", ""},
		{"no final newline", strings.TrimSuffix(sampleManifest, "\n")},
		{"CRLF", strings.ReplaceAll(sampleManifest, "\n", "\r\n")},
		{"tab", repl("version v0.12.0", "version\tv0.12.0")},
		{"other schema", repl(header, "aisathome-release-manifest 2")},
		{"blank line", repl("version v0.12.0\n", "version v0.12.0\n\n")},
		{"unknown field", repl("version v0.12.0\n", "version v0.12.0\nsigner me\n")},
		{"version twice", repl("version v0.12.0\n", "version v0.12.0\nversion v0.13.0\n")},
		{"no version", repl("version v0.12.0\n", "")},
		{"bad version", repl("version v0.12.0", "version 0.12.0")},
		{"dev version", repl("version v0.12.0", "version dev-abc")},
		{"local time", repl("2027-01-05T10:00:00Z", "2027-01-05T10:00:00+01:00")},
		{"no expiry", repl("expires 2027-07-04T10:00:00Z\n", "")},
		{"expires before released", repl("expires 2027-07-04T10:00:00Z", "expires 2027-01-05T09:00:00Z")},
		{"short hash", repl("sha256sums "+h1, "sha256sums 1111")},
		{"upper-case hash", repl("sha256sums "+h1, "sha256sums "+strings.ToUpper(strings.ReplaceAll(h1, "1", "a")))},
		{"size 0", repl(h1+" 1234", h1+" 0")},
		{"size sign", repl(h1+" 1234", h1+" +1234")},
		{"no windows file", repl("file windows-amd64 AIsAtHome-node-setup-v0.12.0.exe "+h1+" 90000000\n", "")},
		{"file twice", repl("file linux-amd64", "file windows-amd64")},
		{"path in name", repl("aisathome-node-bundle-linux-amd64.tar.xz", "../x.tar.xz")},
		{"model twice", repl("model big", "model standard")},
		{"bad flag", repl("flag later_flag", "flag Later")},
		{"extra field", repl("flag later_flag", "flag later_flag now")},
		{"too long", sampleManifest + strings.Repeat("\n", maxSize)},
	} {
		_, err := Parse([]byte(c.in))
		if err == nil {
			t.Errorf("%s: parsed", c.name)
		} else if c.name == "too long" && !strings.Contains(err.Error(), "too long") {
			t.Errorf("too long: %v, want the size limit's error", err)
		}
	}
}

func TestCheck(t *testing.T) {
	m, err := Parse([]byte(sampleManifest))
	if err != nil {
		t.Fatal(err)
	}
	before, after := m.Expires.Add(-time.Second), m.Expires
	for _, c := range []struct {
		installed string
		now       time.Time
		want      error
	}{
		{"", before, nil},
		{"v0.11.0", before, nil},
		{"v0.12.0-rc1", before, nil},
		{"v0.12.0", before, ErrSame},
		{"v0.12.1", before, ErrOlder},
		{"v1.0.0", before, ErrOlder},
		{"dev-0123abcd", before, ErrNoVersion},
		{"", after, ErrExpired},
		{"v0.11.0", after, ErrExpired},
	} {
		if err := m.Check(c.installed, c.now); !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("Check(%q, %v) = %v, want %v", c.installed, c.now, err, c.want)
		}
	}
}

func TestUnknownFlags(t *testing.T) {
	m, err := Parse([]byte(sampleManifest))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.UnknownFlags(); len(got) != 1 || got[0] != "later_flag" {
		t.Fatalf("UnknownFlags = %v", got)
	}
}
