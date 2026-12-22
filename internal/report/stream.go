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
)

// OutputFormat returns the format --output is written in: --output-format, or
// without it the one the file's extension names, JSON for any other.
func OutputFormat() (string, error) {
	switch f := configuration.Get[string](configuration.UnleashOutputFormatKey); f {
	case formatJSON, formatJSONL, formatElements, formatHTML:
		return f, nil
	case "":
		switch filepath.Ext(configuration.Get[string](configuration.UnleashOutputKey)) {
		case ".jsonl":
			return formatJSONL, nil
		case ".html", ".htm":
			return formatHTML, nil
		default:
			return formatJSON, nil
		}
	default:
		return "", fmt.Errorf("--output-format: unknown format %q, want json, jsonl, elements or html", f)
	}
}

// Stream writes a JSON Lines report: a line for each mutant as it gets its
// final status, then one for the run. A nil Stream writes nothing.
type Stream struct {
	w     io.Writer
	close func() error
	err   error
}

// OpenStream opens --output for a JSON Lines report, and returns nil when the
// run writes no such report. It is called before the run, so that a file that
// cannot be written stops it at once.
func OpenStream() (*Stream, error) {
	format, err := OutputFormat()
	if err != nil {
		return nil, err
	}
	output := configuration.Get[string](configuration.UnleashOutputKey)
	if output == "" || format != formatJSONL {
		return nil, nil
	}
	if output == Stdout {
		return &Stream{w: stdout, close: func() error { return nil }}, nil
	}
	// The mode is the one os.Create uses.
	//nolint:gosec // output path is from configuration, not arbitrary user input
	f, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, fmt.Errorf("impossible to write the --output file: %w", err)
	}

	return &Stream{w: f, close: f.Close}, nil
}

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

// Close closes the file the Stream writes.
func (s *Stream) Close() error {
	if s == nil {
		return nil
	}

	return s.close()
}

// finish writes the run's line, and returns the first error of the stream.
func (s *Stream) finish(result internal.OutputResult) error {
	s.write(internal.RunLine{Event: internal.EventRun, OutputResult: result})
	if s.err != nil {
		return fmt.Errorf("impossible to write the --output report: %w", s.err)
	}

	return nil
}

func (s *Stream) write(line any) {
	if s.err != nil {
		return
	}
	data, _ := json.Marshal(line)
	// One write for the whole line, so that a reader never sees half of one.
	_, s.err = s.w.Write(append(data, '\n'))
}
