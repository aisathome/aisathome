// The gateway's science records store: an embedded SQLite database,
// state_dir/science.db, for the records that are not tasks: campaigns and external results
// (campaigns.go), connector pilots and their credit (pilots.go), connector requests
// (connector_requests.go), and later others of the same kind.
// Tasks stay one JSON file each (internal/taskq).
//
// The driver is pure Go (modernc.org/sqlite), so the gateway still builds without cgo for any
// platform. One connection, so writes never meet SQLITE_BUSY inside the gateway; the database is in
// WAL mode with synchronous=FULL (a few writes a minute at most: every change is on disk when its
// call answers); its temporary data stays in memory (a container's root may be read-only). Without a
// state_dir the database is in memory, like the rest of the state.
//
// Schema: versioned in code (scienceMigrations), applied in order at open, each in a transaction
// with PRAGMA user_version. A database from a newer gateway (a higher user_version) is refused, so
// a rollback never writes into a schema it does not know: restore the backup copy or start the
// newer gateway again.
//
// secure_delete is on, so values the gateway blanks (connector requests' addresses, password hashes
// and keys) are overwritten in the file, not left in free pages; the daily copies are scrubbed of
// open requests' values too (scrubCopy).
//
// Backup: the data volume's daily snapshots hold the database and its WAL, which SQLite recovers
// like a crash. Besides that, once a UTC day the gateway writes a clean copy beside it with VACUUM
// INTO (science-YYYY-MM-DD.db) and keeps the newest scienceBackupsKept copies, so every snapshot
// also holds a consistent file that opens on its own. To restore: stop the gateway, replace
// science.db with a copy (and delete science.db-wal and science.db-shm), start it. Restore the accounts
// file from the same snapshot with it: a connector request the copy holds as verified is finished
// against the accounts file at start (connector_requests.go), and a newer accounts file could have a
// link the operator removed since put back, or a newer attach key replaced by the copy's.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver, pure Go
)

const (
	// ScienceDBFile is the database's name in state_dir.
	ScienceDBFile = "science.db"
	// scienceBackupsKept: the daily VACUUM INTO copies kept beside the database.
	scienceBackupsKept = 2
	// scienceBackupCheck: how often the gateway checks whether today's copy exists.
	scienceBackupCheck  = time.Hour
	scienceBackupPrefix = "science-"
	scienceBackupSuffix = ".db"
)

