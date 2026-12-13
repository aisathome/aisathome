// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newerAccountsFile writes an accounts file as a later release could: body is put after the
// opening brace, account is put inside the one account, gh:1.
func newerAccountsFile(t *testing.T, body, account string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "accounts.json")
	raw := fmt.Sprintf(`{%s
  "schema": %d,
  "settings": {"max_active": 5},
  "accounts": [{"id": "gh:1", "status": "active", "created": "2026-01-02T03:04:05Z"%s}],
  "funnel": {"since": "2026-01-01T00:00:00Z"}
}
`, body, accountsSchema, account)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A release that does not know everything in the accounts file must not write it: the file is
// written whole, so what the release did not read would be gone (a consent, a setting).
func TestAccountsFileFromNewerReleaseIsNotWritten(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for name, path := range map[string]string{
		"a key in an account": newerAccountsFile(t, "", `, "consent_to_something_new": "2026-02-01T00:00:00Z"`),
		"a key of the file":   newerAccountsFile(t, `"new_section": {"a": 1},`, ""),
		"a higher schema":     newerAccountsFile(t, "", ""),
	} {
		t.Run(name, func(t *testing.T) {
			if name == "a higher schema" {
				raw, _ := os.ReadFile(path)
				bumped := strings.Replace(string(raw), fmt.Sprintf(`"schema": %d`, accountsSchema), fmt.Sprintf(`"schema": %d`, accountsSchema+1), 1)
				if err := os.WriteFile(path, []byte(bumped), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, _ := os.ReadFile(path)
			s, err := OpenAccountStore(path)
			if err != nil {
				t.Fatalf("a newer file is read, not refused: %v", err)
			}
			if s.NewerFile() == "" {
				t.Fatal("NewerFile() is empty for a file from a newer release")
			}
			// what this release knows is in use
			if a, _, ok := s.Get("gh:1"); !ok || a.Status != StatusActive {
				t.Fatalf("Get(gh:1) = %+v, %v", a, ok)
			}
			// a call that changes nothing is fine: the account signs in again
			if _, err := s.SignIn("gh:1", now); err != nil {
				t.Fatalf("sign-in of an existing account: %v", err)
			}
			// every change is refused, and says why
			for what, err := range map[string]error{
				"a new account": func() error { _, err := s.SignIn("gh:2", now); return err }(),
				"a setting":     s.SetMaxActive(9),
				"a ban":         s.SetStatus("gh:1", StatusBanned),
			} {
				if !errors.Is(err, ErrAccountsNewer) {
					t.Errorf("%s: err = %v, want ErrAccountsNewer", what, err)
				}
			}
			if _, _, ok := s.Get("gh:2"); ok {
				t.Error("the refused account is in use")
			}
			if a, _, _ := s.Get("gh:1"); a.Status != StatusActive {
				t.Errorf("the refused ban is in use: %s", a.Status)
			}
			if err := s.Refresh(); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(path); string(got) != string(want) {
				t.Errorf("the file changed:\n%s", got)
			}
		})
	}
}

// A file this release wrote is never newer, whatever is in it.
func TestOwnAccountsFileIsNotNewer(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "accounts.json")
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.SignIn("gh:1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddKey("gh:1", 5, now, func(int) bool { return true }); err != nil {
		t.Fatal(err)
	}
	again, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if why := again.NewerFile(); why != "" {
		t.Fatalf("NewerFile() = %q for a file this release wrote", why)
	}
	if err := again.SetMaxActive(7); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsFileWithTwoValuesIsRefused(t *testing.T) {
	t.Parallel()
	path := newerAccountsFile(t, "", "")
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(raw, "{}\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAccountStore(path); err == nil {
		t.Fatal("a file with a second JSON value opened")
	}
}

// A call that changes nothing writes nothing: the file is written whole, and a sign-in of an account
// that exists is the most common call.
func TestAccountsUnchangedIsNotWritten(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "accounts.json")
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.SignIn("gh:1", now); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := s.SignIn("gh:1", now.Add(time.Hour)); err != nil || a.ID != "gh:1" {
		t.Fatalf("SignIn = %+v, %v", a, err)
	}
	if err := s.SetMaxActive(DefaultMaxActive); err != nil { // the value it has
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) { // a write replaces the file
		t.Error("the file was written again for calls that changed nothing")
	}
	if _, err := s.SignIn("gh:2", now); err != nil {
		t.Fatal(err)
	}
	if after, _ = os.Stat(path); os.SameFile(before, after) {
		t.Error("a new account was not written")
	}
	// another process's change is still seen by a call that changes nothing itself
	other, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.SetStatus("gh:2", StatusBanned); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn("gh:1", now); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := s.Get("gh:2"); a.Status != StatusBanned {
		t.Errorf("gh:2 is %s after the other process banned it", a.Status)
	}
}

// Get finds an account by id without scanning, and keeps finding the right ones as accounts come and go.
func TestAccountsGetByID(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "accounts.json")
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := s.SetMaxActive(2); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := s.SignIn(fmt.Sprintf("gh:%d", i), now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]int{"gh:1": 0, "gh:2": 0, "gh:3": 1, "gh:4": 2} {
		a, pos, ok := s.Get(id)
		if !ok || a.ID != id || pos != want {
			t.Errorf("Get(%s) = %s, place %d, %v; want place %d", id, a.ID, pos, ok, want)
		}
	}
	if _, _, ok := s.Get("gh:5"); ok {
		t.Error("Get found an account that does not exist")
	}
	if err := s.EditForTest(func(f *AccountsFile) error { f.Accounts = f.Accounts[1:]; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Get("gh:1"); ok {
		t.Error("Get found a removed account")
	}
	if a, pos, ok := s.Get("gh:4"); !ok || a.Status != StatusWaitlisted || pos != 1 {
		t.Errorf("Get(gh:4) = %s, place %d, %v; want waitlisted at place 1", a.Status, pos, ok)
	}
}

// The cost of the accounts file as it grows: go test ./gateway -run '^$' -bench AccountsFile
func BenchmarkAccountsFile(b *testing.B) {
	for _, n := range []int{1000, 10000} {
		path := filepath.Join(b.TempDir(), "accounts.json")
		s, err := OpenAccountStore(path)
		if err != nil {
			b.Fatal(err)
		}
		now := time.Now().UTC()
		if err := s.EditForTest(func(f *AccountsFile) error {
			f.Settings.MaxActive = n + 10
			for i := range n {
				f.Accounts = append(f.Accounts, &Account{ID: fmt.Sprintf("gh:%d", i), Status: StatusActive, Created: now, Activated: &now,
					Username: fmt.Sprintf("user%d", i),
					Keys:     []AccountKey{{Hash: fmt.Sprintf("%064x", i), Prefix: "ak_12345", Created: now, Agents: true}},
					Nodes:    []AccountNode{{ID: fmt.Sprintf("n-%08x", i), Hash: fmt.Sprintf("%064x", i+1<<40), Created: now}},
					Links:    []AccountLink{{Connector: "boinc", User: fmt.Sprint(i), Linked: now, AttachKey: strings.Repeat("0123456789abcdef", 2), Via: LinkCreated}}})
			}
			return nil
		}); err != nil {
			b.Fatal(err)
		}
		last := fmt.Sprintf("gh:%d", n-1)
		b.Run(fmt.Sprintf("accounts=%d/sign-in-again", n), func(b *testing.B) {
			for b.Loop() {
				s.SignIn(last, now)
			}
		})
		b.Run(fmt.Sprintf("accounts=%d/new-key", n), func(b *testing.B) {
			i := 0
			for b.Loop() {
				s.AddKey(fmt.Sprintf("gh:%d", i%n), 1<<30, now, func(int) bool { return true })
				i++
			}
		})
		b.Run(fmt.Sprintf("accounts=%d/get", n), func(b *testing.B) {
			for b.Loop() {
				s.Get(last)
			}
		})
		b.Run(fmt.Sprintf("accounts=%d/refresh", n), func(b *testing.B) {
			for b.Loop() {
				s.Refresh()
			}
		})
	}
}

// A newer file that the start itself would change (no funnel counters yet, a waiting account with room
// to let in) still opens, unchanged: the gateway starts and `accounts list` works.
func TestNewerAccountsFileThatStartWouldChangeOpens(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "accounts.json")
	raw := fmt.Sprintf(`{
  "schema": %d,
  "settings": {"max_active": 5},
  "accounts": [
    {"id": "gh:1", "status": "active", "created": "2026-01-02T03:04:05Z", "new_key": true},
    {"id": "gh:2", "status": "waitlisted", "created": "2026-01-03T03:04:05Z"}
  ]
}
`, accountsSchema)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if s.NewerFile() == "" {
		t.Fatal("not marked newer")
	}
	if l := s.Accounts(); len(l) != 2 {
		t.Fatalf("%d accounts in use, want 2", len(l))
	}
	// the waiting account is not let in (that is a change), and signing in again still works
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"gh:1", "gh:2"} {
		if _, err := s.SignIn(id, now); err != nil {
			t.Errorf("sign-in again of %s: %v", id, err)
		}
	}
	if a, _, _ := s.Get("gh:2"); a.Status != StatusWaitlisted {
		t.Errorf("gh:2 is %s", a.Status)
	}
	if got, _ := os.ReadFile(path); string(got) != raw {
		t.Errorf("the file changed:\n%s", got)
	}
}

