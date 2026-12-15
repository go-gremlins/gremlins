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

package report

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

const (
	barCells = 20
	spinner  = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
	// A run is flagged once it has used this share of its deadline.
	alertNumerator, alertDenominator = 4, 5
	lineSeparator                    = " · "
)

type testRun struct {
	started  time.Time
	deadline time.Duration
	position string
}

// Progress tracks a run for the progress views; safe for concurrent use.
// It satisfies engine.Progress without importing engine.
type Progress struct {
	now     func() time.Time
	found   map[string]struct{}
	running map[string]testRun
	start   time.Time

	mu       sync.Mutex
	done     int
	killed   int
	lived    int
	timedOut int
	errored  int
}

// NewProgress returns a Progress whose elapsed time counts from this call.
func NewProgress(now func() time.Time) *Progress {
	return &Progress{
		now:     now,
		start:   now(),
		found:   map[string]struct{}{},
		running: map[string]testRun{},
	}
}

// Found records a mutant that will be judged.
func (p *Progress) Found(m mutator.Mutator) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.found[m.ID()] = struct{}{}
}

// Judged records a mutant's verdict. A mutant that was never Found, such as
// a NOT COVERED one, is ignored.
func (p *Progress) Judged(m mutator.Mutator) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := p.found[m.ID()]; !ok {
		return
	}

	p.done++

	//nolint:exhaustive // the other statuses only add to done
	switch m.Status() {
	case mutator.Killed:
		p.killed++
	case mutator.Lived:
		p.lived++
	case mutator.TimedOut, mutator.RunTimedOut:
		p.timedOut++
	case mutator.Errored:
		p.errored++
	}
}

// TestStarted records that a go test run for m began, with its deadline.
func (p *Progress) TestStarted(m mutator.Mutator, deadline time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.running[m.ID()] = testRun{started: p.now(), deadline: deadline, position: m.Position().String()}
}

// TestFinished records that the go test run for m ended.
func (p *Progress) TestFinished(m mutator.Mutator) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.running, m.ID())
}

type segment struct {
	paint func(a ...any) string
	text  string
}

// Line renders the status line. Truncation to width runes (none when width
// <= 0) happens before colouring so an escape sequence is never cut.
func (p *Progress) Line(colored bool, width int) string {
	segments := p.segments()
	if width > 0 {
		// Stop one column short: some consoles wrap as soon as the last
		// column is filled.
		segments = truncate(segments, width-1)
	}

	var b strings.Builder
	for _, s := range segments {
		if colored && s.paint != nil {
			b.WriteString(s.paint(s.text))
		} else {
			b.WriteString(s.text)
		}
	}

	return b.String()
}

func (p *Progress) segments() []segment {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	segs := []segment{
		{text: fmt.Sprintf("%d/%d", p.done, len(p.found))},
		{text: lineSeparator},
		{text: clock(now.Sub(p.start))},
		{text: lineSeparator},
		{text: fmt.Sprintf("killed %d", p.killed), paint: fgHiGreen},
		{text: lineSeparator},
		{text: fmt.Sprintf("lived %d", p.lived), paint: fgRed},
		{text: lineSeparator},
		{text: fmt.Sprintf("timed out %d", p.timedOut), paint: fgGreen},
		{text: lineSeparator},
		{text: fmt.Sprintf("errored %d", p.errored), paint: fgRed},
	}

	if run, ok := p.slowest(); ok {
		elapsed := now.Sub(run.started)
		slowest := segment{text: fmt.Sprintf("slowest %s/%s %s", clock(elapsed), clock(run.deadline), run.position)}
		if elapsed*alertDenominator >= run.deadline*alertNumerator {
			slowest.paint = fgHiYellow
		}
		segs = append(segs, segment{text: lineSeparator}, slowest)
	}

	return segs
}

// slowest is the run that has used the largest share of its deadline, since
// the runs' deadlines differ with the timeouts of their packages.
func (p *Progress) slowest() (testRun, bool) {
	var slowest testRun
	share := -1.0

	now := p.now()
	for _, r := range p.running {
		if s := float64(now.Sub(r.started)) / float64(r.deadline); s > share { //nomutant:conditionals-boundary two runs with one share are as close to their deadlines
			slowest, share = r, s
		}
	}

	return slowest, len(p.running) > 0
}

func truncate(segs []segment, width int) []segment {
	var kept []segment

	for _, s := range segs {
		runes := []rune(s.text)
		if len(runes) >= width {
			s.text = string(runes[:width])

			return append(kept, s)
		}
		width -= len(runes)
		kept = append(kept, s)
	}

	return kept
}

// Bar renders the spinner at frame and a bar of the share of mutants judged.
func (p *Progress) Bar(frame int) string {
	p.mu.Lock()
	done, total := p.done, len(p.found)
	p.mu.Unlock()

	cells, pct := 0, 0
	if total > 0 {
		cells, pct = done*barCells/total, done*100/total
	}

	spin := []rune(spinner)[frame%len([]rune(spinner))]

	return fmt.Sprintf("%c [%s%s] %d%%", spin, strings.Repeat("█", cells), strings.Repeat("░", barCells-cells), pct)
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%dh%02dm%02ds", s/3600, s%3600/60, s%60)
	}

	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}