// scienceMigrations are the schema's versions: migration i takes the database from user_version i
// to i+1. Append only; never change one that has shipped. Their number is published as data in
// science_schema.json, which deployments read: a new migration raises it there too
// (science_schema_test.go).
var scienceMigrations = []string{
	// 1: campaigns, their items, external results (campaigns.go). Times are RFC 3339 UTC text with
	// seconds ("2026-11-17T20:15:00Z"), which sorts as it reads.
	`CREATE TABLE campaigns (
		project    TEXT NOT NULL,
		id         TEXT NOT NULL,
		title      TEXT NOT NULL DEFAULT '',
		status     TEXT NOT NULL CHECK (status IN ('preparing', 'running', 'finished')),
		started_at TEXT,
		ended_at   TEXT,
		labels     TEXT NOT NULL DEFAULT '{}',
		text       TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (project, id)
	) WITHOUT ROWID;
	CREATE TABLE campaign_items (
		project  TEXT NOT NULL,
		campaign TEXT NOT NULL,
		pos      INTEGER NOT NULL,
		id       TEXT NOT NULL,
		title    TEXT NOT NULL DEFAULT '',
		url      TEXT NOT NULL DEFAULT '',
		role     TEXT NOT NULL DEFAULT '',
		labels   TEXT NOT NULL DEFAULT '{}',
		PRIMARY KEY (project, campaign, id),
		FOREIGN KEY (project, campaign) REFERENCES campaigns (project, id) ON DELETE CASCADE
	) WITHOUT ROWID;
	CREATE TABLE results (
		project      TEXT NOT NULL,
		id           TEXT NOT NULL,
		source       TEXT NOT NULL,
		external_id  TEXT NOT NULL,
		campaign     TEXT,
		item         TEXT NOT NULL DEFAULT '',
		task         TEXT NOT NULL DEFAULT '',
		url          TEXT NOT NULL DEFAULT '',
		state        TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'rejected', 'error')),
		verdict      TEXT NOT NULL DEFAULT '',
		labels       TEXT NOT NULL DEFAULT '{}',
		submitted_at TEXT NOT NULL,
		verdict_at   TEXT,
		created_at   TEXT NOT NULL,
		updated_at   TEXT NOT NULL,
		PRIMARY KEY (project, id),
		UNIQUE (project, source, external_id),
		FOREIGN KEY (project, campaign) REFERENCES campaigns (project, id)
	) WITHOUT ROWID;
	CREATE INDEX results_by_time ON results (project, submitted_at, id);
	CREATE INDEX results_by_campaign ON results (project, campaign);`,
	// 2: connector pilots and their credit (pilots.go). Times are fixed-width RFC 3339 UTC text with
	// milliseconds ("2026-11-18T15:31:54.000Z"), which sorts as it reads.
	`CREATE TABLE pilots (
		id                 TEXT NOT NULL PRIMARY KEY,
		connector          TEXT NOT NULL,
		cred_sha256        TEXT NOT NULL UNIQUE,
		state              TEXT NOT NULL CHECK (state IN ('created', 'bound', 'connected', 'disconnected', 'ended')),
		deadline           TEXT NOT NULL,
		ext_user           TEXT NOT NULL DEFAULT '',
		ext_host           TEXT NOT NULL DEFAULT '',
		ext_team           TEXT NOT NULL DEFAULT '',
		account            TEXT NOT NULL DEFAULT '',
		created_at         TEXT NOT NULL,
		bound_at           TEXT,
		first_connected_at TEXT,
		connected_at       TEXT,
		disconnected_at    TEXT,
		seen_at            TEXT,
		ended_at           TEXT,
		close_reason       TEXT NOT NULL DEFAULT '',
		end_reason         TEXT NOT NULL DEFAULT '',
		connections        INTEGER NOT NULL DEFAULT 0,
		served_ms          INTEGER NOT NULL DEFAULT 0,
		requests           INTEGER NOT NULL DEFAULT 0,
		failed             INTEGER NOT NULL DEFAULT 0,
		self_served        INTEGER NOT NULL DEFAULT 0,
		prompt_tokens      INTEGER NOT NULL DEFAULT 0,
		cached_tokens      INTEGER NOT NULL DEFAULT 0,
		completion_tokens  INTEGER NOT NULL DEFAULT 0,
		metered            REAL NOT NULL DEFAULT 0,
		credit             REAL NOT NULL DEFAULT 0,
		withheld           TEXT NOT NULL DEFAULT '',
		agent              TEXT NOT NULL DEFAULT ''
	) WITHOUT ROWID;
	CREATE INDEX pilots_by_state ON pilots (connector, state, created_at);
	CREATE INDEX pilots_by_account ON pilots (account);
	CREATE TABLE pilot_credit_days (
		account TEXT NOT NULL,
		day     TEXT NOT NULL,
		credit  REAL NOT NULL DEFAULT 0,
		PRIMARY KEY (account, day)
	) WITHOUT ROWID;`,
	// 3: connector requests (connector_requests.go): what a signed-in person asked a connector to do
	// for their account. The address, password hash and key are kept only while a step needs them,
	// then blanked; finished requests are deleted after connectorRequestKeep. Times as in 2.
	`CREATE TABLE connector_requests (
		id           TEXT NOT NULL PRIMARY KEY,
		connector    TEXT NOT NULL,
		kind         TEXT NOT NULL CHECK (kind IN ('create_link', 'claim', 'set_email')),
		account      TEXT NOT NULL,
		state        TEXT NOT NULL CHECK (state IN ('pending', 'verified', 'done', 'failed')),
		ext_user     TEXT NOT NULL DEFAULT '',
		user_name    TEXT NOT NULL DEFAULT '',
		email        TEXT NOT NULL DEFAULT '',
		passwd_hash  TEXT NOT NULL DEFAULT '',
		attach_key   TEXT NOT NULL DEFAULT '',
		own_email    INTEGER NOT NULL DEFAULT 0,
		from_account TEXT NOT NULL DEFAULT '',
		error        TEXT NOT NULL DEFAULT '',
		created_at   TEXT NOT NULL,
		updated_at   TEXT NOT NULL
	) WITHOUT ROWID;
	CREATE INDEX connector_requests_by_state ON connector_requests (connector, state, created_at);
	CREATE INDEX connector_requests_by_account ON connector_requests (account, created_at);`,
	// 4: a result's reuse (campaigns.go): NULL for the project's own work, else what it reused as JSON
	// {name, url, author, relation}.
	`ALTER TABLE results ADD COLUMN reuse TEXT;`,
	// 5: a pilot's tier (connector.go, pilot_tiers): the kind of pilot the connector created it for. ''
	// for pilots created before tiers, or by a connector without them.
	`ALTER TABLE pilots ADD COLUMN tier TEXT NOT NULL DEFAULT '';`,
	// 6: a create_link request's consent (connector_requests.go): 1 if the person accepted the
	// connector's terms of use on the form (ConnectorAccounts.TermsURL), which the connector passes on.
	`ALTER TABLE connector_requests ADD COLUMN consent INTEGER NOT NULL DEFAULT 0;`,
	// 7: "Show my BOINC password" (connector_requests.go): the kind show_password; own_password, 1 if a
	// create_link request carried the person's own password; create_request, the create_link request a
	// show_password request asks the password of (the connector derived it from that request's id).
	// SQLite cannot change a CHECK, so the table is made again with the rows copied.
	`CREATE TABLE connector_requests_7 (
		id             TEXT NOT NULL PRIMARY KEY,
		connector      TEXT NOT NULL,
		kind           TEXT NOT NULL CHECK (kind IN ('create_link', 'claim', 'set_email', 'show_password')),
		account        TEXT NOT NULL,
		state          TEXT NOT NULL CHECK (state IN ('pending', 'verified', 'done', 'failed')),
		ext_user       TEXT NOT NULL DEFAULT '',
		user_name      TEXT NOT NULL DEFAULT '',
		email          TEXT NOT NULL DEFAULT '',
		passwd_hash    TEXT NOT NULL DEFAULT '',
		attach_key     TEXT NOT NULL DEFAULT '',
		own_email      INTEGER NOT NULL DEFAULT 0,
		from_account   TEXT NOT NULL DEFAULT '',
		error          TEXT NOT NULL DEFAULT '',
		created_at     TEXT NOT NULL,
		updated_at     TEXT NOT NULL,
		consent        INTEGER NOT NULL DEFAULT 0,
		own_password   INTEGER NOT NULL DEFAULT 0,
		create_request TEXT NOT NULL DEFAULT ''
	) WITHOUT ROWID;
	INSERT INTO connector_requests_7 (id, connector, kind, account, state, ext_user, user_name, email, passwd_hash,
		attach_key, own_email, from_account, error, created_at, updated_at, consent, own_password)
		SELECT id, connector, kind, account, state, ext_user, user_name, email, passwd_hash,
		attach_key, own_email, from_account, error, created_at, updated_at, consent,
		CASE WHEN kind = 'create_link' AND passwd_hash != '' THEN 1 ELSE 0 END FROM connector_requests;
	DROP TABLE connector_requests;
	ALTER TABLE connector_requests_7 RENAME TO connector_requests;
	CREATE INDEX connector_requests_by_state ON connector_requests (connector, state, created_at);
	CREATE INDEX connector_requests_by_account ON connector_requests (account, created_at);`,
	// 8: a failed request's reason (connector_requests.go): a word the connector gave with its no, so the
	// page can offer the next step ("email_taken": link the account that has the address); '' for none.
	// A pending request with the person's own address from before the gateway checked addresses
	// (connector_email.go) is failed, so no unchecked address reaches the connector after the upgrade.
	`ALTER TABLE connector_requests ADD COLUMN reason TEXT NOT NULL DEFAULT '';
	UPDATE connector_requests SET state = 'failed', email = '', passwd_hash = '', user_name = '', updated_at = created_at,
		error = 'we now check that an address is yours before passing it on; please ask again'
		WHERE state = 'pending' AND ((kind = 'create_link' AND own_email = 1) OR kind = 'set_email');`,
	// 9: when a pilot's final credit went into the public ledger (pilot_ledger.go), so that it goes in
	// once; NULL until then. The index holds only the ended pilots still to add.
	`ALTER TABLE pilots ADD COLUMN ledger_at TEXT;
	CREATE INDEX pilots_to_ledger ON pilots (connector, ended_at, id) WHERE state = 'ended' AND ledger_at IS NULL;`,
	// 10: a chat pilot's target (connector_chat.go): the connector user and the host that alone may take
	// it. '' for every other pilot, and for all made before.
	`ALTER TABLE pilots ADD COLUMN target_user TEXT NOT NULL DEFAULT '';
	ALTER TABLE pilots ADD COLUMN target_host TEXT NOT NULL DEFAULT '';
	CREATE INDEX pilots_by_target ON pilots (connector, target_user, target_host) WHERE target_host != '';`,
	// 11: what a pilot's connector reported about its machine (pilots.go, setReportedHost): the cleaned
	// protocol.ReportedHost as JSON, '' for none and for every pilot from before. Display only.
	`ALTER TABLE pilots ADD COLUMN reported_host TEXT NOT NULL DEFAULT '';`,
}

