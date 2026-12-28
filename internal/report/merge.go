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

package report

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"go/token"
	"io"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
	"github.com/go-gremlins/gremlins/internal/shard"
)

// machineKeys are the settings that belong to the machine a shard ran on. The
// shards of a run must share every other one.
var machineKeys = []string{
	configuration.GremlinsSilentKey,
	configuration.UnleashOutputKey,
	configuration.UnleashCIOutputKey,
	configuration.UnleashCoverageProfileKey,
	configuration.UnleashCoverageElapsedKey,
	configuration.UnleashCoverageProfileOutKey,
	configuration.UnleashWorkersKey,
	configuration.UnleashTestMapDirKey,
	configuration.UnleashTestMapWorkersKey,
	configuration.UnleashCacheDirKey,
	configuration.UnleashShardKey,
}

// shardReport is the report of one shard, with the file it was read from.
type shardReport struct {
	path string
	internal.OutputResult
}

// Merge reads the JSON or JSON Lines reports of every shard of a run, and
// returns the results of the whole run with the settings it ran with. It
// fails unless each shard is there once and all come from the same run, and when
// one of outputs is a SARIF report and a LIVED mutant has no result for it.
func Merge(paths []string, outputs []Output) (Results, map[string]any, error) {
	shards := make([]shardReport, 0, len(paths))
	for _, p := range paths {
		s, err := readShard(p)
		if err != nil {
			return Results{}, nil, fmt.Errorf("%s: %w", p, err)
		}
		shards = append(shards, s)
	}
	if err := checkShards(shards); err != nil {
		return Results{}, nil, err
	}
	sarif := slices.ContainsFunc(outputs, func(o Output) bool { return o.Format == formatSARIF })
	results, err := mergeShards(shards, sarif)

	return results, shards[0].Config, err
}

func readShard(path string) (shardReport, error) {
	//nolint:gosec // the reports the user asked to merge
	data, err := os.ReadFile(path)
	if err != nil {
		return shardReport{}, err
	}
	result, err := decodeReport(data)
	if err != nil {
		return shardReport{}, err
	}
	if result.SchemaVersion != internal.SchemaVersion {
		return shardReport{}, fmt.Errorf("has schema_version %d, this Gremlins merges %d", result.SchemaVersion, internal.SchemaVersion)
	}
	if result.Shard == nil || result.Config == nil {
		return shardReport{}, errors.New("not the report of a --shard run")
	}
	// A setting left out here could be the one that fails the run.
	known := configuration.Effective()
	for _, k := range slices.Sorted(maps.Keys(result.Config)) {
		if _, ok := known[k]; !ok {
			return shardReport{}, fmt.Errorf("has the setting %s, which this Gremlins does not know", k)
		}
	}
	if result.Baseline.Status == internal.BaselineFailed {
		return shardReport{}, fmt.Errorf("the shard tested nothing, its unmutated tests failed: %s", result.Baseline.Reason)
	}

	return shardReport{path: path, OutputResult: result}, nil
}

