// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/node/updater"
)

func TestAutoUpdateSetting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updater")
	if !autoUpdate(dir) {
		t.Fatal("off without a setting")
	}
	if err := setAutoUpdate(dir, false); err != nil {
		t.Fatal(err)
	}
	if autoUpdate(dir) {
		t.Fatal("on after off")
	}
	if err := setAutoUpdate(dir, true); err != nil || !autoUpdate(dir) {
		t.Fatal("not on again", err)
	}
	os.WriteFile(filepath.Join(dir, settingFile), []byte("# x\n auto_update = off \n"), 0o600)
	if autoUpdate(dir) {
		t.Fatal("hand-written off read as on")
	}
	os.WriteFile(filepath.Join(dir, settingFile), []byte("auto_update=maybe\n"), 0o600)
	if !autoUpdate(dir) {
		t.Fatal("anything but off is on")
	}
	// min_tps: a raised bar for a rollback test, kept when updates are turned off and on.
	if minTPS(dir) != 0 {
		t.Fatal("a bar without a setting")
	}
	os.WriteFile(filepath.Join(dir, settingFile), []byte("min_tps=1000\n"), 0o600)
	setAutoUpdate(dir, false)
	if minTPS(dir) != 1000 || autoUpdate(dir) {
		t.Fatalf("min_tps %v on %v", minTPS(dir), autoUpdate(dir))
	}
	os.WriteFile(filepath.Join(dir, settingFile), []byte("min_tps=-3\n"), 0o600)
	if minTPS(dir) != 0 {
		t.Fatal("a negative bar")
	}
}

func TestStatusText(t *testing.T) {
	at := time.Date(2027, 3, 1, 10, 0, 0, 0, time.UTC)
	s := statusText(updater.Status{Enabled: true, Installed: "v1.0.0", LastCheck: &at, Latest: "v1.1.0",
		Scheduled: &updater.Scheduled{Version: "v1.1.0", At: at.Add(time.Hour)},
		Last:      &updater.Result{From: "v0.9.0", To: "v1.0.0", At: at, OK: true, Text: "updated from v0.9.0"}})
	for _, want := range []string{"Automatic updates: on. Installed: v1.0.0.", "latest release v1.1.0", "Installs v1.1.0 at about",
		"Last update, v0.9.0 to v1.0.0", "worked"} {
		if !strings.Contains(s, want) {
			t.Errorf("no %q in:\n%s", want, s)
		}
	}
	if s := statusText(updater.Status{Off: "turned off", Installed: "v1.0.0"}); !strings.Contains(s, "off (turned off)") {
		t.Errorf("off: %s", s)
	}
}

func TestGatewayOfAndPins(t *testing.T) {
	p := filepath.Join(t.TempDir(), "node.json")
	os.WriteFile(p, []byte(`{"node_id":"n","gateway_url":"wss://gw.example/v1/node/connect"}`), 0o600)
	if g := gatewayOf(p); g != "wss://gw.example/v1/node/connect" {
		t.Fatalf("gateway %q", g)
	}
	if gatewayOf(p+".missing") != "" {
		t.Fatal("a gateway without node.json")
	}
	pins := tierPins()
	if len(pins) != len(setup.Tiers) || pins[setup.Tiers[0].Name] != setup.Tiers[0].Model.SHA256 {
		t.Fatalf("pins %v", pins)
	}
}
