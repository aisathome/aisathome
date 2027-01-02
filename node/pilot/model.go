// The model file's check: BOINC brings the model as a sticky file checked only against the MD5 in
// the work unit, which comes from the project's server, not from the code-signed app files. The
// pilot checks the file against the SHA-256 pinned in its own tier table (node/setup/tiers.json)
// before it starts the engine, as the installer does after its download.
//
// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// modelCacheFile, in the engine folder next to speedCacheFile, remembers model files whose SHA-256
// matched, by path, and the SHA-256 they matched: hashing 13-14 GB takes from half a minute to a
// few minutes, and the sticky file stays the same for every task that uses it. A file that changed,
// or a new pin, is hashed again. A mismatch is not remembered.
//
// "Changed" is the file's size, modification time (ns), identity (the inode, or on Windows the
// volume and file index) and change time (ctime, ns; on Windows ChangeTime). The modification time
// alone is not enough: a program can write the file in place and set it back (utimensat), as
// `touch -r` does. The change time it cannot set back on Linux: any write, chmod, chown or new link
// sets it to now, and no call sets it otherwise; only root changing the clock, or writing the disk
// under the file system, gets past it, and either can as well replace the engine unpacked in the
// same folder, which no cache guards. (Windows lets a program set ChangeTime; the BOINC pilot runs
// on Linux.) The change time has the clock tick's resolution, a few ms: a write within the same
// tick as the file's last change before the check would go unseen, and the check of a 13-14 GB
// file outlasts that tick many times over. The cost is a hash too many: a chmod, a hard link or a
// backup tool that resets access times changes the ctime too, and the next pilot hashes the file
// again (a minute, once), which errs on the safe side. Re-hashing on every task would cost that
// minute on every task start instead.
const (
	modelCacheFile = "model-checks.json"
	modelCacheMax  = 8
	hashChunk      = 4 << 20 // bytes read between checks for SIGTERM
)

// modelPass is a model file whose SHA-256 matched.
type modelPass struct {
	SHA256  string    `json:"sha256"`
	Size    int64     `json:"size"`
	ModTime int64     `json:"mtime_ns"`
	Change  int64     `json:"ctime_ns"`
	FileID  string    `json:"file_id"`
	At      time.Time `json:"at"`
}

// fileState is what a modelPass holds of the file.
type fileState struct {
	Size    int64
	ModTime int64
	Change  int64
	FileID  string
}

func (p modelPass) matches(st fileState, sha string) bool {
	return p.SHA256 == sha && p.Size == st.Size && p.ModTime == st.ModTime && p.Change == st.Change &&
		p.FileID == st.FileID && st.FileID != ""
}

// statOpen is the open file's size, modification time, identity and change time (FileID "" when
// the system gives none, and then nothing is remembered).
func statOpen(f *os.File) (fileState, error) {
	fi, err := f.Stat()
	if err != nil {
		return fileState{}, err
	}
	id, change, err := fileID(f, fi)
	if err != nil {
		id, change = "", 0
	}
	return fileState{Size: fi.Size(), ModTime: fi.ModTime().UnixNano(), Change: change, FileID: id}, nil
}

// statPath is statOpen of the file now at path.
func statPath(path string) (fileState, error) {
	f, err := os.Open(path)
	if err != nil {
		return fileState{}, err
	}
	defer f.Close()
	return statOpen(f)
}

func readModelCache(dir string) map[string]modelPass {
	m := map[string]modelPass{}
	if dir == "" {
		return m
	}
	if b, err := os.ReadFile(filepath.Join(dir, modelCacheFile)); err == nil {
		if json.Unmarshal(b, &m) != nil || m == nil { // junk, or "null"
			m = map[string]modelPass{}
		}
	}
	return m
}

