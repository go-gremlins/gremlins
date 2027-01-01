/*
 * Copyright 2022 The Gremlins Authors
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

package engine

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestGetTestArgs(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		buildTags         string
		testExecutionTime time.Duration
		testCPU           int
		integrationMode   bool
		pkg               string
		tests             []string
		want              []string
	}{
		"should_not_include_tags_flag_when_build_tags_are_empty": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_include_tags_flag_when_build_tags_are_set": {
			buildTags:         "tag1,tag2",
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-tags", "tag1,tag2", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_pass_the_run_bound_as_the_test_timeout": {
			testExecutionTime: 30 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "30s", "-failfast", "example.com/my/package"},
		},
		"should_not_include_cpu_flag_when_test_cpu_is_zero": {
			testExecutionTime: 10 * time.Second,
			testCPU:           0,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_include_cpu_flag_when_test_cpu_is_nonzero": {
			testExecutionTime: 10 * time.Second,
			testCPU:           4,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "-cpu", "4", "example.com/my/package"},
		},
		"should_use_package_path_when_integration_mode_is_disabled": {
			testExecutionTime: 10 * time.Second,
			integrationMode:   false,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_use_dot_dot_dot_path_when_integration_mode_is_enabled": {
			testExecutionTime: 10 * time.Second,
			integrationMode:   true,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "./..."},
		},
		"should_include_all_flags_when_all_options_are_configured": {
			buildTags:         "integration",
			testExecutionTime: 10 * time.Second,
			testCPU:           2,
			integrationMode:   true,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-tags", "integration", "-timeout", "10s", "-failfast", "-cpu", "2", "./..."},
		},
		"should_run_only_the_selected_tests_when_the_map_named_them": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			tests:             []string{"TestOne", "TestTwo"},
			want: []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast",
				"-run", "^(TestOne|TestTwo)$", "example.com/my/package"},
		},
		"should_run_the_whole_suite_when_no_test_was_selected": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			tests:             []string{},
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sut := &mutantExecutor{
				buildTags:         tc.buildTags,
				testExecutionTime: tc.testExecutionTime,
				testCPU:           tc.testCPU,
				integrationMode:   tc.integrationMode,
			}

			if diff := cmp.Diff(tc.want, sut.getTestArgs("", testRun{pkgs: []string{tc.pkg}, tests: tc.tests})); diff != "" {
				t.Errorf("getTestArgs() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGetTestFailedStatus(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		exitCode    int
		buildFailed bool
		failedRun   bool
		want        mutator.Status
	}{
		"a test binary that ran and failed killed the mutant":  {exitCode: 1, failedRun: true, want: mutator.Killed},
		"a package that does not compile is not viable":        {exitCode: 1, buildFailed: true, want: mutator.NotViable},
		"a build failure outweighs a failed test binary":       {exitCode: 1, buildFailed: true, failedRun: true, want: mutator.NotViable},
		"exit 1 with no test binary that failed is no verdict": {exitCode: 1, want: mutator.Errored},
		"exit 2 is not viable":                                 {exitCode: 2, want: mutator.NotViable},
		"a signal-terminated run reached no verdict":           {exitCode: -1, failedRun: true, want: mutator.Errored},
		"any other code lives":                                 {exitCode: 3, failedRun: true, want: mutator.Lived},
		"exit 0 lives":                                         {exitCode: 0, want: mutator.Lived},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := getTestFailedStatus(tc.exitCode, tc.buildFailed, tc.failedRun); got != tc.want {
				t.Errorf("getTestFailedStatus(%d, %v, %v) = %s, want %s", tc.exitCode, tc.buildFailed, tc.failedRun, got, tc.want)
			}
		})
	}
}
