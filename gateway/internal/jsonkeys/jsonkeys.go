// Package jsonkeys compares the keys of a JSON document with the keys a Go type reads, as
// encoding/json reads it: Unknown names the keys of a document the type has no field for, so a
// config file's typing mistake is an error instead of a silent default; Keys lists every key the
// type reads, so a test can ask that each one is documented.
//
// A key's path joins its names with dots; a map's keys are written "*" (a config's map keys are API
// keys and node tokens: they never appear in a path, so a path is safe to log) and an array's
// elements "[]", with the element's index in Unknown: "accounts.email.smtp_host", "keys.*.rpm",
// "projects[2].daily_tokens".
//
// Fields are matched as encoding/json matches them: by the json tag's name or the field's own,
// letter case ignored as it ignores it; a field tagged "-" or not exported is none; an embedded struct's fields count
// as the outer struct's. A type with its own UnmarshalJSON is checked only where the document has an
// object for a struct (the config's NodeToken: a plain string or an object of its fields).
//
// SPDX-License-Identifier: Apache-2.0
package jsonkeys

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"unicode/utf8"
)

// Unknown returns the paths of the keys in data that t has no field for, sorted; t is a struct type
// or a pointer to one. An error means data is not one JSON value.
//
// Every occurrence of a key is checked, also of one the document repeats (encoding/json reads them
// all into the same struct or map, so a misspelt key in the first of two "keys" objects still counts).
//
// An unknown key's own name is shown only when it looks like a setting: close to a field of its
// struct (a misspelling), part of one's name, or a key the type has elsewhere (a misplaced one). Any
// other name could be an API key or a node token put at the wrong place, and the paths go to the log:
// it is written "<unknown key, N characters>".
func Unknown(data []byte, t reflect.Type) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	c := checker{dec: dec, names: map[string]bool{}}
	for _, k := range Keys(t) {
		c.names[k[strings.LastIndexAny(k, ".]")+1:]] = true
	}
	if err := c.value(t, ""); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value")
	}
	sort.Strings(c.out)
	return c.out, nil
}

type checker struct {
	dec   *json.Decoder
	names map[string]bool // every key name the root type has, at any depth
	out   []string
}

var opaque = reflect.TypeFor[any]() // below it nothing is compared

// value reads one JSON value and compares it with t.
func (c *checker) value(t reflect.Type, path string) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	tok, err := c.dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		var fs map[string]reflect.Type
		if t.Kind() == reflect.Struct {
			fs = namedFields(t)
		}
		for c.dec.More() {
			tok, err := c.dec.Token()
			if err != nil {
				return err
			}
			k, _ := tok.(string)
			child, childPath := opaque, join(path, "*")
			switch t.Kind() {
			case reflect.Struct:
				ft, ok := field(fs, k)
				if ok {
					child, childPath = ft, join(path, k)
				} else {
					c.out = append(c.out, join(path, c.shown(k, fs)))
				}
			case reflect.Map:
				child = t.Elem()
			}
			if err := c.value(child, childPath); err != nil {
				return err
			}
		}
		_, err = c.dec.Token() // }
	case json.Delim('['):
		child := opaque
		if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			child = t.Elem()
		}
		for i := 0; c.dec.More(); i++ {
			if err := c.value(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		_, err = c.dec.Token() // ]
	}
	return err
}

// field is the field of fs that encoding/json reads key k into: the one of that name, else one that
// differs only by letter case under Unicode's simple case folding (so "node_İd" is no "node_id").
func field(fs map[string]reflect.Type, k string) (reflect.Type, bool) {
	if ft, ok := fs[k]; ok {
		return ft, true
	}
	for name, ft := range fs {
		if strings.EqualFold(name, k) {
			return ft, true
		}
	}
	return nil, false
}

// shown is how an unknown key k of a struct with fields fs is written in a path.
func (c *checker) shown(k string, fs map[string]reflect.Type) string {
	low := strings.ToLower(k)
	if c.names[low] {
		return k
	}
	for name := range fs {
		name = strings.ToLower(name)
		if len(low) >= 3 && strings.Contains(name, low) || distance(low, name) <= max(2, len(name)/4) {
			return k
		}
	}
	return fmt.Sprintf("<unknown key, %d characters>", utf8.RuneCountInString(k))
}

// distance is the number of single-character insertions, deletions and replacements between a and b.
func distance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	row := make([]int, len(br)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			prev, row[j] = row[j], min(row[j]+1, row[j-1]+1, prev+cost)
		}
	}
	return row[len(br)]
}

// Keys returns the path of every key t reads, sorted: a struct's fields, and below them the fields
// of the structs they hold, directly or in maps, arrays and pointers.
func Keys(t reflect.Type) []string {
	var out []string
	keys(t, "", map[reflect.Type]bool{}, &out)
	sort.Strings(out)
	return out
}

func keys(t reflect.Type, path string, open map[reflect.Type]bool, out *[]string) {
	for {
		switch t.Kind() {
		case reflect.Pointer:
			t = t.Elem()
			continue
		case reflect.Map:
			t, path = t.Elem(), join(path, "*")
			continue
		case reflect.Slice, reflect.Array:
			t, path = t.Elem(), path+"[]"
			continue
		}
		break
	}
	if t.Kind() != reflect.Struct || open[t] { // open: a type that holds itself is listed once
		return
	}
	open[t] = true
	defer delete(open, t)
	for name, ft := range namedFields(t) {
		*out = append(*out, join(path, name))
		keys(ft, join(path, name), open, out)
	}
}

// namedFields are t's JSON fields by name, an embedded struct's among them (the outer struct's own
// field wins a shared name, as in encoding/json).
func namedFields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	var embedded []reflect.Type
	for i := range t.NumField() {
		f := t.Field(i)
		tag, tagged := f.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" && tag == "-" {
			continue
		}
		if f.Anonymous && (!tagged || name == "") {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				embedded = append(embedded, et)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = f.Type
	}
	for _, et := range embedded {
		for name, ft := range namedFields(et) {
			if _, own := out[name]; !own {
				out[name] = ft
			}
		}
	}
	return out
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}