// An email account whose hash is under an older key of the ring signs in also when the file cannot
// take the hash under the current key; a new address is refused like any new account.
func TestEmailSignInWithNewerAccountsFile(t *testing.T) {
	t.Parallel()
	path := newerAccountsFile(t, "", `, "new_key": 1, "email_macs": [{"key_id": "old", "mac": "aa"}]`)
	want, _ := os.ReadFile(path)
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	a, err := s.SignInEmail([]EmailMAC{{KeyID: "new", MAC: "bb"}, {KeyID: "old", MAC: "aa"}}, now)
	if err != nil || a.ID != "gh:1" {
		t.Fatalf("SignInEmail of the existing address = %q, %v", a.ID, err)
	}
	if _, err := s.SignInEmail([]EmailMAC{{KeyID: "new", MAC: "cc"}}, now); !errors.Is(err, ErrAccountsNewer) {
		t.Fatalf("a new address: err = %v, want ErrAccountsNewer", err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(want) {
		t.Errorf("the file changed:\n%s", got)
	}
}

// The file is private (0600) after any call, also one that writes nothing: a file restored with
// another mode holds contact addresses and attach keys.
func TestAccountsFileStaysPrivateWhenNotWritten(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "accounts.json")
	s, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := s.SignIn("gh:1", now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignIn("gh:1", now); err != nil { // changes nothing
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after a call that wrote nothing, want 0600", st.Mode().Perm())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAccountStore(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after opening, want 0600", st.Mode().Perm())
	}
}
