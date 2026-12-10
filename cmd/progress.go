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
	"os"
	"runtime"
	"time"

	"github.com/fatih/color"
	"github.com/mattn/go-isatty"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/report"
)

const (
	liveEvery  = 200 * time.Millisecond
	plainEvery = 30 * time.Second
)

// progressMode is how a run shows its progress on stderr.
type progressMode int

const (
	progressNone progressMode = iota
	progressPlain
	progressLive
)

// progressModeFor picks the view: none for a dry run, which tests nothing; the
// live view only where it can be drawn (liveViewPossible) and without
// --silent; otherwise a plain line, so that CI logs and --silent runs still
// show the run is alive.
func progressModeFor(dryRun, silent, liveViewPossible bool) progressMode {
	switch {
	case dryRun:
		return progressNone
	case silent || !liveViewPossible:
		return progressPlain
	default:
		return progressLive
	}
}

// liveViewPossible is true on a terminal whose width is known and that
// understands cursor movement.
func liveViewPossible() bool {
	fd := os.Stderr.Fd()
	isTerminal := isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)

	return liveViewFits(isTerminal, termWidth, runtime.GOOS, os.Getenv("TERM"))
}

// liveViewFits is liveViewPossible's decision, apart from the terminal it
// reads. width is asked only of a terminal.
func liveViewFits(isTerminal bool, width func() int, goos, term string) bool {
	// The live view hasn't been verified on a Windows console.
	return isTerminal && width() > 0 && goos != "windows" && term != "dumb"
}

// startProgress shows p on stderr in the given mode until the returned
// function is called. In the live view the logger writes through it, so that
// result lines scroll above the status.
func startProgress(p *report.Progress, mode progressMode) func() {
	switch mode {
	case progressPlain:
		t := time.NewTicker(plainEvery)
		stopView := report.StartPlain(p, os.Stderr, t.C)

		return func() {
			t.Stop()
			stopView()
		}
	case progressLive:
		t := time.NewTicker(liveEvery)
		live := report.StartLive(p, color.Error, termWidth, t.C)
		restore := log.Redirect(live.Wrap)

		return func() {
			t.Stop()
			// Stopped first, the view lets wrapped writes through, so no log
			// line can land on a status line it would no longer erase.
			live.Stop()
			restore()
		}
	case progressNone:
	}

	return func() {}
}