// rememberModel records p for the file at key, under the cache's lock, keeping the newest
// modelCacheMax entries.
func rememberModel(dir, key string, p modelPass) error {
	if dir == "" {
		return nil
	}
	unlock, err := lockCache(dir, modelCacheFile)
	if err != nil {
		return err
	}
	defer unlock()
	m := readModelCache(dir)
	m[key] = p
	for len(m) > modelCacheMax {
		oldest := ""
		for k, v := range m {
			if oldest == "" || v.At.Before(m[oldest].At) {
				oldest = k
			}
		}
		delete(m, oldest)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeCache(dir, modelCacheFile, b)
}

// pathless drops the paths from a file error (fs.PathError, os.LinkError from a rename): the
// pilot's errors reach its log and summary, which the project shows on its public result page, and
// a path can name the volunteer.
func pathless(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// hashFile is the SHA-256 of f from where it stands, hex. It stops when ctx ends.
func hashFile(ctx context.Context, f io.Reader) (string, error) {
	h := sha256.New()
	buf := make([]byte, hashChunk)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// tierPin is a tier's pinned model file, or with Kind "drafter" its draft model's.
type tierPin struct {
	Tier string
	Kind string // what the file is, for messages: "model" when empty, or "drafter"
	setup.Model
}

// kind is what the pins' file is, for messages ("model" or "drafter").
func pinKind(pins []tierPin) string {
	if len(pins) > 0 && pins[0].Kind != "" {
		return pins[0].Kind
	}
	return "model"
}

// modelPins are the pinned files the model may be: the named tier's (of any family: the name implies
// it), or with TierAuto every tier's.
func modelPins(name string, pinOf func(setup.Tier) setup.Model) ([]tierPin, error) {
	var pins []tierPin
	for _, t := range setup.AllTiers {
		if name == TierAuto || t.Name == name {
			pins = append(pins, tierPin{Tier: t.Name, Model: pinOf(t)})
		}
	}
	if len(pins) == 0 {
		return nil, fmt.Errorf("unknown tier %q", name)
	}
	return pins, nil
}

// pinsText says what pins have of each: "the big tier's file has 14000000000" (what returns the
// size or the SHA-256 of a pin).
func pinsText(pins []tierPin, what func(tierPin) string) string {
	var parts []string
	file := "file"
	if k := pinKind(pins); k != "model" {
		file = k + " file"
	}
	for _, p := range pins {
		parts = append(parts, fmt.Sprintf("the %s tier's %s has %s", p.Tier, file, what(p)))
	}
	return strings.Join(parts, ", ")
}

func pinTiers(pins []tierPin) string {
	var names []string
	for _, p := range pins {
		names = append(names, p.Tier)
	}
	return strings.Join(names, ",")
}

// modelHashed runs when checkModel has read the file through: a test's hook, to change the file then.
var modelHashed = func(path string) {}

// checkModel checks the model file at path against pins, the files it may be: its size, then its
// SHA-256, unless the cache in dir ("" = none) holds a match for this very file and one of the
// pins. It returns the SHA-256 the file matched. A file that changed while it was hashed, or was
// replaced at path, is refused: the engine opens the file by its path. A match is remembered. The
// log says when hashing starts and how long it took. It returns ctx's error when ctx ends during
// the hash.
func checkModel(ctx context.Context, dir, path string, pins []tierPin, now func() time.Time, log *slog.Logger) (string, error) {
	kind := pinKind(pins)
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", kind, pathless(err))
	}
	defer f.Close()
	before, err := statOpen(f)
	if err != nil {
		return "", fmt.Errorf("%s: %w", kind, pathless(err))
	}
	var sized []tierPin
	for _, p := range pins {
		if p.Size == before.Size {
			sized = append(sized, p)
		}
	}
	if len(sized) == 0 {
		return "", fmt.Errorf("the %s file has %d bytes; %s: the task brought another file", kind, before.Size,
			pinsText(pins, func(p tierPin) string { return strconv.FormatInt(p.Size, 10) }))
	}
	key := filepath.Clean(path)
	if p, ok := readModelCache(dir)[key]; ok {
		for _, c := range sized {
			if p.matches(before, c.SHA256) {
				log.Info(kind+" file checked before", "tier", c.Tier, "sha256", c.SHA256, "checked_at", p.At.UTC().Format(time.RFC3339))
				return c.SHA256, nil
			}
		}
	}
	log.Info("checking the "+kind+" file's SHA-256", "tier", pinTiers(sized), "bytes", before.Size)
	start := time.Now()
	sum, err := hashFile(ctx, f)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s: %w", kind, pathless(err))
	}
	took := time.Since(start)
	modelHashed(path)
	var match *tierPin
	for i := range sized {
		if sized[i].SHA256 == sum {
			match = &sized[i]
			break
		}
	}
	if match == nil {
		log.Info(kind+" file hashed", "took", took.Round(10*time.Millisecond))
		return "", fmt.Errorf("the %s file's SHA-256 is %s; %s: the file is damaged or not the pinned %s", kind, sum,
			pinsText(sized, func(p tierPin) string { return p.SHA256 }), kind)
	}
	// The bytes hashed must be the bytes the engine will open by path: the same file, unchanged.
	after, err := statOpen(f)
	if err == nil && after == before {
		after, err = statPath(path)
	}
	if err != nil || after != before {
		return "", fmt.Errorf("the %s file changed while it was checked: refused", kind)
	}
	log.Info(kind+" file checked", "tier", match.Tier, "sha256", sum, "took", took.Round(10*time.Millisecond),
		"mb_s", int(float64(before.Size)/max(took.Seconds(), 1e-3)/1e6))
	if before.FileID == "" {
		return sum, nil
	}
	if err := rememberModel(dir, key, modelPass{SHA256: sum, Size: before.Size, ModTime: before.ModTime,
		Change: before.Change, FileID: before.FileID, At: now()}); err != nil {
		log.Warn("model check not remembered", "err", pathless(err))
	}
	return sum, nil
}
