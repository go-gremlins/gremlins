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

package engine_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/shard"
)

// runShard lists the mutants of src that s holds, and the digest of them all.
func runShard(t *testing.T, src string, s shard.Shard) ([]string, string) {
	t.Helper()

	return runShardOfTree(t, src, s, "tree")
}

func runShardOfTree(t *testing.T, src string, s shard.Shard, tree string) ([]string, string) {
	t.Helper()
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc/calc.go": {Data: []byte(src)}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys), engine.WithShard(s, tree))
	res := mut.Run(context.Background())
	var ids []string
	for _, m := range res.Mutants {
		ids = append(ids, m.ID())
	}

	return ids, res.Digest
}

func TestShardsTestEveryMutantOnce(t *testing.T) {
	all, digest := runShard(t, idSource, shard.Shard{})
	if digest == "" {
		t.Error("want a digest of the mutants")
	}

	var merged []string
	for i := range 3 {
		ids, d := runShard(t, idSource, shard.Shard{Index: i + 1, Count: 3})
		if len(ids) == 0 || len(ids) == len(all) {
			t.Errorf("want shard %d/3 to hold a part of the %d mutants, got %d", i+1, len(all), len(ids))
		}
		if d != digest {
			t.Errorf("want every shard to see the same mutants, got %s and %s", digest, d)
		}
		merged = append(merged, ids...)
	}

	slices.Sort(all)
	slices.Sort(merged)
	if !slices.Equal(all, merged) {
		t.Errorf("want the shards to hold\n%q\ngot\n%q", all, merged)
	}
}

func TestDigestFollowsTheCode(t *testing.T) {
	_, digest := runShard(t, idSource, shard.Shard{Index: 1, Count: 3})
	for name, src := range map[string]string{
		"a mutant added": idSource + "\nvar other = 1 + 2\n",
		"a mutant moved": strings.Replace(idSource, "\n\n", "\n\n\n", 1),
	} {
		if _, got := runShard(t, src, shard.Shard{Index: 1, Count: 3}); got == digest {
			t.Errorf("%s: want another digest", name)
		}
	}
	// A deleted test or a changed literal leaves the mutants as they were.
	if _, got := runShardOfTree(t, idSource, shard.Shard{Index: 1, Count: 3}, "other tree"); got == digest {
		t.Error("other code with the same mutants: want another digest")
	}
}
