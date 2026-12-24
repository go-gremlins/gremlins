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
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/go-gremlins/gremlins/internal/configuration"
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

// CheckSplitFormat fails when --output is in a format the reports of a split run
// cannot have: a merge reads only Gremlins' own, and has no source code to
// write the others from.
func CheckSplitFormat() error {
	format, err := OutputFormat()
	if err != nil {
		return err
	}
	if showsOnlyMutants() {
		return fmt.Errorf("--output is in the format %s: the reports of a split run, and their merge, are json or jsonl", format)
	}

	return nil
}

// OutputFormat returns the format --output is written in: --output-format, or
// without it the one the file's extension names, JSON for any other.
func OutputFormat() (string, error) {
	switch f := configuration.Get[string](configuration.UnleashOutputFormatKey); f {
	case formatJSON, formatJSONL, formatElements, formatHTML, formatSARIF:
		return f, nil
	case "":
		switch filepath.Ext(configuration.Get[string](configuration.UnleashOutputKey)) {
		case ".jsonl":
			return formatJSONL, nil
		case ".html", ".htm":
			return formatHTML, nil
		case ".sarif":
			return formatSARIF, nil
		default:
			return formatJSON, nil
		}
	default:
		return "", fmt.Errorf("--output-format: unknown format %q, want json, jsonl, elements, html or sarif", f)
	}
}

// Stream writes a JSON Lines report: a line for each mutant as it gets its
// final status, then one for the run. A nil Stream writes nothing.
//
// It opens its file for the first line, so that a run that fails before it has
// one leaves no report.
type Stream struct {
	open func() (io.WriteCloser, error)
	w    io.WriteCloser
	err  error
}

// NewStream returns the Stream that writes --output, nil when the run writes no
// JSON Lines report.
func NewStream() (*Stream, error) {
	format, err := OutputFormat()
	if err != nil {
		return nil, err
	}
	output := configuration.Get[string](configuration.UnleashOutputKey)
	if output == "" || format != formatJSONL {
		return nil, nil
	}
	if output == Stdout {
		return &Stream{open: func() (io.WriteCloser, error) { return unclosed{stdout}, nil }}, nil
	}

	return &Stream{open: func() (io.WriteCloser, error) {
		//nolint:gosec // output path is from configuration, not arbitrary user input
		return os.Create(output)
	}}, nil
}

// unclosed is a writer whose Close leaves it open.
type unclosed struct{ io.Writer }

func (unclosed) Close() error { return nil }

// Mutant writes m's line. An error ends the stream and is returned by the
// run's report.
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

// Close closes the file of a run that ends without its report, if the Stream
// has opened it.
func (s *Stream) Close() error {
	if s == nil || s.w == nil {
		return nil
	}

	return s.w.Close()
}

// finish writes the run's line and closes the file, since a failed write may
// only show then. It returns the first error of the stream.
func (s *Stream) finish(result internal.OutputResult) error {
	s.write(internal.RunLine{Event: internal.EventRun, OutputResult: result})
	if s.err == nil {
		s.err = s.w.Close()
	}
	if s.err != nil {
		return fmt.Errorf("impossible to write the --output report: %w", s.err)
	}

	return nil
}

func (s *Stream) write(line any) {
	if s.err != nil {
		return
	}
	if s.w == nil {
		w, err := s.open()
		if err != nil {
			s.err = err

			return
		}
		s.w = w
	}
	data, _ := json.Marshal(line)
	// One write for the whole line, so that a reader never sees half of one.
	_, s.err = s.w.Write(append(data, '\n'))
}
