// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "bridge.json")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	good := `{"gateway": "https://api.example.org/", "connector": "boinc", "key_file": "/run/bridge/key",
		"project_dir": "/home/boincadm/project", "batch": 1,
		"model": {"url": "https://example.org/m.gguf", "nbytes": 14252845984, "md5": "` + strings.Repeat("0", 32) + `"},
		"web_url": "http://apache/project"}`
	c, err := LoadConfig(write(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gateway != "https://api.example.org" || c.App != "pilot" || c.WUTemplate != "templates/pilot_in" ||
		c.CreditDir != "/home/boincadm/project/credit" || c.WebURL != "http://apache/project/" || c.DeadlineHours != 60 ||
		c.MinRunwayHours != 54 || c.PollSeconds != 10 || c.DemandSeconds != 60 || c.UnconnectedMinutes != 120 ||
		c.FirstUnconnectedMinutes != 360 {
		t.Errorf("defaults: %+v", c)
	}
	grant := strings.Replace(good, `"batch": 1`, `"batch": 1, "grant_unreported": "bin/pilot_grant_unreported", "max_granted_credit": 5`, 1)
	if c, err := LoadConfig(write(grant)); err != nil || c.GrantUnreported != "bin/pilot_grant_unreported" {
		t.Errorf("grant_unreported: %+v %v", c, err)
	}
	// A configuration that loaded before first_unconnected_minutes existed still loads.
	long := strings.Replace(good, `"batch": 1`, `"batch": 1, "unconnected_minutes": 3601`, 1)
	if c, err := LoadConfig(write(long)); err != nil || c.FirstUnconnectedMinutes != 3601 {
		t.Errorf("unconnected_minutes past the deadline: %+v %v", c, err)
	}
	short := strings.Replace(good, `"batch": 1`, `"batch": 1, "deadline_hours": 5, "min_runway_hours": 4`, 1)
	if c, err := LoadConfig(write(short)); err != nil || c.FirstUnconnectedMinutes != 300 {
		t.Errorf("first window past a short deadline: %+v %v", c, err)
	}
	// The legacy pilot_gateway (app versions before 1.04) still loads, and is still checked.
	legacy := strings.Replace(good, `"batch": 1`, `"batch": 1, "pilot_gateway": "wss://api.example.org/v1/node/connect"`, 1)
	if c, err := LoadConfig(write(legacy)); err != nil || c.PilotGateway != "wss://api.example.org/v1/node/connect" {
		t.Errorf("legacy pilot_gateway: %+v %v", c, err)
	}
	if _, err := LoadConfig(write(strings.Replace(legacy, "/v1/node/connect", "/other", 1))); err == nil {
		t.Error("accepted a pilot_gateway that is not a node WebSocket")
	}
	for _, bad := range []struct{ from, to string }{
		{`"batch": 1`, `"batch": 0`},
		{`"connector": "boinc"`, `"connector": "BOINC!"`},
		{`"project_dir": "/home/boincadm/project"`, `"project_dir": "project"`},
		{`"md5": "`, `"md5": "x`},
		{`https://example.org/m.gguf`, `http://example.org/m.gguf`},
		{`"batch": 1`, `"batch": 1, "unknown": true`},
		{`"batch": 1`, `"batch": 1, "wu_template": "../x"`},
		{`"batch": 1`, `"batch": 1, "deadline_hours": 50`},
		{`"batch": 1`, `"batch": 1, "unconnected_minutes": 5`},
		{`"batch": 1`, `"batch": 1, "unconnected_minutes": 120, "first_unconnected_minutes": 60`},
		{`"batch": 1`, `"batch": 1, "first_unconnected_minutes": 153722868`},
		{`"batch": 1`, `"batch": 1, "validator": "bin/pilot_validator"`},
		{`"batch": 1`, `"batch": 1, "validator": "/usr/bin/x", "max_granted_credit": 5`},
		{`"batch": 1`, `"batch": 1, "grant_unreported": "bin/pilot_grant_unreported"`},
		{`"batch": 1`, `"batch": 1, "grant_unreported": "../x", "max_granted_credit": 5`},
	} {
		if !strings.Contains(good, bad.from) {
			t.Fatalf("test: %q not in the config", bad.from)
		}
		if _, err := LoadConfig(write(strings.Replace(good, bad.from, bad.to, 1))); err == nil {
			t.Errorf("accepted %s", bad.to)
		}
	}
}

func TestProjectDB(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.xml"), []byte(`<boinc><config>
  <db_name>aisathome</db_name>
  <db_host>mysql</db_host>
  <db_user>root</db_user>
  <db_passwd>p@ss&amp;/word</db_passwd>
</config></boinc>`), 0o600)
	d, err := projectDB(dir)
	if err != nil || d != (dbSettings{Host: "mysql:3306", Name: "aisathome", User: "root", Passwd: "p@ss&/word"}) {
		t.Errorf("%+v %v", d, err)
	}
	if err := readSecretCheck(t, "two\nlines\n"); err == nil {
		t.Error("a two-line secret file")
	}
	if err := readSecretCheck(t, "  one  \n"); err != nil {
		t.Error(err)
	}
}

func readSecretCheck(t *testing.T, s string) error {
	p := filepath.Join(t.TempDir(), "s")
	os.WriteFile(p, []byte(s), 0o600)
	_, err := ReadSecret(p)
	return err
}

func TestLoadConfigTiers(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "bridge.json")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	m := func(u string) string {
		return `{"url": "https://example.org/` + u + `", "nbytes": 13146393504, "md5": "` + strings.Repeat("0", 32) + `"}`
	}
	good := `{"gateway": "https://api.example.org/", "connector": "boinc", "key_file": "/run/bridge/key",
		"project_dir": "/home/boincadm/project", "batch": 1,
		"tiers": [{"name": "big", "app": "pilot", "model": ` + m("iq4.gguf") + `},
			{"name": "standard", "app": "pilot_std", "model": ` + m("q3.gguf") + `}],
		"web_url": "http://apache/project"}`
	c, err := LoadConfig(write(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.App != "" || len(c.tiers()) != 2 || !slices.Equal(c.Apps(), []string{"pilot", "pilot_std"}) {
		t.Errorf("tiers: %+v", c)
	}
	if tr, ok := c.tierOfApp("pilot_std"); !ok || tr.Name != "standard" {
		t.Errorf("tier of pilot_std: %+v %v", tr, ok)
	}
	for _, bad := range []struct{ from, to string }{
		{`"batch": 1`, `"batch": 1, "app": "pilot"`},
		{`"batch": 1`, `"batch": 1, "model": ` + m("x.gguf")},
		{`"name": "standard", "app": "pilot_std"`, `"name": "standard", "app": "pilot"`},
		{`"name": "standard"`, `"name": "big"`},
		{`"name": "standard"`, `"name": "Standard!"`},
		{`"app": "pilot_std"`, `"app": "pilot std"`},
		{`"app": "pilot_std"`, `"app": "Pilot"`}, // the same app in BOINC's database
		{`"name": "standard", "app": "pilot_std"`, `"name": "standard", "node_tier": "Big!", "app": "pilot_std"`},
		{`https://example.org/q3.gguf`, `http://example.org/q3.gguf`},
	} {
		if !strings.Contains(good, bad.from) {
			t.Fatalf("test: %q not in the config", bad.from)
		}
		if _, err := LoadConfig(write(strings.Replace(good, bad.from, bad.to, 1))); err == nil {
			t.Errorf("accepted %s", bad.to)
		}
	}
}
