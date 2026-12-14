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
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/report"
)

const eraseStatus = "\x1b[1A\x1b[2K\x1b[1A\x1b[2K\r"

type lockedBuffer struct {
	buf bytes.Buffer
	mu  sync.Mutex
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.buf.Reset()
}

func newFixedProgress() *report.Progress {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	return report.NewProgress(func() time.Time { return at })
}

func TestPlainWritesTheLineOnEachTick(t *testing.T) {
	p := newFixedProgress()
	out := &lockedBuffer{}
	ticks := make(chan time.Time)

	stop := report.StartPlain(p, out, ticks)
	ticks <- time.Time{}
	ticks <- time.Time{}
	stop()

	want := p.Line(false, 0) + "\n"
	if got := out.String(); got != want+want {
		t.Errorf("got %q, want two lines %q", got, want)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Error("plain output must not contain escape codes")
	}
}

func TestLiveWrapErasesWritesThenRedraws(t *testing.T) {
	p := newFixedProgress()
	buf := &lockedBuffer{}
	ticks := make(chan time.Time)
	l := report.StartLive(p, buf, func() int { return 80 }, ticks)
	defer l.Stop()
	buf.Reset()

	if _, err := fmt.Fprint(l.Wrap(buf), "result\n"); err != nil {
		t.Fatal(err)
	}

	want := eraseStatus + "result\n" + p.Bar(1) + "\n" + p.Line(true, 80) + "\n"
	if got := buf.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLiveStopErases(t *testing.T) {
	p := newFixedProgress()
	buf := &lockedBuffer{}
	ticks := make(chan time.Time, 1)
	l := report.StartLive(p, buf, func() int { return 80 }, ticks)

	l.Stop()
	after := buf.String()
	ticks <- time.Time{}

	if !strings.HasSuffix(after, eraseStatus) {
		t.Errorf("got %q, want it to end with the erase sequence", after)
	}
	if got := buf.String(); got != after {
		t.Errorf("a tick after Stop wrote %q", got[len(after):])
	}
}

func TestLiveWrapEndsAnUnterminatedWriteWithANewline(t *testing.T) {
	p := newFixedProgress()
	buf := &lockedBuffer{}
	l := report.StartLive(p, buf, func() int { return 80 }, make(chan time.Time))
	defer l.Stop()
	buf.Reset()

	if _, err := fmt.Fprint(l.Wrap(buf), "x"); err != nil {
		t.Fatal(err)
	}

	want := eraseStatus + "x\n" + p.Bar(1) + "\n" + p.Line(true, 80) + "\n"
	if got := buf.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The logger's stdout writer is wrapped too, and stdout may be a file or a
// pipe carrying a report: the newline that keeps the status off a message's
// row belongs to the terminal, not to the wrapped writer.
func TestLiveWrapLeavesAnUnterminatedWriteUntouchedInTheWrappedWriter(t *testing.T) {
	p := newFixedProgress()
	term, out := &lockedBuffer{}, &lockedBuffer{}
	l := report.StartLive(p, term, func() int { return 80 }, make(chan time.Time))
	defer l.Stop()
	term.Reset()

	if _, err := fmt.Fprint(l.Wrap(out), "x"); err != nil {
		t.Fatal(err)
	}

	if got := out.String(); got != "x" {
		t.Errorf("w got %q, want %q", got, "x")
	}
	want := eraseStatus + "\n" + p.Bar(1) + "\n" + p.Line(true, 80) + "\n"
	if got := term.String(); got != want {
		t.Errorf("term got %q, want %q", got, want)
	}
}

func TestLiveWrapEmptyWriteRedrawsWithoutANewline(t *testing.T) {
	p := newFixedProgress()
	term, out := &lockedBuffer{}, &lockedBuffer{}
	l := report.StartLive(p, term, func() int { return 80 }, make(chan time.Time))
	defer l.Stop()
	term.Reset()

	if n, err := l.Wrap(out).Write(nil); n != 0 || err != nil {
		t.Fatalf("Write(nil) = %d, %v, want 0, nil", n, err)
	}

	want := eraseStatus + p.Bar(1) + "\n" + p.Line(true, 80) + "\n"
	if got := term.String(); got != want {
		t.Errorf("term got %q, want %q", got, want)
	}
}

func TestLiveWrapAfterStopWritesUntouched(t *testing.T) {
	p := newFixedProgress()
	term, out := &lockedBuffer{}, &lockedBuffer{}
	l := report.StartLive(p, term, func() int { return 80 }, make(chan time.Time))
	l.Stop()
	term.Reset()

	if _, err := fmt.Fprint(l.Wrap(out), "late"); err != nil {
		t.Fatal(err)
	}

	if got := out.String(); got != "late" {
		t.Errorf("w got %q, want %q", got, "late")
	}
	if got := term.String(); got != "" {
		t.Errorf("terminal got %q, want nothing", got)
	}
}
