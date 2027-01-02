// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"maps"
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
	pins := tierPins("")
	if len(pins) != len(setup.Tiers) || pins[setup.Tiers[0].Name] != setup.Tiers[0].Model.SHA256 {
		t.Fatalf("pins %v", pins)
	}
	if got := tierPins("unknown"); !maps.Equal(got, pins) {
		t.Fatalf("an unknown family's pins %v, want the default family's", got)
	}
	muse := setup.FamilyTiers(setup.FamilyMuse)
	pins = tierPins("muse")
	if len(pins) != len(muse) || len(muse) == 0 {
		t.Fatalf("muse pins %v", pins)
	}
	for _, tr := range muse {
		if pins[tr.Name] != tr.Model.SHA256 {
			t.Errorf("muse pin %s: %q, want %q", tr.Name, pins[tr.Name], tr.Model.SHA256)
		}
	}
}

func TestTierFits(t *testing.T) {
	tiers := []updater.TableTier{
		{Name: "muse-small", MinTotalMiB: 11500, Files: []updater.TableFile{{Size: 8e9}}},
		{Name: "muse-big", MinTotalMiB: 23000, Files: []updater.TableFile{{Size: 15e9}, {Size: 2e9}}},
	}
	free := func(n uint64) func() (uint64, error) { return func() (uint64, error) { return n, nil } }
	for _, c := range []struct {
		name  string
		total int
		free  uint64
		want  string
	}{
		{"big card, room", 24564, 22e9, ""},
		{"big card, no room for the big tier", 24564, 20e9, "tier muse-big needs 21.3 GB"},
		{"12 GB card takes the small tier", 12288, 13e9, ""},
		{"8 GB card", 8192, 100e9, "the smallest tier needs 11500"},
	} {
		err := tierFits(tiers, c.total, free(c.free))
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if err := tierFits(tiers, 24564, func() (uint64, error) { return 0, errors.New("no disk") }); err == nil {
		t.Error("an unreadable disk fits")
	}
}

func TestModelFamilyOf(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "node.json")
	for doc, want := range map[string]string{
		`{"engine": {"model_family": " Muse "}}`: "muse",
		`{"engine": {}}`:                         "",
		`not json`:                               "",
	} {
		if err := os.WriteFile(p, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := modelFamilyOf(p); got != want {
			t.Errorf("%s: %q, want %q", doc, got, want)
		}
	}
	if got := modelFamilyOf(filepath.Join(dir, "none.json")); got != "" {
		t.Errorf("no file: %q", got)
	}
	// The Linux installer's node.json has no "engine": the family it records beside it counts.
	os.WriteFile(p, []byte(`{"node_id":"n"}`), 0o600)
	os.WriteFile(filepath.Join(dir, familyFile), []byte("muse\n"), 0o644)
	if got := modelFamilyOf(p); got != "muse" {
		t.Errorf("family file: %q, want muse", got)
	}
	os.WriteFile(p, []byte(`{"engine": {"model_family": "qwen"}}`), 0o600)
	if got := modelFamilyOf(p); got != "qwen" {
		t.Errorf("engine.model_family beside a family file: %q, want qwen (node.json wins)", got)
	}
}
