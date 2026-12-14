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

import (
	"bytes"
	"testing"
	"time"

	"github.com/fatih/color"

	"github.com/go-gremlins/gremlins/internal/report"
)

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

// Each view starts and stops cleanly; the live view draws its status on the
// terminal at once.
func TestStartProgressStartsAndStopsEachView(t *testing.T) {
	for _, mode := range []progressMode{progressNone, progressPlain, progressLive} {
		term := &bytes.Buffer{}
		saved := color.Error
		color.Error = term
		stop := startProgress(report.NewProgress(time.Now), mode)
		stop()
		color.Error = saved

		if drew := term.Len() > 0; drew != (mode == progressLive) {
			t.Errorf("mode %d: drew %t on the terminal, want %t", mode, drew, mode == progressLive)
		}
	}
}

func TestLiveViewFits(t *testing.T) {
	testCases := []struct {
		name       string
		isTerminal bool
		width      int
		goos       string
		term       string
		want       bool
	}{
		{name: "terminal with a width", isTerminal: true, width: 80, goos: "linux", term: "xterm", want: true},
		{name: "one column is a width", isTerminal: true, width: 1, goos: "darwin", term: "", want: true},
		{name: "not a terminal", width: 80, goos: "linux", term: "xterm"},
		{name: "unknown width", isTerminal: true, width: 0, goos: "linux", term: "xterm"},
		{name: "windows console", isTerminal: true, width: 80, goos: "windows", term: "xterm"},
		{name: "dumb terminal", isTerminal: true, width: 80, goos: "linux", term: "dumb"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			width := func() int {
				if !tc.isTerminal {
					t.Error("asked the width of something that isn't a terminal")
				}

				return tc.width
			}
			if got := liveViewFits(tc.isTerminal, width, tc.goos, tc.term); got != tc.want {
				t.Errorf("liveViewFits(%v, %d, %q, %q) = %v, want %v", tc.isTerminal, tc.width, tc.goos, tc.term, got, tc.want)
			}
		})
	}
}
