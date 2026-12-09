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
	"io"
	"sync"
	"time"
)

// The trailing \r returns the cursor to column 0, e.g. after a terminal echoes ^C.
const eraseStatus = "\x1b[1A\x1b[2K\x1b[1A\x1b[2K\r"

// StartPlain writes the uncoloured status line and a newline to w on every
// tick. The returned stop function ends the writer goroutine and waits for it,
// so nothing is written after it returns.
func StartPlain(p *Progress, w io.Writer, ticks <-chan time.Time) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-ticks:
				// A failing progress stream must not abort the run.
				_, _ = io.WriteString(w, p.Line(false, 0)+"\n")
			case <-done:
				return
			}
		}
	}()

	return func() {
		close(done)
		<-finished
	}
}

// Live keeps two status lines (bar and counters) at the bottom of a terminal
// while other output scrolls above them.
type Live struct {
	term     io.Writer
	progress *Progress
	width    func() int
	done     chan struct{}
	finished chan struct{}
	frame    int
	mu       sync.Mutex
	stopped  bool
}

// StartLive draws the status once, then redraws it on every tick. width is
// asked at each draw so that a resized terminal is followed.
func StartLive(p *Progress, term io.Writer, width func() int, ticks <-chan time.Time) *Live {
	l := &Live{
		term:     term,
		progress: p,
		width:    width,
		done:     make(chan struct{}),
		finished: make(chan struct{}),
	}
	l.mu.Lock()
	l.draw()
	l.mu.Unlock()
	go l.redrawOn(ticks)

	return l
}

func (l *Live) redrawOn(ticks <-chan time.Time) {
	defer close(l.finished)
	for {
		select {
		case <-ticks:
			l.redraw()
		case <-l.done:
			return
		}
	}
}

func (l *Live) redraw() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	l.erase()
	l.draw()
}

// draw and erase ignore write errors: a broken terminal must not abort the
// run. Callers hold l.mu.
func (l *Live) draw() {
	status := l.progress.Bar(l.frame) + "\n" + l.progress.Line(true, l.width()) + "\n"
	l.frame++
	_, _ = io.WriteString(l.term, status)
}

func (l *Live) erase() {
	_, _ = io.WriteString(l.term, eraseStatus)
}

// Wrap returns a writer that, under the view's lock, erases the status lines
// on the terminal, writes to w, and redraws them. After Stop it writes to w
// untouched.
func (l *Live) Wrap(w io.Writer) io.Writer {
	return &liveWriter{live: l, w: w}
}

// Stop stops redrawing, waits for the redraw goroutine, and erases the status
// lines. It must be called once.
func (l *Live) Stop() {
	close(l.done)
	<-l.finished
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
	l.erase()
}

type liveWriter struct {
	live *Live
	w    io.Writer
}

func (lw *liveWriter) Write(b []byte) (int, error) {
	lw.live.mu.Lock()
	defer lw.live.mu.Unlock()
	if lw.live.stopped {
		return lw.w.Write(b)
	}
	lw.live.erase()
	n, err := lw.w.Write(b)
	// A message without a newline would share its row with the status, and the
	// next erase would wipe it. The newline goes to the terminal: w may be a
	// stdout redirected to a file, which must get the message unchanged.
	if len(b) > 0 && b[len(b)-1] != '\n' {
		_, _ = io.WriteString(lw.live.term, "\n")
	}
	lw.live.draw()

	return n, err
}
