// Package jsonkeys compares the keys of a JSON document with the keys a Go type reads, as
// encoding/json reads it: Unknown names the keys of a document the type has no field for, so a
// config file's typing mistake is an error instead of a silent default; Keys lists every key the
// type reads, so a test can ask that each one is documented.
//
// A key's path joins its names with dots; a map's keys are written "*" (a config's map keys are API
// keys and node tokens: they never appear in a path, so a path is safe to log) and an array's
// elements "[]", with the element's index in Unknown: "accounts.email.smtp_host", "keys.*.rpm",
// "projects[2].quota".
//
// Fields are matched as encoding/json matches them: by the json tag's name or the field's own,
// letter case ignored; a field tagged "-" or not exported is none; an embedded struct's fields count
// as the outer struct's. A type with its own UnmarshalJSON is checked only where the document has an
// object for a struct (the config's NodeToken: a plain string or an object of its fields).
//
// SPDX-License-Identifier: Apache-2.0
package jsonkeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Unknown returns the paths of the keys in data that t has no field for, sorted; t is a struct type
// or a pointer to one. An error means data is not JSON.
func Unknown(data []byte, t reflect.Type) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var out []string
	unknown(doc, t, "", &out)
	sort.Strings(out)
	return out, nil
}

func unknown(v any, t reflect.Type, path string, out *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch v := v.(type) {
	case map[string]any:
		switch t.Kind() {
		case reflect.Struct:
			fs := fields(t)
			for k, child := range v {
				ft, ok := fs[strings.ToLower(k)]
				if !ok {
					*out = append(*out, join(path, k))
					continue
				}
				unknown(child, ft, join(path, k), out)
			}
		case reflect.Map:
			for _, child := range v {
				unknown(child, t.Elem(), join(path, "*"), out)
			}
		}
	case []any:
		if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			for i, child := range v {
				unknown(child, t.Elem(), fmt.Sprintf("%s[%d]", path, i), out)
			}
		}
	}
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

// fields are t's JSON fields by lower-case name, for matching a document's key.
func fields(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for name, ft := range namedFields(t) {
		out[strings.ToLower(name)] = ft
	}
	return out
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
