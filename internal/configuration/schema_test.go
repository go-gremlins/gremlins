/*
 * Copyright 2026 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package configuration

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"
)

// The published JSON schema must describe exactly the keys a config file may
// set, deprecated ones included.
func TestSchemaMatchesKnownKeys(t *testing.T) {
	data, err := os.ReadFile("../../docs/docs/schema/configuration.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	var got []string
	var walk func(node map[string]any, prefix string)
	walk = func(node map[string]any, prefix string) {
		props, ok := node["properties"].(map[string]any)
		if !ok {
			got = append(got, prefix)

			return
		}
		for k, v := range props {
			child, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("schema property %s.%s is not an object", prefix, k)
			}
			walk(child, strings.TrimPrefix(prefix+"."+k, "."))
		}
	}
	walk(schema, "")

	// An editor must not flag an old key that still works.
	assertSameKeys(t, "schema", got, append(knownKeys(), oldKeys(RenamedSettings())...))
}

// An editor shows a key marked deprecated as such.
func TestSchemaMarksOldKeysDeprecated(t *testing.T) {
	data, err := os.ReadFile("../../docs/docs/schema/configuration.json")
	if err != nil {
		t.Fatal(err)
	}
	schema := viper.New()
	schema.SetConfigType("json")
	if err := schema.ReadConfig(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}

	for _, r := range RenamedSettings() {
		if !r.KeyChanged() {
			continue
		}
		path := "properties." + strings.ReplaceAll(r.OldKey, ".", ".properties.")
		if !schema.GetBool(path + ".deprecated") {
			t.Errorf("want %s marked deprecated in the schema", r.OldKey)
		}
		if got := schema.GetString(path + ".description"); !strings.Contains(got, r.NewKey) {
			t.Errorf("want the description of %s to name %s, got %q", r.OldKey, r.NewKey, got)
		}
	}
}

// The reference config in the docs must list every key a config file may set.
func TestDocsReferenceListsEveryKnownKey(t *testing.T) {
	page, err := os.ReadFile("../../docs/docs/usage/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	page = bytes.ReplaceAll(page, []byte("\r\n"), []byte("\n")) // a Windows checkout may convert line endings
	_, after, ok := bytes.Cut(page, []byte("### Reference"))
	if !ok {
		t.Fatal("no Reference section in the configuration docs")
	}
	_, block, _ := bytes.Cut(after, []byte("```yaml\n"))
	block, _, _ = bytes.Cut(block, []byte("```"))
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(block)); err != nil {
		t.Fatal(err)
	}

	keys := v.AllKeys()
	// An empty map has no leaf to list.
	if v.Get(UnleashThresholdPackagesKey) != nil {
		keys = append(keys, UnleashThresholdPackagesKey)
	}

	assertSameKeys(t, "docs reference", keys, knownKeys())
}

func assertSameKeys(t *testing.T, what string, got, want []string) {
	t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s keys differ from the known keys (-known +%s):\n%s", what, what, cmp.Diff(want, got))
	}
}
