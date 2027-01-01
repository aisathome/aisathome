// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/aisathome/aisathome/node/setup"
)

// What the pilot's log says of a card listing that gave no usable GPU, so that the cause can be read
// from the task's public result page: the engine's messages stay in engine.log, in the task's slot
// folder, which the client deletes with the task.
//
// The log is public, and the engine's output names local paths (on Windows with the account's name).
// So the digest is built from an allow-list: counts, names from fixed sets, and the few engine lines
// the patterns below know, rebuilt from their captures with every file cut to its name and every
// free text checked and ended at its first path (safeText). Any other line is only counted ("withheld").

// The digest's limits: how much of the engine's output it reads, the longest line it looks at, the
// engine lines it quotes and how long each may be, and the whole line's size.
const (
	digestRead      = 256 << 10
	digestLineMax   = 1024
	digestSaid      = 4
	digestSaidBytes = 120
	digestBytes     = 800
)

// listDigest is the digest's log attributes (key, value pairs), bounded by digestBytes.
type listDigest []any

// listingError is a card listing's error with its digest. Its text is the error's own: what the
// summary and the volunteer get does not change.
type listingError struct {
	err    error
	digest listDigest
}

func (e *listingError) Error() string { return e.err.Error() }
func (e *listingError) Unwrap() error { return e.err }

// logListing logs the digest of a failed listing, when err has one; check says which listing it was.
func logListing(log *slog.Logger, err error, check string) {
	var le *listingError
	if errors.As(err, &le) && len(le.digest) > 0 {
		log.Error("gpu listing", append([]any{"check", check}, le.digest...)...)
	}
}

// Engine lines the digest may quote, as ggml and llama.cpp write them (ggml-backend-reg.cpp,
// ggml-cuda.cu, ggml-vulkan.cpp) and the Linux loader. Upstream's release builds load their
// backends silently: a ggml-cuda library that cannot be loaded leaves no line at all, only no
// "loaded CUDA backend" line (the digest's "loaded").
var (
	loadedLine   = regexp.MustCompile(`\bload_backend: loaded (\S+) backend from `)
	cudaFound    = regexp.MustCompile(`\bggml_cuda_init: found (\d{1,4}) CUDA devices\b`)
	cudaInitFail = regexp.MustCompile(`\bggml_cuda_init: failed to initialize CUDA: (.*)$`)
	cudaError    = regexp.MustCompile(`^\s*CUDA error: (.*)$`)
	loadFail     = regexp.MustCompile(`\b(?:load_backend|ggml_backend_load_best): failed to load (.+?):(?: (.*))?$`)
	initFail     = regexp.MustCompile(`\bload_backend: failed to initialize backend from (.+?): (.*)$`)
	noInitFn     = regexp.MustCompile(`\bload_backend: failed to find ggml_backend_init in (.+)$`)
	notSupported = regexp.MustCompile(`\bload_backend: backend (.+) is not supported on this system\s*$`)
	vkFound      = regexp.MustCompile(`\bggml_vulkan: Found (\d{1,4}) Vulkan devices\b`)
	vkNone       = regexp.MustCompile(`\bggml_vulkan: No devices found\b`)
	vkOld        = regexp.MustCompile(`\bggml_vulkan: Error: Vulkan 1\.2 required\b`)
	vkError      = regexp.MustCompile(`\bggml_vulkan: error (\w{1,48}) at `)
	soMissing    = regexp.MustCompile(`: error while loading shared libraries: (\S+): (.*)$`)
)

// Names the digest passes on: a backend's or a device kind's, and a library file's.
var (
	shortName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,11}$`)
	libName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,47}\.(?:dll|dylib|so(?:\.\d{1,4}){0,3})$`)
	// plainText is all a quoted text may hold, absStart how a word that is a path starts (safeText);
	// longID is a run that could be a serial number or a GPU's UUID.
	plainText = regexp.MustCompile(`^[A-Za-z0-9 _.,:;()'=+/-]*(?:<path>)?$`)
	absStart  = regexp.MustCompile(`^["'(]?(?:/|[A-Za-z]:[\\/]|\\\\)`)
	longID    = regexp.MustCompile(`(?i)GPU-[0-9a-f]|[0-9a-f]{12,}|(?:[0-9a-f]{4,}-){2,}`)
)

// libFile is the file name of a library the engine named by path, or "a file" when it is not
// plainly one (then nothing of it is passed on).
func libFile(path string) string {
	path = strings.TrimSpace(path)
	if i := strings.LastIndexAny(path, `\/`); i >= 0 {
		path = path[i+1:]
	}
	if !libName.MatchString(path) || longID.MatchString(path) {
		return "a file"
	}
	return path
}

