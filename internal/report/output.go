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
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cast"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

// Output is one report the run writes.
type Output struct {
	// Format is one of json, jsonl, elements, html and sarif.
	Format string
	// Path is absolute, or Stdout.
	Path string
}

// String returns o as a value of --output that names the same report.
func (o Output) String() string {
	return o.Format + "=" + o.Path
}

// showsOnlyMutants reports whether o's format can't say why a run tested
// nothing: only those of Gremlins can, and in the others a report without
// mutants reads as a module without any.
func (o Output) showsOnlyMutants() bool {
	return o.Format == formatElements || o.Format == formatHTML || o.Format == formatSARIF
}

// Outputs returns the reports --output asks for, in the order given. It fails
// on a value it cannot read, and when two outputs would write the same place.
func Outputs() ([]Output, error) {
	values, err := outputValues()
	if err != nil {
		return nil, err
	}
	var outputs []Output
	for _, value := range values {
		if value == "" {
			continue
		}
		o, err := parseOutput(value)
		if err != nil {
			return nil, err
		}
		if err := checkUnused(outputs, o.Path); err != nil {
			return nil, err
		}
		outputs = append(outputs, o)
	}

	return outputs, nil
}

// outputValues reads the raw setting, since viper's own conversion to a list
// splits a single file at its spaces.
func outputValues() ([]string, error) {
	var items []any
	switch v := configuration.Get[any](configuration.UnleashOutputKey).(type) {
	case nil:
		return nil, nil
	case []string:
		return v, nil
	case []any:
		items = v
	default:
		items = []any{v}
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, err := cast.ToStringE(item)
		if err != nil {
			return nil, fmt.Errorf("%s: want a file or a list of files, each with its type before a = if it has one: %w", configuration.UnleashOutputKey, err)
		}
		values = append(values, value)
	}

	return values, nil
}

func parseOutput(value string) (Output, error) {
	format, path, typed := strings.Cut(value, "=")
	if !typed || strings.ContainsAny(format, "/"+string(filepath.Separator)) {
		format, path = formatOf(value), value
	}
	switch format {
	case formatJSON, formatJSONL, formatElements, formatHTML, formatSARIF:
	default:
		return Output{}, fmt.Errorf("--output %s: unknown type %q, want json, jsonl, elements, html or sarif; write ./%s for a file of that name", value, format, value)
	}
	if path == "" {
		return Output{}, fmt.Errorf("--output %s: name the file to write, or - for standard output", value)
	}
	if path == Stdout {
		return Output{Format: format, Path: path}, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Output{}, fmt.Errorf("cannot resolve --output: %w", err)
	}

	return Output{Format: format, Path: abs}, nil
}

// formatOf is the format a file's extension names, JSON for any other.
func formatOf(path string) string {
	switch filepath.Ext(path) {
	case ".jsonl":
		return formatJSONL
	case ".html", ".htm":
		return formatHTML
	case ".sarif":
		return formatSARIF
	default:
		return formatJSON
	}
}

// shortcut: links and letter case are not resolved, compare with os.SameFile if someone hits it.
func checkUnused(outputs []Output, path string) error {
	if !slices.ContainsFunc(outputs, func(o Output) bool { return o.Path == path }) {
		return nil
	}
	if path == Stdout {
		return errors.New("--output: only one output can go to standard output")
	}

	return fmt.Errorf("--output: two outputs name %s", path)
}