// scienceDB is the open database.
type scienceDB struct {
	db   *sql.DB
	path string       // "" in memory
	log  *slog.Logger // for errors the client sees only as errScience; nil: slog's default
	// walDirty: a WAL truncation after blanking a connector request did not complete (busy); the
	// request sweep tries again (connector_requests.go, dropWAL).
	walDirty atomic.Bool
	// shown holds connector passwords between the connector's answer and the page that shows them
	// once (connector_requests.go), in memory only.
	shown passwordShelf
	// campaignsPerProject and resultsPerProject, if above zero, replace maxCampaignsPerProj and
	// maxResultsPerProj (Config's fields of the same names, for tests). Set before the store is used.
	campaignsPerProject, resultsPerProject int
}

// openScienceDB opens (or creates) dir/science.db and brings its schema up to date; dir "" opens
// one in memory. Nothing is left open when it fails.
func openScienceDB(dir string) (*scienceDB, error) { return openScienceDBWith(dir, scienceMigrations) }

// openScienceDBWith is openScienceDB with the schema's versions given: tests of a migration open a
// database at an older version with a prefix of scienceMigrations.
func openScienceDBWith(dir string, migrations []string) (_ *scienceDB, err error) {
	// A plain name: the driver takes the query off before SQLite sees the file name.
	path, dsn := "", ":memory:?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=temp_store(MEMORY)&_pragma=secure_delete(1)&_txlock=immediate"
	if dir != "" {
		if strings.ContainsAny(dir, "?#") {
			return nil, fmt.Errorf("science database: state_dir %q: no '?' or '#'", dir)
		}
		path = filepath.Join(dir, ScienceDBFile)
		dsn = path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=temp_store(MEMORY)&_pragma=secure_delete(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_txlock=immediate"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("science database: %w", err)
	}
	defer func() {
		if err != nil {
			db.Close()
		}
	}()
	// One connection: writes are serialised here rather than retried, and an in-memory database
	// lives as long as its connection.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("science database %s: %w", path, err)
	}
	if path != "" {
		os.Chmod(path, 0o600) // the directory is the operator's (0700); the file needs no more
		var check string
		if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
			return nil, fmt.Errorf("science database %s: integrity check failed (%q, %v); restore a backup copy (%s*%s)",
				path, check, err, scienceBackupPrefix, scienceBackupSuffix)
		}
	}
	if err := migrateScience(ctx, db, migrations); err != nil {
		return nil, fmt.Errorf("science database %s: %w", path, err)
	}
	s := &scienceDB{db: db, path: path}
	// A truncation a reader blocked before a restart (walDirty is not kept): the WAL may still hold a
	// blanked request's values, so truncate it now; a busy one sets walDirty and the sweep retries.
	s.dropWAL()
	return s, nil
}

