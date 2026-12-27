// Command write-manifest writes a release's MANIFEST (unsigned) from its built files, for the release
// workflow, or gives an existing one a new expiry (-renew) before it is signed again.
//
//	go run ./node/manifest/write-manifest -version v0.12.0 [-files-version <version>] -dir dist [-install-sh <install.sh>]
//	go run ./node/manifest/write-manifest -renew MANIFEST
//
// The files are dist/SHA256SUMS, the Linux bundle and the versioned Windows installer; every file
// SHA256SUMS lists is checked against it first. The model lines come from install.sh's tier pins.
// The signature is made elsewhere, by the maintainer, with the offline key (docs/RELEASING.md).
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/manifest"
)

func main() {
	version := flag.String("version", "", "the release's tag, vMAJOR.MINOR.PATCH[-pre]")
	filesVersion := flag.String("files-version", "", "the version in the files' names, if not -version (a dry run's dev-<commit>)")
	dir := flag.String("dir", "", "the release's files (dist/), with SHA256SUMS; MANIFEST is written there")
	installSh := flag.String("install-sh", "node/packaging/linux/install.sh", "install.sh, for the model pins")
	renew := flag.String("renew", "", "give this MANIFEST a new expiry (now + the lifetime) and write it back")
	flag.Parse()
	now := time.Now().UTC().Truncate(time.Second)
	var err error
	switch {
	case *renew != "" && *version == "" && *dir == "":
		err = renewFile(*renew, now)
	case *renew == "" && *version != "" && *dir != "":
		var m manifest.Manifest
		fv := *filesVersion
		if fv == "" {
			fv = *version
		}
		if m, err = build(*version, fv, *dir, *installSh, now); err == nil {
			err = os.WriteFile(filepath.Join(*dir, manifest.Name), m.Marshal(), 0o644)
		}
	default:
		err = errors.New("give -version and -dir, or -renew alone")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "write-manifest:", err)
		os.Exit(1)
	}
}

func renewFile(path string, now time.Time) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m, err := manifest.Parse(b)
	if err != nil {
		return err
	}
	m.Expires = now.Add(manifest.Lifetime)
	return os.WriteFile(path, m.Marshal(), 0o644)
}

// installers are the file each platform installs, by version.
func installers(version string) map[string]string {
	return map[string]string{
		"linux-amd64":   "aisathome-node-bundle-linux-amd64.tar.xz",
		"windows-amd64": "AIsAtHome-node-setup-" + version + ".exe",
	}
}

func build(version, filesVersion, dir, installSh string, now time.Time) (manifest.Manifest, error) {
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return manifest.Manifest{}, err
	}
	listed, err := checkSums(dir, sums)
	if err != nil {
		return manifest.Manifest{}, err
	}
	d := sha256.Sum256(sums)
	m := manifest.Manifest{
		Version:    version,
		Released:   now,
		Expires:    now.Add(manifest.Lifetime),
		SHA256SUMS: manifest.File{Name: "SHA256SUMS", SHA256: hex.EncodeToString(d[:]), Size: int64(len(sums))},
		Files:      map[string]manifest.File{},
	}
	for platform, name := range installers(filesVersion) {
		f, ok := listed[name]
		if !ok {
			return manifest.Manifest{}, fmt.Errorf("SHA256SUMS does not list %s (%s): both platforms, or no release", name, platform)
		}
		m.Files[platform] = f
	}
	sh, err := os.ReadFile(installSh)
	if err != nil {
		return manifest.Manifest{}, err
	}
	if m.Models, err = modelPins(sh); err != nil {
		return manifest.Manifest{}, err
	}
	// The written form must read back as the same manifest: Parse is what every reader runs.
	back, err := manifest.Parse(m.Marshal())
	if err != nil {
		return manifest.Manifest{}, err
	}
	return back, nil
}

// checkSums hashes every file SHA256SUMS lists and returns them by name.
func checkSums(dir string, sums []byte) (map[string]manifest.File, error) {
	out := map[string]manifest.File{}
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok || len(sum) != 64 || name == "" || strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("SHA256SUMS line %q", sc.Text())
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != sum {
			return nil, fmt.Errorf("%s: sha256 %s, SHA256SUMS says %s", name, got, sum)
		}
		out[name] = manifest.File{Name: name, SHA256: sum, Size: n}
	}
	if len(out) == 0 {
		return nil, errors.New("SHA256SUMS lists nothing")
	}
	return out, sc.Err()
}

// The tier pins in install.sh's tier_model: `<tier>) echo "$base/<file> <sha256> <bytes>" ;;`.
var pinRE = regexp.MustCompile(`(?m)^\s*([a-z0-9][a-z0-9_-]*)\) echo "\$base/([^ "/]+) ([0-9a-f]{64}) ([0-9]+)" ;;$`)

func modelPins(sh []byte) (map[string]manifest.File, error) {
	s := string(sh)
	i := strings.Index(s, "\ntier_model() {\n")
	j := strings.Index(s[max(i, 0):], "\n}\n")
	if i < 0 || j < 0 {
		return nil, errors.New("install.sh: no tier_model function")
	}
	out := map[string]manifest.File{}
	for _, p := range pinRE.FindAllStringSubmatch(s[i:i+j], -1) {
		var n int64
		if _, err := fmt.Sscan(p[4], &n); err != nil {
			return nil, err
		}
		out[p[1]] = manifest.File{Name: p[2], SHA256: p[3], Size: n}
	}
	// The default family's tiers, whatever their names (a move of the default renames them).
	if len(out) == 0 {
		return nil, errors.New("install.sh: no tier model pins")
	}
	return out, nil
}
