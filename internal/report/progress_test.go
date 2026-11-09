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

package report_test

import (
	"fmt"
	"go/token"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fatih/color"
	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func progressMutant(id string, status mutator.Status) stubMutant {
	return stubMutant{id: id, status: status, position: token.Position{Filename: id + ".go", Line: 3, Column: 7}}
}

func TestProgressLine(t *testing.T) {
	t.Parallel()

	const deadline = 2*time.Minute + 40*time.Second

	tests := []struct {
		name  string
		setup func(p *report.Progress, c *fakeClock)
		want  string
	}{
		{
			name: "nothing running",
			setup: func(p *report.Progress, c *fakeClock) {
				a, b := progressMutant("a", mutator.Killed), progressMutant("b", mutator.Runnable)
				p.Found(a)
				p.Found(b)
				p.Judged(a)
				c.advance(12*time.Minute + 40*time.Second)
			},
			want: "1/2 · 12m40s · killed 1 · lived 0 · timed out 0 · errored 0",
		},
		{
			name: "every status lands in its count",
			setup: func(p *report.Progress, _ *fakeClock) {
				for i, s := range []mutator.Status{mutator.Killed, mutator.Lived, mutator.TimedOut, mutator.RunTimedOut, mutator.Errored, mutator.NotViable} {
					m := progressMutant(fmt.Sprint(i), s)
					p.Found(m)
					p.Judged(m)
				}
			},
			want: "6/6 · 0m00s · killed 1 · lived 1 · timed out 2 · errored 1",
		},
		{
			name: "slowest is the oldest run",
			setup: func(p *report.Progress, c *fakeClock) {
				old, recent := progressMutant("old", mutator.Runnable), progressMutant("recent", mutator.Runnable)
				p.Found(old)
				p.Found(recent)
				p.TestStarted(old, deadline)
				c.advance(58 * time.Second)
				p.TestStarted(recent, deadline)
				c.advance(14 * time.Second)
			},
			want: "0/2 · 1m12s · killed 0 · lived 0 · timed out 0 · errored 0 · slowest 1m12s/2m40s old.go:3:7",
		},
		{
			name: "slowest is the run closest to its own deadline",
			setup: func(p *report.Progress, c *fakeClock) {
				long, short := progressMutant("long", mutator.Runnable), progressMutant("short", mutator.Runnable)
				p.Found(long)
				p.Found(short)
				p.TestStarted(long, 12*time.Minute)
				c.advance(time.Second)
				p.TestStarted(short, 2*time.Minute+5*time.Second)
				c.advance(99 * time.Second)
			},
			want: "0/2 · 1m40s · killed 0 · lived 0 · timed out 0 · errored 0 · slowest 1m39s/2m05s short.go:3:7",
		},
		{
			name: "judged but never found changes nothing",
			setup: func(p *report.Progress, _ *fakeClock) {
				p.Judged(progressMutant("ghost", mutator.NotCovered))
			},
			want: "0/0 · 0m00s · killed 0 · lived 0 · timed out 0 · errored 0",
		},
		{
			name: "hours",
			setup: func(_ *report.Progress, c *fakeClock) {
				c.advance(time.Hour + 2*time.Minute + 40*time.Second)
			},
			want: "0/0 · 1h02m40s · killed 0 · lived 0 · timed out 0 · errored 0",
		},
		{
			name: "exactly an hour",
			setup: func(_ *report.Progress, c *fakeClock) {
				c.advance(time.Hour)
			},
			want: "0/0 · 1h00m00s · killed 0 · lived 0 · timed out 0 · errored 0",
		},
		{
			name: "a finished run is no longer slowest",
			setup: func(p *report.Progress, _ *fakeClock) {
				m := progressMutant("a", mutator.Runnable)
				p.Found(m)
				p.TestStarted(m, deadline)
				p.TestFinished(m)
			},
			want: "0/1 · 0m00s · killed 0 · lived 0 · timed out 0 · errored 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &fakeClock{t: time.Unix(1000, 0)}
			p := report.NewProgress(c.now)
			tt.setup(p, c)

			if diff := cmp.Diff(tt.want, p.Line(false, 0)); diff != "" {
				t.Errorf("Line() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestProgressLineTruncatesByRunes(t *testing.T) {
	t.Parallel()

	c := &fakeClock{t: time.Unix(1000, 0)}
	p := report.NewProgress(c.now)
	full := p.Line(false, 0)

	got := p.Line(false, 20)

	if want := string([]rune(full)[:19]); got != want {
		t.Errorf("Line(false, 20) = %q, want %q", got, want)
	}
}

var escapeSequence = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func withColor(t *testing.T) {
	t.Helper()

	prev := color.NoColor
	color.NoColor = false
	t.Cleanup(func() { color.NoColor = prev })
}

func runningProgress(t *testing.T, elapsed time.Duration) *report.Progress {
	t.Helper()

	c := &fakeClock{t: time.Unix(1000, 0)}
	p := report.NewProgress(c.now)
	m := progressMutant("a", mutator.Runnable)
	p.Found(m)
	p.TestStarted(m, 2*time.Minute+40*time.Second)
	c.advance(elapsed)

	return p
}

func TestProgressLineColoured(t *testing.T) {
	withColor(t)

	tests := []struct {
		name    string
		elapsed time.Duration
		slowest string
		alert   bool
	}{
		{name: "yellow from 80% of the deadline", elapsed: 2*time.Minute + 8*time.Second, slowest: "slowest 2m08s/2m40s a.go:3:7", alert: true},
		{name: "plain below 80%", elapsed: time.Minute, slowest: "slowest 1m00s/2m40s a.go:3:7", alert: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runningProgress(t, tt.elapsed).Line(true, 0)

			yellow := color.New(color.FgYellow).Sprint(tt.slowest)
			if has := strings.Contains(got, yellow); has != tt.alert {
				t.Errorf("yellow slowest present = %v, want %v in %q", has, tt.alert, got)
			}
		})
	}
}

func TestProgressLineColoursEachCount(t *testing.T) {
	withColor(t)

	c := &fakeClock{t: time.Unix(1000, 0)}
	p := report.NewProgress(c.now)
	m := progressMutant("a", mutator.Killed)
	p.Found(m)
	p.Judged(m)

	got := p.Line(true, 0)

	for _, want := range []string{
		color.New(color.FgHiGreen).Sprint("killed 1"),
		color.New(color.FgRed).Sprint("lived 0"),
		color.New(color.FgGreen).Sprint("timed out 0"),
		color.New(color.FgRed).Sprint("errored 0"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Line(true, 0) = %q, want it to contain %q", got, want)
		}
	}
}

func TestProgressLineTruncatedKeepsEscapeSequencesWhole(t *testing.T) {
	withColor(t)

	p := runningProgress(t, 2*time.Minute+8*time.Second)
	plain := p.Line(false, 0)

	for width := 1; width <= len([]rune(plain)); width++ {
		got := p.Line(true, width)

		stripped := escapeSequence.ReplaceAllString(got, "")
		if want := p.Line(false, width); stripped != want {
			t.Fatalf("width %d: stripped = %q, want %q", width, stripped, want)
		}
		if n := len([]rune(stripped)); n > width-1 {
			t.Fatalf("width %d: line is %d columns, want it to leave the last one free", width, n)
		}
		if strings.Contains(stripped, "\x1b") {
			t.Fatalf("width %d: split escape sequence in %q", width, got)
		}
	}
}

// A segment that ends exactly at the width ends the line: the next, painted
// one must not be kept with no text, which would leave a bare colour pair.
func TestProgressLineTruncatedPaintsNoEmptySegment(t *testing.T) {
	withColor(t)

	p := runningProgress(t, 2*time.Minute+8*time.Second)
	plain := p.Line(false, 0)
	emptyPaint := regexp.MustCompile(`\x1b\[[0-9;]*m\x1b\[0m`)

	for width := 1; width <= len([]rune(plain)); width++ {
		if got := p.Line(true, width); emptyPaint.MatchString(got) {
			t.Fatalf("width %d: %q paints an empty segment", width, got)
		}
	}
}

func TestProgressBar(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		found, done int
		frame       int
		want        string
	}{
		{name: "partway", found: 310, done: 142, frame: 4, want: "⠼ [█████████░░░░░░░░░░░] 45%"},
		{name: "nothing found", frame: 0, want: "⠋ [░░░░░░░░░░░░░░░░░░░░] 0%"},
		{name: "frame wraps", found: 1, done: 1, frame: 11, want: "⠙ [████████████████████] 100%"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &fakeClock{t: time.Unix(1000, 0)}
			p := report.NewProgress(c.now)
			for i := range tt.found {
				m := progressMutant(string(rune('A'+i/100))+string(rune('a'+i%100)), mutator.Killed)
				p.Found(m)
				if i < tt.done {
					p.Judged(m)
				}
			}

			if diff := cmp.Diff(tt.want, p.Bar(tt.frame)); diff != "" {
				t.Errorf("Bar() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestProgressIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	p := report.NewProgress(time.Now)
	var wg sync.WaitGroup

	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := progressMutant(fmt.Sprint(i), mutator.Killed)
			p.Found(m)
			p.TestStarted(m, time.Minute)
			p.TestFinished(m)
			p.Judged(m)
		}()
	}
	for range 50 {
		_ = p.Line(true, 40)
		_ = p.Bar(1)
	}

	wg.Wait()
}
