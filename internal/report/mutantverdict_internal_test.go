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
	"testing"

	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestMutantVerdict(t *testing.T) {
	testCases := map[string]struct {
		statuses []mutator.Status
		want     int
	}{
		"every mutant killed":  {statuses: []mutator.Status{mutator.Killed, mutator.Killed}},
		"lived":                {statuses: []mutator.Status{mutator.Lived}, want: 13},
		"not covered":          {statuses: []mutator.Status{mutator.NotCovered}, want: 14},
		"timed out":            {statuses: []mutator.Status{mutator.TimedOut}, want: 15},
		"run timed out":        {statuses: []mutator.Status{mutator.RunTimedOut}, want: 15},
		"not viable":           {statuses: []mutator.Status{mutator.NotViable}, want: 16},
		"errored":              {statuses: []mutator.Status{mutator.Errored}, want: 17},
		"skipped":              {statuses: []mutator.Status{mutator.Skipped}, want: 18},
		"errored before lived": {statuses: []mutator.Status{mutator.Lived, mutator.Errored, mutator.Killed}, want: 17},
		"flaky":                {statuses: []mutator.Status{mutator.Flaky}, want: 21},
		"errored before flaky": {statuses: []mutator.Status{mutator.Flaky, mutator.Errored}, want: 17},
		"equivalent":           {statuses: []mutator.Status{mutator.Equivalent, mutator.Killed}, want: 22},
		"lived before equivalent": {
			statuses: []mutator.Status{mutator.Equivalent, mutator.Lived},
			want:     13,
		},
		"flaky before timed out": {
			statuses: []mutator.Status{mutator.TimedOut, mutator.Flaky},
			want:     21,
		},
		"timed out before not viable": {
			statuses: []mutator.Status{mutator.NotViable, mutator.TimedOut},
			want:     15,
		},
		"not viable before skipped":  {statuses: []mutator.Status{mutator.Skipped, mutator.NotViable}, want: 16},
		"skipped before not covered": {statuses: []mutator.Status{mutator.NotCovered, mutator.Skipped}, want: 18},
		"not covered before lived":   {statuses: []mutator.Status{mutator.Lived, mutator.NotCovered}, want: 14},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			err := mutantVerdict(tc.statuses)
			code := 0
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if code != tc.want {
				t.Errorf("want exit code %d, got %d (%v)", tc.want, code, err)
			}
		})
	}
}

func TestMutantVerdictWithNothingTestedFails(t *testing.T) {
	if err := mutantVerdict(nil); err == nil {
		t.Error("a run that tested nothing must not pass")
	}
}
