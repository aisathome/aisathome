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
	"time"

	"github.com/aisathome/aisathome/node/setup"
)

// modelCacheFile, in the engine folder next to speedCacheFile, remembers model files whose SHA-256
// matched, by path, size, modification time and file identity (the inode, or on Windows the volume
// and file index) and the SHA-256 they matched: hashing 13-14 GB takes from half a minute to a few
// minutes, and the sticky file stays the same for every task that uses it. A file that changed in
// any of these, or a new pin, is hashed again. A mismatch is not remembered.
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
	FileID  string    `json:"file_id"`
	At      time.Time `json:"at"`
}

// fileState is what a modelPass holds of the file.
type fileState struct {
	Size    int64
	ModTime int64
	FileID  string
}

func (p modelPass) matches(st fileState, sha string) bool {
	return p.SHA256 == sha && p.Size == st.Size && p.ModTime == st.ModTime && p.FileID == st.FileID && st.FileID != ""
}

// statOpen is the open file's size, modification time and identity (fileID; "" when the system
// gives none, and then nothing is remembered).
func statOpen(f *os.File) (fileState, error) {
	fi, err := f.Stat()
	if err != nil {
		return fileState{}, err
	}
	id, err := fileID(f, fi)
	if err != nil {
		id = ""
	}
	return fileState{Size: fi.Size(), ModTime: fi.ModTime().UnixNano(), FileID: id}, nil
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

// pathless drops the path from a file error: the pilot's errors reach its log and summary, which
// the project shows on its public result page, and a path can name the volunteer.
func pathless(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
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

// checkModel checks the model file at path against the tier's pin: its size, then its SHA-256,
// unless the cache in dir ("" = none) holds a match for this very file and pin. A match is
// remembered when the file did not change while it was hashed. The log says when hashing starts
// and how long it took. It returns ctx's error when ctx ends during the hash.
func checkModel(ctx context.Context, dir, path, tier string, pin setup.Model, now func() time.Time, log *slog.Logger) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("model: %w", pathless(err))
	}
	defer f.Close()
	before, err := statOpen(f)
	if err != nil {
		return fmt.Errorf("model: %w", pathless(err))
	}
	if before.Size != pin.Size {
		return fmt.Errorf("the model file has %d bytes; the %s tier's file has %d: the task brought another file", before.Size, tier, pin.Size)
	}
	key := filepath.Clean(path)
	if p, ok := readModelCache(dir)[key]; ok && p.matches(before, pin.SHA256) {
		log.Info("model file checked before", "tier", tier, "sha256", pin.SHA256, "checked_at", p.At.UTC().Format(time.RFC3339))
		return nil
	}
	log.Info("checking the model file's SHA-256", "tier", tier, "bytes", before.Size)
	start := time.Now()
	sum, err := hashFile(ctx, f)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("model: %w", pathless(err))
	}
	took := time.Since(start)
	if sum != pin.SHA256 {
		log.Info("model file hashed", "took", took.Round(10*time.Millisecond))
		return fmt.Errorf("the model file's SHA-256 is %s; the %s tier's file has %s: the file is damaged or not the pinned model", sum, tier, pin.SHA256)
	}
	log.Info("model file checked", "tier", tier, "sha256", sum, "took", took.Round(10*time.Millisecond),
		"mb_s", int(float64(before.Size)/max(took.Seconds(), 1e-3)/1e6))
	if after, err := statOpen(f); err != nil || after != before {
		log.Warn("the model file changed while it was hashed; not remembered")
		return nil
	}
	if before.FileID == "" {
		return nil
	}
	if err := rememberModel(dir, key, modelPass{SHA256: sum, Size: before.Size, ModTime: before.ModTime,
		FileID: before.FileID, At: now()}); err != nil {
		log.Warn("model check not remembered", "err", pathless(err))
	}
	return nil
}
