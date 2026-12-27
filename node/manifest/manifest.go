// Package manifest is a node release's signed manifest: what the release is (its version, its files'
// SHA-256 and size, the model files it pins) and until when it may be installed. A release carries it as
// MANIFEST, signed by the maintainer's offline key in MANIFEST.sig (sshsig.go). The one-line install, the
// installer's --node-release and the node's updater install a release only when its manifest is signed by
// a release key, has not expired and is newer than what is installed.
//
// MANIFEST is plain text, one field a line, so that a shell script reads it with awk and a person reads
// it as it is:
//
//	aisathome-release-manifest 1
//	version v0.12.0
//	released 2027-01-05T10:00:00Z
//	expires 2027-07-04T10:00:00Z
//	sha256sums <sha256> <bytes>
//	file linux-amd64 aisathome-node-bundle-linux-amd64.tar.xz <sha256> <bytes>
//	file windows-amd64 AIsAtHome-node-setup-v0.12.0.exe <sha256> <bytes>
//	model standard Qwen3.8-27B-UD-Q3_K_XL.gguf <sha256> <bytes>
//	model big Qwen3.8-27B-UD-IQ4_XS.gguf <sha256> <bytes>
//	flag <name>
//
// sha256sums is the release's SHA256SUMS, so the signature covers every file it lists. A file line is
// what an installer installs on that platform; a model line is a tier's pinned model (an updater
// compares it with the installed model to know whether an update downloads a new one). A flag is
// something an updater must understand before it installs the release on its own: one it does not
// know means "update by hand" (none are defined yet). Any other line, a field twice, a CR or a
// missing final newline makes the manifest invalid.
//
// SPDX-License-Identifier: Apache-2.0
package manifest

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/release"
)

// Name and SigName are the manifest's and its signature's file names in a release.
const (
	Name    = "MANIFEST"
	SigName = "MANIFEST.sig"
	header  = "aisathome-release-manifest 1"
	maxSize = 16 << 10
)

// Lifetime is how long a manifest may be installed from after it was written: a release that was
// not followed by another within it needs its manifest signed again with a later expiry.
const Lifetime = 180 * 24 * time.Hour

// Platforms are the ones every release ships an installer for: both, or no release.
var Platforms = []string{"linux-amd64", "windows-amd64"}

// FlagFamilyMove says the release's installers move a node that serves the default model family to
// the release's new default (node/setup/tiers.json default_family): they download the new family's
// files and keep the installed model until the new release is healthy. An updater moves such a node on
// its own only with this flag (node/updater Models); an updater that does not know it leaves the release
// for an update by hand, as any unknown flag.
const FlagFamilyMove = "family-move"

// knownFlags are the flags this program understands.
var knownFlags = map[string]bool{FlagFamilyMove: true}

// File is a file of the release: its name in the release, SHA-256 (hex) and size.
type File struct {
	Name   string
	SHA256 string
	Size   int64
}

// Manifest is a parsed MANIFEST.
type Manifest struct {
	Version    string
	Released   time.Time
	Expires    time.Time
	SHA256SUMS File            // Name is SHA256SUMS
	Files      map[string]File // by platform
	Models     map[string]File // by tier
	Flags      []string
}

var (
	tagRE   = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)
	nameRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
	keyRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	hexRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sizeRE  = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
	timeFmt = "2006-01-02T15:04:05Z"
)

// Parse reads a MANIFEST. It checks the form only: Check says whether it may be installed.
func Parse(b []byte) (Manifest, error) {
	m, err := parse(b)
	if err != nil {
		return Manifest{}, fmt.Errorf("release manifest: %w", err)
	}
	return m, nil
}

