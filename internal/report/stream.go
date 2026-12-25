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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

// The formats of --output.
const (
	formatJSON     = "json"
	formatJSONL    = "jsonl"
	formatElements = "elements"
	formatHTML     = "html"
	formatSARIF    = "sarif"
)

// CheckShardFormat fails when one of outputs is in a format a shard cannot
// write. The formats of other tools have no place for a part of a run, which
// they would show as a whole one.
func CheckShardFormat(outputs []Output) error {
	for _, o := range outputs {
		if o.Format == formatSARIF {
			return fmt.Errorf("--output %s: a shard has only part of the results: write json, and give -o mutants.sarif to 'gremlins merge'", o)
		}
		if o.showsOnlyMutants() {
			return fmt.Errorf("--output %s: a shard has only part of the results, and 'gremlins merge' can't write %s: write json, or run without --shard", o, o.Format)
		}
	}

	return nil
}

// CheckMergeFormat fails when one of outputs is in a format that needs more
// than the reports of the shards hold.
func CheckMergeFormat(outputs []Output) error {
	for _, o := range outputs {
		if o.Format == formatHTML || o.Format == formatElements {
			return fmt.Errorf("--output %s: the shards' reports don't hold the replacement of every mutant: write json, jsonl or sarif, or run without --shard", o)
		}
	}

	return nil
}

// Stream writes the JSON Lines reports: a line for each mutant as it gets its
// final status, then one for the run. A nil Stream writes nothing.
//
// It opens its files for the first line, so that a run that fails before it has
// one leaves no report.
type Stream struct {
	files []*streamFile
}

// streamFile is one of the outputs of a Stream. An error ends it, and leaves
// the others going.
type streamFile struct {
	open func() (io.WriteCloser, error)
	w    io.WriteCloser
	err  error
}

// NewStream returns the Stream that writes the JSON Lines reports among
// outputs, nil when there are none.
func NewStream(outputs []Output) *Stream {
	var files []*streamFile
	for _, o := range outputs {
		if o.Format == formatJSONL {
			files = append(files, &streamFile{open: o.open})
		}
	}
	if files == nil {
		return nil
	}

	return &Stream{files: files}
}

func (o Output) open() (io.WriteCloser, error) {
	if o.Path == Stdout {
		return unclosed{stdout}, nil
	}

	return os.Create(o.Path)
}

// unclosed is a writer whose Close leaves it open.
type unclosed struct{ io.Writer }

func (unclosed) Close() error { return nil }

// Mutant writes m's line. An error ends the report it happened in and is
// returned by the run's report.
func (s *Stream) Mutant(m mutator.Mutator) {
	if s == nil {
		return
	}
	s.write(internal.MutantLine{
		Event:    internal.EventMutant,
		Filename: m.Position().Filename,
		Mutation: outputMutation(m),
	})
}

// Close closes the files of a run that ends without its report, those that the
// Stream has opened.
func (s *Stream) Close() error {
	if s == nil {
		return nil
	}
	var errs []error
	for _, f := range s.files {
		if f.w != nil {
			errs = append(errs, f.w.Close())
		}
	}

	return errors.Join(errs...)
}

// finish writes the run's line and closes the files, since a failed write may
// only show then. It returns the first error of each file.
func (s *Stream) finish(result internal.OutputResult) error {
	s.write(internal.RunLine{Event: internal.EventRun, OutputResult: result})
	var errs []error
	for _, f := range s.files {
		if f.err == nil {
			f.err = f.w.Close()
		}
		if f.err != nil {
			errs = append(errs, fmt.Errorf("impossible to write the --output report: %w", f.err))
		}
	}

	return errors.Join(errs...)
}

func (s *Stream) write(line any) {
	data, _ := json.Marshal(line)
	data = append(data, '\n')
	for _, f := range s.files {
		f.write(data)
	}
}

// write takes a whole line, so that a reader never sees half of one.
func (f *streamFile) write(line []byte) {
	if f.err != nil {
		return
	}
	if f.w == nil {
		w, err := f.open()
		if err != nil {
			f.err = err

			return
		}
		f.w = w
	}
	_, f.err = f.w.Write(line)
}