// openScienceDBReadOnly opens the database at path for reading only, for the operator's offline commands:
// SQLite's mode=ro and query_only, no migration, nothing written (a running gateway's WAL is read as it
// stands). A database from a newer gateway is read too: the columns read must still be there.
func openScienceDBReadOnly(path string) (*scienceDB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil { // mode=ro creates nothing, but say why plainly
		return nil, fmt.Errorf("science database: %w", err)
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("science database: %w", err)
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("science database %s: %w", abs, err)
	}
	return &scienceDB{db: db, path: abs}, nil
}

// migrateScience applies the migrations (scienceMigrations, or a prefix of it in tests) the database
// has not had yet.
func migrateScience(ctx context.Context, db *sql.DB, migrations []string) error {
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("schema version %d is newer than this gateway's (%d): run the newer gateway or restore a copy", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}

// schemaVersion is the database's user_version.
func (s *scienceDB) schemaVersion() (int, error) {
	var v int
	err := s.db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

func (s *scienceDB) close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// backupName is the copy of the UTC day of now.
func backupName(now time.Time) string {
	return scienceBackupPrefix + now.UTC().Format(time.DateOnly) + scienceBackupSuffix
}

// backups lists the copies in the database's directory, oldest first.
func (s *scienceDB) backups() ([]string, error) {
	ents, err := os.ReadDir(filepath.Dir(s.path))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(n, scienceBackupPrefix) || !strings.HasSuffix(n, scienceBackupSuffix) {
			continue
		}
		if _, err := time.Parse(time.DateOnly, strings.TrimSuffix(strings.TrimPrefix(n, scienceBackupPrefix), scienceBackupSuffix)); err == nil {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

// backup writes today's copy (UTC) with VACUUM INTO unless it exists, then keeps the newest
// scienceBackupsKept copies. It reports whether it wrote one. An in-memory database has none.
func (s *scienceDB) backup(now time.Time) (bool, error) {
	if s == nil || s.path == "" {
		return false, nil
	}
	dir := filepath.Dir(s.path)
	name := backupName(now)
	final := filepath.Join(dir, name)
	wrote := false
	if _, err := os.Stat(final); errors.Is(err, os.ErrNotExist) {
		tmp := final + ".tmp"
		os.Remove(tmp) // a copy a crash left half written; VACUUM INTO refuses an existing file
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmp)
		cancel()
		if err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("science database copy: %w", err)
		}
		if err := scrubCopy(tmp); err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("science database copy: %w", err)
		}
		if err := syncFile(tmp); err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("science database copy: %w", err)
		}
		if err := os.Rename(tmp, final); err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("science database copy: %w", err)
		}
		if err := syncDir(dir); err != nil {
			// Not durable: removed, so the next check writes it again before older copies are pruned.
			os.Remove(final)
			return false, fmt.Errorf("science database copy: %w", err)
		}
		wrote = true
	} else if err != nil {
		return false, fmt.Errorf("science database copy: %w", err)
	}
	all, err := s.backups()
	if err != nil {
		return wrote, fmt.Errorf("science database copies: %w", err)
	}
	// Older copies go only once the directory's entries are durable (the newest copy's included).
	if len(all) > scienceBackupsKept {
		if err := syncDir(dir); err != nil {
			return wrote, fmt.Errorf("science database copies: %w", err)
		}
	}
	for len(all) > scienceBackupsKept {
		if err := os.Remove(filepath.Join(dir, all[0])); err != nil {
			return wrote, fmt.Errorf("science database copies: %w", err)
		}
		all = all[1:]
	}
	return wrote, nil
}

