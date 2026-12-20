// The drift guard for science_schema.json: the file publishes the science database's schema version
// as data, so that a deployment can read it at the commit it deploys without parsing Go. It must be
// the number of migrations, which is what a database opened by this gateway has as its user_version.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

const scienceSchemaFile = "science_schema.json"

func TestScienceSchemaFileDrift(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(scienceSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Schema  *int   `json:"schema"`
		About   string `json:"about"`
		Version *int   `json:"science_schema_version"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("%s: %v", scienceSchemaFile, err)
	}
	if dec.More() {
		t.Errorf("%s: more after the object", scienceSchemaFile)
	}
	// The keys exactly as readers look them up: encoding/json would also take another case.
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		t.Fatalf("%s: %v", scienceSchemaFile, err)
	}
	for _, k := range []string{"schema", "about", "science_schema_version"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("%s: no key %q", scienceSchemaFile, k)
		}
	}
	if f.Schema == nil || *f.Schema != 1 {
		t.Errorf("%s: schema must be 1 (a reader of the file depends on its fields)", scienceSchemaFile)
	}
	if f.About == "" {
		t.Errorf("%s: about is empty", scienceSchemaFile)
	}
	if f.Version == nil {
		t.Fatalf("%s: no science_schema_version", scienceSchemaFile)
	}
	if want := len(scienceMigrations); *f.Version != want {
		t.Errorf("%s: science_schema_version is %d, but scienceMigrations has %d: a change that adds a migration sets it to %d",
			scienceSchemaFile, *f.Version, want, want)
	}

	// The file's number is what a database really gets, not only the length of a list.
	s, err := openScienceDB("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if v, err := s.schemaVersion(); err != nil || v != *f.Version {
		t.Errorf("a new database: user_version %d %v, %s says %d", v, err, scienceSchemaFile, *f.Version)
	}
}
