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

package cmd

import "testing"

func TestProgressModeFor(t *testing.T) {
	testCases := []struct {
		name   string
		dryRun bool
		silent bool
		liveOK bool
		want   progressMode
	}{
		{name: "dry run on a terminal", dryRun: true, liveOK: true, want: progressNone},
		{name: "dry run, silent, no terminal", dryRun: true, silent: true, want: progressNone},
		{name: "silent on a terminal", silent: true, liveOK: true, want: progressPlain},
		{name: "silent, no terminal", silent: true, want: progressPlain},
		{name: "terminal", liveOK: true, want: progressLive},
		{name: "live view not possible (no terminal, unknown width, Windows or dumb)", want: progressPlain},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := progressModeFor(tc.dryRun, tc.silent, tc.liveOK); got != tc.want {
				t.Errorf("progressModeFor(%t, %t, %t) = %d, want %d", tc.dryRun, tc.silent, tc.liveOK, got, tc.want)
			}
		})
	}
}
