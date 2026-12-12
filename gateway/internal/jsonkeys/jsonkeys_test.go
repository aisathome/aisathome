// SPDX-License-Identifier: Apache-2.0
package jsonkeys

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"
)

type inner struct {
	Host string `json:"host"`
	Port int    `json:"port,omitempty"`
}

type base struct {
	ID   string `json:"id"`
	Note string `json:"note"`
}

// token reads a plain string or an object of its fields, as the config's NodeToken does.
type token struct {
	Operator string `json:"operator"`
	Node     string `json:"node_id,omitempty"`
}

func (t *token) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = token{Operator: s}
		return nil
	}
	type plain token
	return json.Unmarshal(b, (*plain)(t))
}

type doc struct {
	base
	Name     string            `json:"name"`
	Note     int               `json:"note"` // wins over base's
	Untagged bool              // read as "Untagged"
	Mail     *inner            `json:"mail,omitempty"`
	Keys     map[string]inner  `json:"keys"`
	Tokens   map[string]token  `json:"tokens"`
	List     []inner           `json:"list"`
	Plain    map[string]string `json:"plain"`
	Any      map[string]any    `json:"any"`
	When     time.Time         `json:"when"`
	Every    time.Duration     `json:"-"`
	Clock    func() time.Time  `json:"-"`
	hidden   string
}

func TestUnknown(t *testing.T) {
	_ = doc{}.hidden // an unexported field is no key: the cases below ask for it by name
	for _, c := range []struct {
		name, in string
		want     []string
	}{
		{"all known", `{"id":"a","name":"n","note":1,"Untagged":true,"mail":{"host":"h","port":1},
			"keys":{"k":{"host":"h"}},"tokens":{"t1":"op","t2":{"operator":"op","node_id":"n"}},
			"list":[{"host":"h"}],"plain":{"x":"y"},"any":{"x":{"y":1}},"when":"2026-12-12T00:00:00Z"}`, nil},
		{"empty", `{}`, nil},
		{"null values", `{"mail":null,"keys":null,"list":null}`, nil},
		{"letter case is ignored, as encoding/json ignores it", `{"NAME":"n","untagged":true,"mail":{"Host":"h"}}`, nil},
		{"top level", `{"nmae":"n"}`, []string{"nmae"}},
		{"nested", `{"mail":{"hots":"h"}}`, []string{"mail.hots"}},
		{"a map's key is never named", `{"keys":{"sk-secret":{"prot":1}}}`, []string{"keys.*.prot"}},
		{"array elements by index", `{"list":[{"host":"h"},{"hsot":"h"}]}`, []string{"list[1].hsot"}},
		{"a type with its own UnmarshalJSON, object form", `{"tokens":{"sk-secret":{"operator":"o","node":"n"}}}`, []string{"tokens.*.node"}},
		{"fields tagged - and unexported fields are no keys", `{"Every":1,"Clock":1,"hidden":"x","every":2}`,
			[]string{"Clock", "Every", "every", "hidden"}},
		{"all of them, sorted", `{"zzz":1,"mail":{"b":1,"a":1},"aaa":1}`, []string{"aaa", "mail.a", "mail.b", "zzz"}},
		{"a value of another shape is encoding/json's to refuse", `{"mail":"x","list":{"a":1},"name":{"a":1}}`, nil},
	} {
		got, err := Unknown([]byte(c.in), reflect.TypeFor[doc]())
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if _, err := Unknown([]byte(`{"name":`), reflect.TypeFor[doc]()); err == nil {
		t.Error("broken JSON: no error")
	}
	if got, _ := Unknown([]byte(`{"nmae":1}`), reflect.TypeFor[*doc]()); !slices.Equal(got, []string{"nmae"}) {
		t.Errorf("pointer to struct: got %q", got)
	}
}

func TestKeys(t *testing.T) {
	want := []string{"Untagged", "any", "id", "keys", "keys.*.host", "keys.*.port", "list", "list[].host", "list[].port",
		"mail", "mail.host", "mail.port", "name", "note", "plain", "tokens", "tokens.*.node_id", "tokens.*.operator", "when"}
	if got := Keys(reflect.TypeFor[doc]()); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	type tree struct {
		Name string  `json:"name"`
		Kids []*tree `json:"kids"`
	}
	if got, want := Keys(reflect.TypeFor[tree]()), []string{"kids", "name"}; !slices.Equal(got, want) {
		t.Errorf("a type that holds itself: got %q, want %q", got, want)
	}
}
