// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The server and its operator commands read the config file through loadConfig: a misspelt key
// stops each of them with the key and the file named.
func TestLoadConfigRefusesUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.json")
	if err := os.WriteFile(path, []byte(`{"gateway_id": "gw", "state_dri": "/var/lib/gw"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadConfig(path)
	if err == nil || !strings.Contains(err.Error(), "state_dri") || !strings.Contains(err.Error(), path) {
		t.Fatalf("got %v, want an error naming state_dri and %s", err, path)
	}
	var out, msg strings.Builder
	if err := runAccounts([]string{"-config", path, "list"}, &out, &msg); err == nil || !strings.Contains(err.Error(), "state_dri") {
		t.Errorf("accounts list: got %v, want the same error", err)
	}
	if err := os.WriteFile(path, []byte(`{"gateway_id": "gw", "state_dir": "/var/lib/gw"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadConfig(path); err != nil || cfg.StateDir != "/var/lib/gw" {
		t.Errorf("the corrected file: %+v, %v", cfg, err)
	}
}
