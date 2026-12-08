// Package testutil has helpers shared by the tests.
package testutil

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/shiroinock/terrier/cli/internal/doc"
)

// SchemaDir is <repo>/schema, found by walking up from the test's working
// directory (runtime.Caller is useless under -trimpath, which Nix uses).
func SchemaDir() string {
	dir, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "schema", "item.schema.json")); err == nil {
			return filepath.Join(dir, "schema")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("schema/ が見つからない")
		}
		dir = parent
	}
}

var names = []string{"item", "collection", "inbox"}

// Schemas compiles the three schemas; the result maps "item" etc.
func Schemas(t testing.TB) map[string]*jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	for _, n := range names {
		raw, err := os.ReadFile(filepath.Join(SchemaDir(), n+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.AddResource("https://github.com/shiroinock/terrier/schema/"+n+".schema.json", v); err != nil {
			t.Fatal(err)
		}
	}
	out := map[string]*jsonschema.Schema{}
	for _, n := range names {
		s, err := c.Compile("https://github.com/shiroinock/terrier/schema/" + n + ".schema.json")
		if err != nil {
			t.Fatal(err)
		}
		out[n] = s
	}
	return out
}

func norm(v any) any {
	switch x := v.(type) {
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case map[string]any:
		for k, e := range x {
			x[k] = norm(e)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = norm(e)
		}
		return x
	}
	return v
}

// ValidateFrontmatter checks a Markdown file's frontmatter against the schema
// chosen by its type, and returns the problem as an error.
func ValidateFrontmatter(s map[string]*jsonschema.Schema, data []byte) error {
	d, err := doc.Parse(data)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return err
	}
	which := "item"
	if m["type"] == "collection" {
		which = "collection"
	}
	return validateValue(s[which], norm(m))
}

// ValidateJSON checks a JSON document against a schema.
func ValidateJSON(s *jsonschema.Schema, data []byte) error {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return s.Validate(v)
}

func validateValue(s *jsonschema.Schema, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := ValidateJSON(s, b); err != nil {
		return fmt.Errorf("%w\n%s", err, b)
	}
	return nil
}
