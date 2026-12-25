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
	"bytes"
	"regexp"
	"sync"
)

// maxScannedLine bounds how much of one output line outputScanner keeps: go's
// FAIL line is "FAIL", an import path and either a duration or a marker.
const maxScannedLine = 512

// goFailedTestRun is the line go prints for a test binary that ran and did
// not pass: a failing test, a panic, or a binary that exited non-zero.
var goFailedTestRun = regexp.MustCompile(`^FAIL\t\S+\t\d+\.\d+s$`)

// goFailedTest is the line a test binary prints for each test that failed. A
// binary whose -timeout expires prints none for the test it stopped.
var goFailedTest = regexp.MustCompile(`^\s*--- FAIL: `)

// goFailedTopTest starts the line of a failed top-level test; a subtest's is
// indented. The test name follows it, up to " (".
var goFailedTopTest = []byte("--- FAIL: ")

// maxKilledBy caps how many failed tests outputScanner names for one run.
const maxKilledBy = 100

// goSignalPrefix starts the line go prints right before a test binary's FAIL
// line when that binary was terminated by a signal, such as an OOM kill.
var goSignalPrefix = []byte("signal: ")

// goToolSignalled is the line go prints for a build tool, such as the
// compiler or the linker, that was terminated by a signal before it wrote
// anything: "pkg: /path/to/compile: signal: killed". go starts it at column 0;
// a test's own output is indented, so a test that reports a signalled
// subprocess ("    x_test.go:12: run: signal: killed") does not match.
var goToolSignalled = regexp.MustCompile(`^\S.*: signal: [a-z][a-z ()]*$`)

// goPanic starts what a Go program prints when it panics.
var goPanic = []byte("panic: ")

// goRunTimedOut starts what a test binary prints when its -timeout expires.
var goRunTimedOut = []byte("panic: test timed out after ")

// headLines is how many non-blank lines of a run with no verdict the log
// shows: go's "# pkg" header alone doesn't say what failed.
const headLines = 5

// goBuildFailed is the line go prints for a package that does not compile.
var goBuildFailed = regexp.MustCompile(`^FAIL\t\S+ \[build failed\]$`)

// outputScanner is an io.Writer that reads go test's output line by line and
// keeps only what classifies the run, so its memory use is bounded.
type outputScanner struct {
	line        []byte
	head        [][]byte // the first headLines non-blank lines
	mu          sync.Mutex
	overflow    bool
	afterSignal bool // the previous line was go's "signal: …" line
	failedRun   bool
	buildFailed bool
	signalled   bool
	toolKilled  bool
	runTimedOut bool
	failedTest  bool
	badMutantID bool
	reached     bool
	panicked    bool
	// failing holds the top-level tests that failed in the binary whose
	// output is being read, until go's FAIL line names its package.
	failing  []string
	killedBy []string
}

func (s *outputScanner) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(p)
	for more := true; more; {
		var chunk []byte
		chunk, p, more = bytes.Cut(p, []byte{'\n'})
		if room := maxScannedLine - len(s.line); len(chunk) > room {
			chunk = chunk[:room]
			s.overflow = true
		}
		s.line = append(s.line, chunk...)
		if more {
			s.endLine()
		}
	}

	return n, nil
}

// endLine judges the line just completed.
func (s *outputScanner) endLine() {
	l := bytes.TrimSuffix(s.line, []byte("\r"))
	if !s.overflow {
		switch {
		case goFailedTestRun.Match(l) && s.afterSignal:
			s.signalled = true
			s.failing = s.failing[:0]
		case goFailedTestRun.Match(l):
			s.failedRun = true
			s.nameFailing(l)
		case goBuildFailed.Match(l):
			s.buildFailed = true
		case bytes.HasPrefix(l, goRunTimedOut):
			s.runTimedOut = true
		case bytes.HasPrefix(l, goBadMutantID):
			s.badMutantID = true
		case bytes.HasPrefix(l, goReachNotRecorded):
			s.reached = true
		case goFailedTest.Match(l):
			s.failedTest = true
			s.noteFailing(l)
		case bytes.HasPrefix(l, goPanic):
			s.panicked = true
		case goToolSignalled.Match(l):
			s.toolKilled = true
		}
	}
	s.afterSignal = !s.overflow && bytes.HasPrefix(l, goSignalPrefix)
	if len(s.head) < headLines && len(bytes.TrimSpace(l)) > 0 {
		s.head = append(s.head, append([]byte(nil), l...))
	}
	s.line = s.line[:0]
	s.overflow = false
}

// noteFailing keeps the name of the top-level test that l says failed.
func (s *outputScanner) noteFailing(l []byte) {
	name, ok := bytes.CutPrefix(l, goFailedTopTest)
	if !ok || len(s.failing)+len(s.killedBy) >= maxKilledBy {
		return
	}
	name, _, _ = bytes.Cut(name, []byte(" ("))
	s.failing = append(s.failing, string(name))
}

// nameFailing qualifies the failed tests kept so far with the package that
// go's FAIL line l names.
func (s *outputScanner) nameFailing(l []byte) {
	pkg := string(bytes.Split(l, []byte{'\t'})[1])
	for _, name := range s.failing {
		s.killedBy = append(s.killedBy, pkg+"."+name)
	}
	s.failing = s.failing[:0]
}

// failedTestsIn names the top-level tests a test binary of pkg, run by
// itself, said failed: it prints no FAIL line naming its package.
func (s *outputScanner) failedTestsIn(pkg string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.failing))
	for _, name := range s.failing {
		names = append(names, pkg+"."+name)
	}

	return names
}

// failedTests names the top-level tests that failed, as "<import path>.<test
// name>", in the order go reported them.
func (s *outputScanner) failedTests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.killedBy...)
}

// sawFailedTestRun reports whether go said a test binary it ran failed.
func (s *outputScanner) sawFailedTestRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.failedRun
}

// sawRunTimeout reports whether a test binary said its tests ran past -timeout.
func (s *outputScanner) sawRunTimeout() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.runTimedOut
}

// sawBadMutantID reports whether a schema binary refused its mutant ID.
func (s *outputScanner) sawBadMutantID() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.badMutantID
}

// sawReached reports whether a schema binary said that it reached its mutant
// but could not record it.
func (s *outputScanner) sawReached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.reached
}

// sawFailedTest reports whether a test binary said one of its tests failed.
func (s *outputScanner) sawFailedTest() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.failedTest
}

// sawPanic reports whether a test binary panicked, other than at its
// -timeout or on a refused mutant ID.
func (s *outputScanner) sawPanic() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.panicked
}

// sawBuildFailure reports whether go said a package did not compile.
func (s *outputScanner) sawBuildFailure() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.buildFailed
}

// sawSignalledBuildTool reports whether go said a build tool was terminated by
// a signal. The build then fails for the machine, not for the mutant.
func (s *outputScanner) sawSignalledBuildTool() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.toolKilled
}

// sawSignalledTestBinary reports whether go said a test binary it ran was
// terminated by a signal. go exits 1 for that too, so it is no kill.
func (s *outputScanner) sawSignalledTestBinary() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.signalled
}

// outputHead is the first headLines non-blank lines of the output, counting an
// unfinished last line, for the log of a run with no verdict. Lines after the
// first are indented on lines of their own.
func (s *outputScanner) outputHead() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	lines := s.head
	if len(lines) < headLines && len(bytes.TrimSpace(s.line)) > 0 {
		lines = append(lines[:len(lines):len(lines)], s.line)
	}
	if len(lines) == 0 {
		return "(no output)"
	}

	return string(bytes.Join(lines, []byte("\n\t")))
}