// scrubCopy blanks what a copy must not keep: the addresses, password hashes and keys of connector
// requests still open when it was made (connector_requests.go keeps them only while a step needs
// them). Pending requests are failed in the copy: restored, they could not be carried out without them. secure_delete overwrites the old values in the file rather than leaving them in free pages.
func scrubCopy(path string) error {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=secure_delete(1)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Pending: what the connector needs goes, so the request fails. Verified: the connector has
	// answered and the address and hash are gone already; the attach key it answered (attach-only) stays,
	// so a restored copy can still finish the link and move the pilot records.
	_, err = db.ExecContext(ctx, `UPDATE connector_requests SET email = '', passwd_hash = '', attach_key = '', user_name = '',
		state = 'failed', error = 'interrupted by a restore; please try again' WHERE state = 'pending'`)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE connector_requests SET email = '', passwd_hash = '',
		attach_key = CASE WHEN state = 'verified' THEN attach_key ELSE '' END
		WHERE email != '' OR passwd_hash != '' OR (attach_key != '' AND state != 'verified')`)
	return err
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	os.Chmod(path, 0o600)
	err = f.Sync()
	return errors.Join(err, f.Close())
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// backupScience is the gateway's hourly check for today's copy.
func (g *Gateway) backupScience() {
	wrote, err := g.sci.backup(time.Now())
	switch {
	case err != nil:
		g.log.Error("science database copy failed", "err", err)
	case wrote:
		g.log.Info("science database copied", "file", backupName(time.Now()))
	}
}