func parse(b []byte) (Manifest, error) {
	if len(b) > maxSize {
		return Manifest{}, fmt.Errorf("%d bytes is too long", len(b))
	}
	s := string(b)
	if !strings.HasSuffix(s, "\n") || strings.ContainsAny(s, "\r\t") {
		return Manifest{}, errors.New("not LF-terminated plain lines")
	}
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	if lines[0] != header {
		return Manifest{}, fmt.Errorf("first line %q, want %q", lines[0], header)
	}
	m := Manifest{Files: map[string]File{}, Models: map[string]File{}}
	seen := map[string]bool{}
	for i, line := range lines[1:] {
		f := strings.Split(line, " ")
		bad := func(why string) error { return fmt.Errorf("line %d (%q): %s", i+2, line, why) }
		once := func(key string) error {
			if seen[key] {
				return bad("given twice")
			}
			seen[key] = true
			return nil
		}
		switch f[0] {
		case "version":
			if len(f) != 2 || !tagRE.MatchString(f[1]) {
				return Manifest{}, bad("want version vMAJOR.MINOR.PATCH[-pre]")
			}
			if err := once("version"); err != nil {
				return Manifest{}, err
			}
			m.Version = f[1]
		case "released", "expires":
			if len(f) != 2 {
				return Manifest{}, bad("want one time")
			}
			t, err := time.Parse(timeFmt, f[1])
			if err != nil {
				return Manifest{}, bad("want a UTC time such as 2027-01-05T10:00:00Z")
			}
			if err := once(f[0]); err != nil {
				return Manifest{}, err
			}
			if f[0] == "released" {
				m.Released = t
			} else {
				m.Expires = t
			}
		case "sha256sums":
			if len(f) != 3 {
				return Manifest{}, bad("want sha256sums <sha256> <bytes>")
			}
			file, err := parseFile("SHA256SUMS", f[1], f[2])
			if err != nil {
				return Manifest{}, bad(err.Error())
			}
			if err := once("sha256sums"); err != nil {
				return Manifest{}, err
			}
			m.SHA256SUMS = file
		case "file", "model":
			if len(f) != 5 || !keyRE.MatchString(f[1]) || !nameRE.MatchString(f[2]) {
				return Manifest{}, bad("want " + f[0] + " <platform or tier> <name> <sha256> <bytes>")
			}
			file, err := parseFile(f[2], f[3], f[4])
			if err != nil {
				return Manifest{}, bad(err.Error())
			}
			if err := once(f[0] + " " + f[1]); err != nil {
				return Manifest{}, err
			}
			if f[0] == "file" {
				m.Files[f[1]] = file
			} else {
				m.Models[f[1]] = file
			}
		case "flag":
			if len(f) != 2 || !keyRE.MatchString(f[1]) {
				return Manifest{}, bad("want flag <name>")
			}
			if err := once("flag " + f[1]); err != nil {
				return Manifest{}, err
			}
			m.Flags = append(m.Flags, f[1])
		default:
			return Manifest{}, bad("unknown field")
		}
	}
	for _, k := range []string{"version", "released", "expires", "sha256sums"} {
		if !seen[k] {
			return Manifest{}, fmt.Errorf("no %s line", k)
		}
	}
	for _, p := range Platforms {
		if _, ok := m.Files[p]; !ok {
			return Manifest{}, fmt.Errorf("no file for %s", p)
		}
	}
	if !m.Expires.After(m.Released) {
		return Manifest{}, errors.New("expires before it was released")
	}
	return m, nil
}

func parseFile(name, sum, size string) (File, error) {
	if !hexRE.MatchString(sum) {
		return File{}, errors.New("want a lower-case hex SHA-256")
	}
	if !sizeRE.MatchString(size) {
		return File{}, errors.New("want a size in bytes")
	}
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return File{}, err
	}
	return File{Name: name, SHA256: sum, Size: n}, nil
}

// Marshal writes the manifest in its one form: the fields in the order above, files and models by
// platform or tier, flags by name.
func (m Manifest) Marshal() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nversion %s\nreleased %s\nexpires %s\nsha256sums %s %d\n", header, m.Version,
		m.Released.UTC().Format(timeFmt), m.Expires.UTC().Format(timeFmt), m.SHA256SUMS.SHA256, m.SHA256SUMS.Size)
	for _, k := range sortedKeys(m.Files) {
		f := m.Files[k]
		fmt.Fprintf(&b, "file %s %s %s %d\n", k, f.Name, f.SHA256, f.Size)
	}
	for _, k := range sortedKeys(m.Models) {
		f := m.Models[k]
		fmt.Fprintf(&b, "model %s %s %s %d\n", k, f.Name, f.SHA256, f.Size)
	}
	flags := slices.Clone(m.Flags)
	slices.Sort(flags)
	for _, f := range flags {
		fmt.Fprintf(&b, "flag %s\n", f)
	}
	return []byte(b.String())
}

func sortedKeys(m map[string]File) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Why a manifest may not be installed (Check).
var (
	ErrExpired = errors.New("release manifest has expired")
	ErrOlder   = errors.New("release is older than the installed one")
	ErrSame    = errors.New("release is the installed one")
	// ErrNoVersion: the installed program is not a release (a development build), so it is never
	// updated on its own.
	ErrNoVersion = errors.New("the installed program is not a release")
)

// Check says whether a release with this (signed) manifest may replace installed at now: it must not
// have expired, and its version must be newer than installed. installed "" is a machine without a node
// (a fresh install), where only the expiry counts. ErrSame is not a fault: there is nothing to do.
func (m Manifest) Check(installed string, now time.Time) error {
	if !now.Before(m.Expires) {
		return fmt.Errorf("%w: %s expired at %s", ErrExpired, m.Version, m.Expires.UTC().Format(timeFmt))
	}
	if installed == "" {
		return nil
	}
	c, ok := release.Compare(m.Version, installed)
	switch {
	case !ok:
		return fmt.Errorf("%w: %q", ErrNoVersion, installed)
	case c < 0:
		return fmt.Errorf("%w: %s, installed %s", ErrOlder, m.Version, installed)
	case c == 0:
		return ErrSame
	}
	return nil
}

// UnknownFlags are the manifest's flags this program does not understand: an updater installs such a
// release only when a person runs the update.
func (m Manifest) UnknownFlags() []string {
	var out []string
	for _, f := range m.Flags {
		if !knownFlags[f] {
			out = append(out, f)
		}
	}
	return out
}

// Open checks a release's MANIFEST and MANIFEST.sig against the built-in release keys and parses it.
func Open(msg, sig []byte) (Manifest, error) {
	keys, err := Trusted()
	if err != nil {
		return Manifest{}, err
	}
	if _, err := Verify(msg, sig, keys); err != nil {
		return Manifest{}, err
	}
	return Parse(msg)
}
