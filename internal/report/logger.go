// Package report formats and outputs mutation testing results.
package report

import (
	"errors"
	"fmt"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// Filter maps mutation statuses to filter which mutants are logged.
type Filter = map[mutator.Status]struct{}

// ErrInvalidFilter is returned when an invalid status filter string is provided.
var ErrInvalidFilter = errors.New("invalid statuses filter, only 'lctkvsrefq' letters allowed")

// ErrInvalidDiffFilter is returned when an invalid diff status filter string is provided.
var ErrInvalidDiffFilter = errors.New("invalid statuses diff, only 'lk' letters allowed")

// MutantLogger prints mutant statuses based on filter and verbosity flags.
type MutantLogger struct {
	Filter
	DiffFilter Filter
}

// CheckStatusFilters returns an error if --output-statuses or
// --output-diff-statuses has a letter that means no status.
func CheckStatusFilters() error {
	if _, err := ParseFilter(configuration.Get[string](configuration.UnleashOutputStatusesKey)); err != nil {
		return fmt.Errorf("--output-statuses: %w", err)
	}
	if _, err := ParseDiffFilter(configuration.Get[string](configuration.UnleashOutputDiffStatusesKey)); err != nil {
		return fmt.Errorf("--output-diff-statuses: %w", err)
	}

	return nil
}

// NewLogger creates a new MutantLogger with filters from configuration.
func NewLogger() MutantLogger {
	outputStatuses := configuration.Get[string](configuration.UnleashOutputStatusesKey)
	f, err := ParseFilter(outputStatuses)
	if err != nil {
		log.Infof("output-statuses filter not applied: %s\n", err)
	}

	diffStatuses := configuration.Get[string](configuration.UnleashOutputDiffStatusesKey)
	df, err := ParseDiffFilter(diffStatuses)
	if err != nil {
		log.Infof("output-diff-statuses filter not applied: %s\n", err)
	}

	return MutantLogger{
		Filter:     f,
		DiffFilter: df,
	}
}

// Mutant logs a mutant if it passes the filter, then optionally prints the diff.
func (l MutantLogger) Mutant(m mutator.Mutator) {
	if l.Filter != nil {
		if _, ok := l.Filter[m.Status()]; !ok {
			return
		}
	}

	Mutant(m)

	if _, ok := l.DiffFilter[m.Status()]; ok {
		MutantDiff(m)
	}
}

// ParseFilter parses a status filter string into a Filter map.
// Valid characters are 'lctkvsrefq' representing different mutation statuses.
func ParseFilter(s string) (Filter, error) {
	if s == "" {
		return nil, nil
	}

	result := Filter{}

	for _, r := range s {
		switch r {
		case 'l':
			result[mutator.Lived] = struct{}{}
		case 'c':
			result[mutator.NotCovered] = struct{}{}
		case 't':
			result[mutator.TimedOut] = struct{}{}
			result[mutator.RunTimedOut] = struct{}{}
		case 'k':
			result[mutator.Killed] = struct{}{}
		case 'v':
			result[mutator.NotViable] = struct{}{}
		case 's':
			result[mutator.Skipped] = struct{}{}
		case 'r':
			result[mutator.Runnable] = struct{}{}
		case 'e':
			result[mutator.Errored] = struct{}{}
		case 'f':
			result[mutator.Flaky] = struct{}{}
		case 'q':
			result[mutator.Equivalent] = struct{}{}
		default:
			return nil, ErrInvalidFilter
		}
	}

	return result, nil
}

// ParseDiffFilter parses a diff status filter string into a Filter map.
// Valid characters are 'l' and 'k' representing Lived and Killed statuses.
func ParseDiffFilter(s string) (Filter, error) {
	if s == "" {
		return nil, nil
	}

	result := Filter{}

	for _, r := range s {
		switch r {
		case 'l':
			result[mutator.Lived] = struct{}{}
		case 'k':
			result[mutator.Killed] = struct{}{}
		default:
			return nil, ErrInvalidDiffFilter
		}
	}

	return result, nil
}
