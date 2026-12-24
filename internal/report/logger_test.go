package report_test

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

// The error names every letter ParseFilter accepts.
func TestErrInvalidFilterNamesEveryLetter(t *testing.T) {
	letters := "lctkvsrefq"
	if _, err := report.ParseFilter(letters); err != nil {
		t.Fatalf("ParseFilter(%q) = %v", letters, err)
	}
	if !strings.Contains(report.ErrInvalidFilter.Error(), "'"+letters+"'") {
		t.Errorf("ErrInvalidFilter = %q, want it to name %q", report.ErrInvalidFilter, letters)
	}
}

func TestCheckStatusFilters(t *testing.T) {
	tests := map[string]struct {
		err                    error
		statuses, diffStatuses string
		want                   string
	}{
		"neither set":            {},
		"every letter":           {statuses: "lctkvsrefq", diffStatuses: "lk"},
		"unknown status":         {statuses: "lz", err: report.ErrInvalidFilter, want: "--output-statuses: "},
		"a status with no diffs": {statuses: "lc", diffStatuses: "lc", err: report.ErrInvalidDiffFilter, want: "--output-diff-statuses: "},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defer configuration.Reset()
			configuration.Set(configuration.UnleashOutputStatusesKey, tt.statuses)
			configuration.Set(configuration.UnleashOutputDiffStatusesKey, tt.diffStatuses)

			err := report.CheckStatusFilters()

			if !errors.Is(err, tt.err) {
				t.Fatalf("want %v, got %v", tt.err, err)
			}
			if err != nil && !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("want an error starting with %q, got %q", tt.want, err)
			}
		})
	}
}