// safeText is a message of the engine fit for the public log, and true; false when it is not
// plainly harmless: anything but ASCII letters, digits and plain punctuation, or a long run of hex
// digits. A path ends it, as "<path>": a folder's name may have spaces, so what follows a path
// could be the rest of one. A word with a separator that does not start a path withholds it all.
func safeText(s string) (string, bool) {
	words := strings.Fields(s)
	for i, w := range words {
		if len(w) == 1 || !strings.ContainsAny(w, `\/`) {
			continue
		}
		if !absStart.MatchString(w) {
			return "", false
		}
		words = append(words[:i:i], "<path>")
		break
	}
	s = strings.Join(words, " ")
	if len(s) > digestSaidBytes || !plainText.MatchString(s) || longID.MatchString(s) {
		return "", false
	}
	return s, true
}

// said is the engine line l as the digest quotes it, with ok; !ok when the line is none of the
// known ones or its text is not safe. read is true for a line the digest takes in another way or
// that says nothing (the listing itself, a loaded backend, a device's line): not counted as withheld.
func said(l string) (quote string, ok, read bool) {
	text := func(prefix, msg string) (string, bool, bool) {
		if msg = strings.TrimSpace(msg); msg == "" {
			return prefix, true, false
		}
		t, safe := safeText(msg)
		if !safe {
			return "", false, false
		}
		return prefix + ": " + t, true, false
	}
	switch {
	case cudaInitFail.MatchString(l):
		return text("ggml_cuda_init: failed to initialize CUDA", cudaInitFail.FindStringSubmatch(l)[1])
	case cudaFound.MatchString(l):
		return "ggml_cuda_init: found " + cudaFound.FindStringSubmatch(l)[1] + " CUDA devices", true, false
	case cudaError.MatchString(l):
		return text("CUDA error", cudaError.FindStringSubmatch(l)[1])
	case initFail.MatchString(l):
		m := initFail.FindStringSubmatch(l)
		return text("failed to initialize backend from "+libFile(m[1]), m[2])
	case loadFail.MatchString(l):
		m := loadFail.FindStringSubmatch(l)
		return text("failed to load "+libFile(m[1]), m[2])
	case noInitFn.MatchString(l):
		return "failed to find ggml_backend_init in " + libFile(noInitFn.FindStringSubmatch(l)[1]), true, false
	case notSupported.MatchString(l):
		return "backend " + libFile(notSupported.FindStringSubmatch(l)[1]) + " is not supported on this system", true, false
	case vkFound.MatchString(l):
		return "ggml_vulkan: found " + vkFound.FindStringSubmatch(l)[1] + " Vulkan devices", true, false
	case vkNone.MatchString(l):
		return "ggml_vulkan: no devices found", true, false
	case vkOld.MatchString(l):
		return "ggml_vulkan: Vulkan 1.2 required", true, false
	case vkError.MatchString(l):
		return "ggml_vulkan: error " + vkError.FindStringSubmatch(l)[1], true, false
	case soMissing.MatchString(l):
		m := soMissing.FindStringSubmatch(l)
		return text("error while loading shared libraries: "+libFile(m[1]), m[2])
	}
	t := strings.TrimSpace(l)
	read = t == "" || t == "Available devices:" || t == "(none)" || deviceLine.MatchString(l) ||
		loadedLine.MatchString(l) || cudaDeviceLine.MatchString(l)
	return "", false, read
}

// assignedShape is the form of the device the BOINC client assigned (the wrapper puts its number in
// CUDA_VISIBLE_DEVICES: job.xml), never its value but for a device number, which the client counts
// from 0 and the result page shows. env is the listing's own environment, which comes after the
// pilot's.
func assignedShape(env []string) string {
	v, set := os.LookupEnv("CUDA_VISIBLE_DEVICES")
	for _, e := range env {
		if rest, ok := strings.CutPrefix(e, "CUDA_VISIBLE_DEVICES="); ok {
			v, set = rest, true
		}
	}
	parts := strings.Split(v, ",")
	number := func(s string) bool { n, err := strconv.Atoi(s); return err == nil && n >= 0 && len(s) <= 3 }
	all := func(is func(string) bool) bool {
		for _, p := range parts {
			if !is(strings.TrimSpace(p)) {
				return false
			}
		}
		return true
	}
	switch {
	case !set:
		return "unset"
	case v == "":
		return "empty"
	case len(parts) == 1 && number(v):
		return "index " + v
	case all(number):
		return fmt.Sprintf("%d indexes", len(parts))
	case all(func(s string) bool { return strings.HasPrefix(s, "GPU-") || strings.HasPrefix(s, "MIG-") }):
		return "uuid"
	}
	return "other"
}

