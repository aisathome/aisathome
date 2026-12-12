// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A config key the gateway does not know is an error that names every such key by its path and
// never an API key or node token; the keys it knows, in every form it reads them, are none.
func TestParseConfigUnknownKeys(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{
		"gateway_id": "gw", "queue_timeout_seconds": 12,
		"api_keys": {"sk-plain": "dev"},
		"keys": {"sk-limited": {"user": "bob", "rpm": 3, "user_limits": {"tokens_per_day": 5}}},
		"node_tokens": {"tok-plain": "op1", "tok-bound": {"operator": "op2", "node_id": "n1"}},
		"accounts": {"file": "a.json", "limits": {"rpm": 1}, "email": null},
		"projects": [{"id": "lab"}], "verify": {"mode": "off"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.QueueTimeoutSec != 12 || cfg.Keys["sk-limited"].UserLimits.TokensPerDay != 5 ||
		cfg.NodeTokens["tok-plain"].Operator != "op1" || cfg.NodeTokens["tok-bound"].NodeID != "n1" {
		t.Errorf("the config was not read: %+v", cfg)
	}

	_, err = ParseConfig([]byte(`{
		"queue_timeout_second": 12,
		"keys": {"sk-secret-key": {"user": "bob", "rmp": 3}},
		"node_tokens": {"tok-secret": {"operator": "op", "node": "n1"}},
		"accounts": {"file": "a.json", "emial": {}, "limits": {"tokens_a_day": 1}},
		"projects": [{"id": "lab"}, {"id": "lab2", "qouta": 1}]
	}`))
	if err == nil {
		t.Fatal("unknown keys: no error")
	}
	for _, want := range []string{"queue_timeout_second ", "keys.*.rmp", "node_tokens.*.node", "accounts.emial", "accounts.limits.tokens_a_day", "projects[1].qouta"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %s: %v", want, err)
		}
	}
	for _, secret := range []string{"sk-secret-key", "tok-secret"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error shows %s: %v", secret, err)
		}
	}

	if _, err := ParseConfig([]byte(`{"max_queued": "many"}`)); err == nil || strings.Contains(err.Error(), "does not know") {
		t.Errorf("a value of the wrong type: got %v, want encoding/json's error", err)
	}
	if _, err := ParseConfig([]byte(`{"max_queued": `)); err == nil {
		t.Error("broken JSON: no error")
	}
}

// The example config in the repository is one the gateway reads.
func TestExampleConfigParses(t *testing.T) {
	raw, err := os.ReadFile("../examples/gateway.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(raw); err != nil {
		t.Error(err)
	}
}

// ParseConfig compares the file's keys with the fields of the config's types, so a type that reads
// its JSON itself (UnmarshalJSON) is checked by its fields too. That is right for NodeToken, whose
// object form is its fields. A new such type whose JSON has other keys than its fields would make
// ParseConfig refuse a config the gateway reads: this test fails when one appears below Config, so
// whoever adds it decides how its keys are checked.
func TestConfigTypesReadByFields(t *testing.T) {
	unmarshaler := reflect.TypeFor[json.Unmarshaler]()
	byFields := map[reflect.Type]bool{reflect.TypeFor[NodeToken](): true}
	opaque := map[reflect.Type]bool{reflect.TypeFor[time.Time](): true} // a string in JSON: nothing to compare
	seen := map[reflect.Type]bool{}
	var walk func(t reflect.Type, path string)
	walk = func(typ reflect.Type, path string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Array:
			walk(typ.Elem(), path)
			return
		case reflect.Struct:
		default:
			return
		}
		if seen[typ] {
			return
		}
		seen[typ] = true
		if reflect.PointerTo(typ).Implements(unmarshaler) && !byFields[typ] && !opaque[typ] {
			t.Errorf("%s (%s) has its own UnmarshalJSON: say in this test whether its JSON object has its fields' keys", path, typ)
		}
		if opaque[typ] {
			return
		}
		for i := range typ.NumField() {
			if f := typ.Field(i); f.Tag.Get("json") != "-" {
				walk(f.Type, path+"."+f.Name)
			}
		}
	}
	walk(reflect.TypeFor[Config](), "Config")
	if !seen[reflect.TypeFor[NodeToken]()] {
		t.Error("NodeToken was not reached: the walk is broken")
	}
}