// decodeReport reads a report in either format of --output.
func decodeReport(data []byte) (internal.OutputResult, error) {
	var first struct {
		Event string `json:"event"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&first); err != nil {
		return internal.OutputResult{}, fmt.Errorf("not a Gremlins report: %w", err)
	}
	if first.Event != "" {
		return decodeLines(data)
	}
	var result internal.OutputResult
	if err := json.Unmarshal(data, &result); err != nil {
		return internal.OutputResult{}, fmt.Errorf("not a Gremlins report: %w", err)
	}

	return result, nil
}

func decodeLines(data []byte) (internal.OutputResult, error) {
	var files []internal.OutputFile
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			return internal.OutputResult{}, errors.New("has no run line: the shard was interrupted or failed")
		}
		var line internal.MutantLine
		if err == nil {
			err = json.Unmarshal(raw, &line)
		}
		if err != nil {
			return internal.OutputResult{}, fmt.Errorf("not a Gremlins report: %w", err)
		}
		if line.Event == internal.EventMutant {
			files = append(files, internal.OutputFile{Filename: line.Filename, Mutations: []internal.Mutation{line.Mutation}})

			continue
		}
		var run internal.OutputResult
		if err := json.Unmarshal(raw, &run); err != nil {
			return internal.OutputResult{}, fmt.Errorf("not a Gremlins report: %w", err)
		}
		run.Files = files

		return run, nil
	}
}

// checkShards fails unless shards are every share of one run, each once.
func checkShards(shards []shardReport) error {
	first := shards[0]
	byIndex := map[int]string{}
	for _, s := range shards {
		if err := sameRun(first, s); err != nil {
			return err
		}
		if other, ok := byIndex[s.Shard.Index]; ok {
			return fmt.Errorf("%s and %s are both shard %d/%d", other, s.path, s.Shard.Index, s.Shard.Count)
		}
		byIndex[s.Shard.Index] = s.path
	}
	var missing []string
	for i := range first.Shard.Count {
		if _, ok := byIndex[i+1]; !ok {
			missing = append(missing, shard.Shard{Index: i + 1, Count: first.Shard.Count}.String())
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing the report of shard %s", strings.Join(missing, ", "))
	}

	return nil
}

// sameRun fails when b is no shard of the run a is a shard of.
func sameRun(a, b shardReport) error {
	differ := func(what string) error {
		return fmt.Errorf("%s and %s are not shards of the same run: %s", a.path, b.path, what)
	}
	if a.GoModule != b.GoModule {
		return differ(fmt.Sprintf("they test the modules %s and %s", a.GoModule, b.GoModule))
	}
	if a.Shard.Count != b.Shard.Count {
		return differ(fmt.Sprintf("one is of %d shards, the other of %d", a.Shard.Count, b.Shard.Count))
	}
	if !reflect.DeepEqual(a.Diff, b.Diff) {
		return differ("their --diff did not find the same changes")
	}
	if ea, eb := environmentOf(a), environmentOf(b); ea != eb {
		return differ(fmt.Sprintf("one ran on %s, the other on %s", ea, eb))
	}
	for _, k := range settingsOf(a, b) {
		if va, vb := fmt.Sprint(a.Config[k]), fmt.Sprint(b.Config[k]); va != vb {
			return differ(fmt.Sprintf("%s is %q in one and %q in the other", k, va, vb))
		}
	}
	if a.Shard.Digest != b.Shard.Digest {
		return differ("the module's code or the paths to test are not the same")
	}

	return nil
}

func environmentOf(s shardReport) string {
	e := s.Environment
	if e == nil {
		return "an unknown system"
	}

	return fmt.Sprintf("%s/%s with %s, Gremlins %s, GOFLAGS=%q and CGO_ENABLED=%s", e.OS, e.Arch, e.Go, e.Gremlins, e.GoFlags, e.CgoEnabled)
}

// settingsOf are the settings of either shard that both must share, sorted.
func settingsOf(a, b shardReport) []string {
	keys := slices.AppendSeq(slices.Collect(maps.Keys(a.Config)), maps.Keys(b.Config))
	keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(machineKeys, k) })
	slices.Sort(keys)

	return slices.Compact(keys)
}

// mergeShards joins what the shards found. They ran side by side, so the run
// took as long as the slowest; a timeout is the longest a shard allowed. With
// sarif, every LIVED mutant must have its SARIF result: code scanning closes the
// alert of one that is left out.
func mergeShards(shards []shardReport, sarif bool) (Results, error) {
	first := shards[0]
	results := Results{Module: first.GoModule, Environment: first.Environment, PackageTimeouts: map[string]time.Duration{}}
	if d := first.Diff; d != nil {
		results.DiffBase = d.Base
		results.DiffFiles, results.DiffUnmatched = readDiffFiles(d.Files)
	}
	if tm := first.TestMap; tm != nil {
		results.TestMap = &TestMapStats{Tests: tm.Tests, Mapped: tm.Mapped, Reused: tm.Reused}
	}
	for _, s := range shards {
		results.Elapsed = max(results.Elapsed, seconds(s.ElapsedTime))
		results.Timeout = max(results.Timeout, seconds(s.Timeout))
		for pkg, t := range s.PackageTimeouts {
			results.PackageTimeouts[pkg] = max(results.PackageTimeouts[pkg], seconds(t))
		}
		// The baseline that failed was refused, so a reason is why one was not verified.
		results.BaselineUnverified = cmp.Or(results.BaselineUnverified, s.Baseline.Reason)
		for _, f := range s.Files {
			for _, mutation := range f.Mutations {
				m, err := newReportedMutant(f.Filename, mutation)
				if err != nil {
					return Results{}, fmt.Errorf("%s: %w", s.path, err)
				}
				m.sarif = s.Shard.SARIF[mutation.ID]
				if sarif && m.status == mutator.Lived && m.sarif == nil {
					return Results{}, fmt.Errorf("%s: no SARIF result for the LIVED mutant %s: its shard ran an older Gremlins, so run the shards again with this one", s.path, mutation.ID)
				}
				results.Mutants = append(results.Mutants, m)
			}
		}
	}
	slices.SortStableFunc(results.Mutants, func(a, b mutator.Mutator) int {
		pa, pb := a.Position(), b.Position()

		return cmp.Or(cmp.Compare(pa.Filename, pb.Filename), cmp.Compare(pa.Line, pb.Line), cmp.Compare(pa.Column, pb.Column))
	})

	return results, nil
}

// readDiffFiles returns the changed files, and their names again when the run
// walked none of them.
func readDiffFiles(files []internal.DiffFile) ([]DiffFile, []string) {
	var out []DiffFile
	var names []string
	walked := false
	for _, f := range files {
		d := DiffFile{Name: f.Filename, Walked: f.Walked}
		for _, c := range f.Changes {
			d.Changes = append(d.Changes, [2]int{c.StartLine, c.EndLine})
		}
		out = append(out, d)
		names = append(names, f.Filename)
		walked = walked || f.Walked
	}
	if walked {
		return out, nil
	}

	return out, names
}

func seconds(s float64) time.Duration {
	return time.Duration(math.Round(s * float64(time.Second)))
}

// reportedMutant is a mutant read back from a report. It has what a report is
// made of and nothing to run: any other method of the interface panics.
type reportedMutant struct {
	mutator.Mutator
	sarif    any
	file     string
	mutation internal.Mutation
	status   mutator.Status
	typ      mutator.Type
}

func newReportedMutant(file string, m internal.Mutation) (reportedMutant, error) {
	st := slices.IndexFunc(mutator.Statuses, func(s mutator.Status) bool { return s.String() == m.Status })
	mt := slices.IndexFunc(mutator.Types, func(t mutator.Type) bool { return t.String() == m.Type })
	if st < 0 || mt < 0 {
		return reportedMutant{}, fmt.Errorf("mutant %s has status %q and type %q, which this Gremlins does not know", m.ID, m.Status, m.Type)
	}

	return reportedMutant{file: file, mutation: m, status: mutator.Statuses[st], typ: mutator.Types[mt]}, nil
}

func (m reportedMutant) ID() string             { return m.mutation.ID }
func (m reportedMutant) Pkg() string            { return m.mutation.Package }
func (m reportedMutant) Status() mutator.Status { return m.status }
func (m reportedMutant) Type() mutator.Type     { return m.typ }
func (m reportedMutant) TestsRun() []string     { return m.mutation.TestsRun }
func (m reportedMutant) CoverageReason() string { return m.mutation.CoverageReason }

func (m reportedMutant) Outcome() mutator.Outcome {
	return mutator.Outcome{Reason: mutator.Reason(m.mutation.Reason), Detail: m.mutation.ReasonDetail}
}

func (m reportedMutant) Position() token.Position {
	return token.Position{Filename: m.file, Line: m.mutation.Line, Column: m.mutation.Column}
}

func (m reportedMutant) OrigSnippet() []byte    { return []byte(m.mutation.Original) }
func (m reportedMutant) MutatedSnippet() []byte { return []byte(m.mutation.Mutated) }