func Test_parseFilter(t *testing.T) {
	tests := []struct {
		filter string
		want   report.Filter
		err    error
	}{
		{
			filter: "lc",
			want: report.Filter{
				mutator.Lived:      struct{}{},
				mutator.NotCovered: struct{}{},
			},
		},
		{
			filter: "tkvs",
			want: report.Filter{
				mutator.TimedOut:    struct{}{},
				mutator.RunTimedOut: struct{}{},
				mutator.Killed:      struct{}{},
				mutator.NotViable:   struct{}{},
				mutator.Skipped:     struct{}{},
			},
		},
		{
			filter: "r",
			want: report.Filter{
				mutator.Runnable: struct{}{},
			},
		},
		{
			filter: "e",
			want: report.Filter{
				mutator.Errored: struct{}{},
			},
		},
		{
			filter: "f",
			want: report.Filter{
				mutator.Flaky: struct{}{},
			},
		},
		{
			filter: "",
		},
		{
			filter: "lnc",
			want:   nil,
			err:    report.ErrInvalidFilter,
		},
	}
	for _, tt := range tests {
		t.Run(tt.filter, func(t *testing.T) {
			got, err := report.ParseFilter(tt.filter)
			if !errors.Is(err, tt.err) {
				t.Errorf("ParseFilter() error = %v, wantErr %v", err, tt.err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseFilter() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseDiffFilter(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		input      string
		wantFilter report.Filter
		wantErr    error
	}{
		"should_return_nil_when_input_is_empty": {
			input: "",
		},
		"should_return_error_when_input_contains_invalid_character": {
			input:   "x",
			wantErr: report.ErrInvalidDiffFilter,
		},
		"should_return_error_when_invalid_character_is_mixed_with_valid": {
			input:   "lx",
			wantErr: report.ErrInvalidDiffFilter,
		},
		"should_return_filter_with_lived_when_input_is_l": {
			input:      "l",
			wantFilter: report.Filter{mutator.Lived: struct{}{}},
		},
		"should_return_filter_with_killed_when_input_is_k": {
			input:      "k",
			wantFilter: report.Filter{mutator.Killed: struct{}{}},
		},
		"should_return_filter_with_both_statuses_when_input_is_lk": {
			input:      "lk",
			wantFilter: report.Filter{mutator.Lived: struct{}{}, mutator.Killed: struct{}{}},
		},
		"should_deduplicate_repeated_characters": {
			input:      "ll",
			wantFilter: report.Filter{mutator.Lived: struct{}{}},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := report.ParseDiffFilter(tc.input)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("expected err %v, got: %v", tc.wantErr, err)
			}

			if !reflect.DeepEqual(got, tc.wantFilter) {
				t.Errorf("ParseDiffFilter() got = %v, want %v", got, tc.wantFilter)
			}
		})
	}
}

func TestLogger(t *testing.T) {
	out := &bytes.Buffer{}
	defer out.Reset()
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	m := stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: fakePosition}

	configuration.Set(configuration.UnleashOutputStatusesKey, "lp")
	logger := report.NewLogger() // prints error

	logger.Mutant(m) // prints Not covered because no filter

	m.status = mutator.Killed

	configuration.Set(configuration.UnleashOutputStatusesKey, "")
	logger = report.NewLogger()

	logger.Mutant(m) // prints Killed because no filter

	configuration.Set(configuration.UnleashOutputStatusesKey, "l")
	logger = report.NewLogger()

	logger.Mutant(m) // Killed filtered

	m.status = mutator.Lived

	logger.Mutant(m) // prints Lived because no filter

	got := out.String()

	want := "output-statuses filter not applied: " + report.ErrInvalidFilter.Error() + "\n" +
		"   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	if !cmp.Equal(got, want) {
		t.Error(cmp.Diff(got, want))
	}
}

func TestLoggerOutputStatusesAndDiffStatusesTogether(t *testing.T) {
	t.Run("mutant filtered by output-statuses produces no output at all, even if diff-statuses would match", func(t *testing.T) {
		out := &bytes.Buffer{}
		errOut := &bytes.Buffer{}
		log.Init(out, errOut)
		defer log.Reset()

		configuration.Set(configuration.UnleashOutputStatusesKey, "k")
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "l")
		defer configuration.Reset()

		logger := report.NewLogger()
		logger.Mutant(stubMutant{
			status:         mutator.Lived,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		})

		if out.Len() > 0 {
			t.Errorf("expected no output for filtered-out mutant, got: %q", out.String())
		}
		if errOut.Len() > 0 {
			t.Errorf("expected no error output for filtered-out mutant, got: %q", errOut.String())
		}
	})

	t.Run("mutant passing output-statuses filter prints status and diff when diff-statuses matches", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		configuration.Set(configuration.UnleashOutputStatusesKey, "k")
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "k")
		defer configuration.Reset()

		logger := report.NewLogger()
		logger.Mutant(stubMutant{
			status:         mutator.Killed,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		})

		got := out.String()
		statusLine := "        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"
		if !strings.HasPrefix(got, statusLine) {
			t.Errorf("expected status line prefix, got: %q", got)
		}
		if !strings.Contains(got, "-x > y") || !strings.Contains(got, "+x >= y") {
			t.Errorf("expected diff lines in output, got: %q", got)
		}
	})
}

func TestLoggerOutputDiffStatuses(t *testing.T) {
	livedWithSnippets := stubMutant{
		status:         mutator.Lived,
		mutantType:     mutator.ConditionalsBoundary,
		position:       fakePosition,
		originSnippet:  []byte("x > y\n"),
		mutatedSnippet: []byte("x >= y\n"),
	}
	statusLine := "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	t.Run("prints diff when status matches output-diff-statuses", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "l")
		defer configuration.Reset()

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if !strings.HasPrefix(got, statusLine) {
			t.Errorf("expected status line prefix, got: %q", got)
		}
		if !strings.Contains(got, "-x > y") || !strings.Contains(got, "+x >= y") {
			t.Errorf("expected diff lines in output, got: %q", got)
		}
	})

	t.Run("does not print diff when status does not match output-diff-statuses", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()
		configuration.Set(configuration.UnleashOutputDiffStatusesKey, "k")
		defer configuration.Reset()

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if got != statusLine {
			t.Errorf("expected only status line, got: %q", got)
		}
	})

	t.Run("does not print diff when output-diff-statuses is not set", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		logger := report.NewLogger()
		logger.Mutant(livedWithSnippets)

		got := out.String()
		if got != statusLine {
			t.Errorf("expected only status line, got: %q", got)
		}
	})
}
