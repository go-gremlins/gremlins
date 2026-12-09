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
	"io"
	"os"
	"time"

	"github.com/fatih/color"
	"github.com/mattn/go-isatty"

	"github.com/go-gremlins/gremlins/internal/configuration"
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
// live view only on a terminal and without --silent; otherwise a plain line,
// so that CI logs and --silent runs still show the run is alive.
func progressModeFor(dryRun, silent, stderrIsTerminal bool) progressMode {
	switch {
	case dryRun:
		return progressNone
	case silent || !stderrIsTerminal:
		return progressPlain
	default:
		return progressLive
	}
}

func stderrIsTerminal() bool {
	fd := os.Stderr.Fd()

	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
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
		restore := log.Redirect(live.Wrap(infoWriter()), live.Wrap(color.Error))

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

// infoWriter is where the logger writes information: stderr when the report
// takes stdout (see log.InfoToErr).
func infoWriter() io.Writer {
	if configuration.Get[string](configuration.UnleashOutputKey) == report.Stdout {
		return color.Error
	}

	return color.Output
}