// bundleFiles says which of the libraries a Windows engine needs for its backend are where it looks
// for them: its own beside the program, the driver's in the system folder. Fixed names and yes or
// no only. dir is the engine's folder, sysDir the system's library folder ("" = not looked at).
func bundleFiles(b setup.Backend, dir, sysDir string) string {
	has := func(dir, pattern string) string {
		names, _ := os.ReadDir(dir) // not Glob: the folder's own name may hold its special characters
		for _, n := range names {
			if ok, _ := filepath.Match(pattern, strings.ToLower(n.Name())); ok {
				return "yes"
			}
		}
		return "no"
	}
	var f []string
	if b == setup.Vulkan {
		f = append(f, "ggml-vulkan:"+has(dir, "ggml-vulkan*.dll"))
		if sysDir != "" {
			f = append(f, "vulkan-1:"+has(sysDir, "vulkan-1.dll"))
		}
	} else {
		f = append(f, "ggml-cuda:"+has(dir, "ggml-cuda*.dll"), "cudart:"+has(dir, "cudart64_*.dll"), "cublas:"+has(dir, "cublas64_*.dll"),
			"cublaslt:"+has(dir, "cublaslt64_*.dll"))
		if sysDir != "" {
			f = append(f, "nvcuda:"+has(sysDir, "nvcuda.dll"))
		}
	}
	return strings.Join(f, " ")
}

// systemLibDir is the folder of Windows' own libraries, where a driver puts the ones programs load
// (%SystemRoot%\System32; PrepareEnv sets SystemRoot when the wrapper did not); "" when unknown.
func systemLibDir() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		return filepath.Join(root, "System32")
	}
	return ""
}

// digestListing is the digest of a listing's output (out: the engine's stdout, then its stderr) for
// backend b; assigned and files are the pilot's own facts (assignedShape, bundleFiles; "" = none).
func digestListing(out []byte, b setup.Backend, assigned, files string) listDigest {
	cut := len(out) > digestRead
	if cut {
		out = out[:digestRead]
	}
	var (
		listing  bool
		kinds    = map[string]int{}
		loaded   []string
		quotes   []string
		withheld int
	)
	seen := map[string]bool{}
	for _, raw := range bytes.Split(out, []byte("\n")) {
		if len(raw) > digestLineMax {
			withheld++
			continue
		}
		l := strings.TrimRight(string(raw), "\r")
		if strings.TrimSpace(l) == "Available devices:" {
			listing = true
		}
		if m := loadedLine.FindStringSubmatch(l); m != nil {
			if name := m[1]; shortName.MatchString(name) && !seen["loaded "+name] && len(loaded) < 8 {
				seen["loaded "+name] = true
				loaded = append(loaded, name)
			}
		}
		q, ok, read := said(l)
		switch {
		case ok && seen[q]:
		case ok && len(quotes) < digestSaid:
			seen[q] = true
			quotes = append(quotes, q)
		case !read:
			withheld++
		}
	}
	for _, d := range listedDevices(out) {
		kind := strings.TrimRight(d.Name, "0123456789")
		if !shortName.MatchString(kind) {
			kind = "other"
		}
		kinds[kind]++
	}
	listed := "none"
	if len(kinds) > 0 {
		var k []string
		for name, n := range kinds {
			k = append(k, name+":"+strconv.Itoa(n))
		}
		sort.Strings(k)
		listed = strings.Join(k[:min(len(k), 6)], " ")
	} else if !listing {
		listed = "no listing"
	}
	d := listDigest{"backend", string(b), "listed", listed, "loaded", "none"}
	if len(loaded) > 0 {
		d[len(d)-1] = strings.Join(loaded, " ")
	}
	if assigned != "" {
		d = append(d, "assigned", assigned)
	}
	if files != "" {
		d = append(d, "files", files)
	}
	// The quoted lines last, and fewer of them when the whole would be too long.
	size := 0
	for _, v := range d {
		size += len(fmt.Sprint(v)) + 4
	}
	for len(quotes) > 0 && size+len(strings.Join(quotes, " | ")) > digestBytes-64 {
		quotes = quotes[:len(quotes)-1]
		withheld++
	}
	if len(quotes) > 0 {
		d = append(d, "engine", strings.Join(quotes, " | "))
	}
	d = append(d, "withheld", withheld)
	if cut {
		d = append(d, "cut", true)
	}
	return d
}
