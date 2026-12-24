/*
 * Copyright 2026 The Gremlins Authors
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

package schemata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/procgroup"
)

// ErrNoTestBinary reports a package whose `go test -c` succeeded without
// writing a binary: it has no test files.
var ErrNoTestBinary = errors.New("schemata: package has no test binary (no test files)")

// waitDelay bounds how long a killed `go test -c` may hold its output open
// through the compiler processes it started.
const waitDelay = 5 * time.Second //nomutant:arithmetic-base Cancel kills the whole group, which closes the output first, so no test sees this bound

// Build is the schema build of a module: the rewritten files the go
// command's -overlay lays over the module's own, and the test binaries built
// that way in the module itself, which is never written. Building through the
// overlay keeps every path the binaries embed -- what runtime.Caller reports
// -- naming a file of the module, which holds the original source, as it does
// without schemata.
type Build struct {
	// Dir is the absolute root of the module the binaries were built in.
	Dir string
	// Src holds each file Rewritten lists, at its path relative to the
	// module root: the content the overlay lays over the module's file.
	Src string
	// Binaries maps the import path of each package that built to its test
	// binary.
	Binaries map[string]string
	// Rewritten lists, sorted and relative to the module root, every file
	// the overlay rewrites or adds.
	Rewritten []string
	// NoTests holds each package that built without test files: it has no
	// binary, and its run passes without reaching any mutant.
	NoTests map[string]bool
	// Overlay is the go command's overlay file the binaries were built with:
	// a test that runs the go command needs it to build the same source.
	Overlay string
}

// BuildAll writes the rewritten files into workDir -- rewritten maps a
// package's import path to the files RewritePackage returned for it, keyed by
// absolute path under modRoot -- and compiles the test binary of every
// package in testPkgs in the module at modRoot with `go test -c -overlay`,
// which lays the rewritten files over the module's without writing them,
// at most runtime.GOMAXPROCS(0) at a time, all within timeout (a path listed
// twice is built once). A package whose build was cut off -- by timeout or
// a signal -- is built once more, at most half as many
// at a time, within a fresh timeout; a package whose source does not compile
// is not. A package whose files cannot be written or whose binary does not
// build has its error in the returned map and no binary; the other packages
// keep theirs. A build error's first line says whether the package does not
// compile, timed out or was killed, and whether that was after a retry. A
// package that builds without test files is in Build.NoTests, with neither.
// If the module root cannot be made absolute, every package has that error.
func BuildAll(ctx context.Context, modRoot, workDir, tags string, rewritten map[string]map[string][]byte,
	testPkgs []string, timeout time.Duration,
) (Build, map[string]error) {
	return buildAll(ctx, modRoot, workDir, tags, rewritten, testPkgs, timeout, buildTest)
}

// buildFunc compiles the test binary of pkg, in the module dir with the
// overlay file laid over it, to bin, with goTmp as the go command's GOTMPDIR,
// running at most procs build steps at once: buildTest's signature, and the
// seam the tests replace it through.
type buildFunc func(ctx context.Context, dir, goTmp, overlay, bin, tags, pkg string, procs int) error

// buildAll is BuildAll with the build of each package done by build.
func buildAll(ctx context.Context, modRoot, workDir, tags string, rewritten map[string]map[string][]byte,
	testPkgs []string, timeout time.Duration, build buildFunc,
) (Build, map[string]error) {
	// A path listed twice would start two `go test -c` writing one binary.
	testPkgs = uniquePackages(testPkgs)
	errs := map[string]error{}
	failAll := func(err error) (Build, map[string]error) {
		for _, p := range testPkgs {
			errs[p] = err
		}

		return Build{}, errs
	}
	// Absolute: the overlay's keys and values must not depend on the
	// directory the go command runs in.
	workDir, err := filepath.Abs(workDir)
	if err != nil {
		return failAll(fmt.Errorf("schemata: work dir: %w", err))
	}
	dir, err := filepath.Abs(modRoot)
	if err != nil {
		return failAll(fmt.Errorf("schemata: module root: %w", err))
	}
	binDir, err := mkdirTemp(workDir, "schemata-bin-*")
	if err != nil {
		return failAll(fmt.Errorf("schemata: binary dir: %w", err))
	}

	// The go command's work directories go here rather than the default
	// TMPDIR, so that a build killed at the deadline -- which cannot clean
	// up after itself -- leaves nothing outside workDir, and this function
	// can remove what it left.
	goTmp, err := mkdirTemp(workDir, "schemata-gotmp-*")
	if err != nil {
		return failAll(fmt.Errorf("schemata: build temp dir: %w", err))
	}
	defer func() { _ = os.RemoveAll(goTmp) }()

	src, err := mkdirTemp(workDir, "schemata-src-*")
	if err != nil {
		return failAll(fmt.Errorf("schemata: source dir: %w", err))
	}
	b := Build{Dir: dir, Src: src, Binaries: map[string]string{}, NoTests: map[string]bool{}}
	for _, p := range slices.Sorted(maps.Keys(rewritten)) {
		// Half a package's rewrite would not compile, failing every package
		// that imports it: the overlay keeps none of it.
		if rels, err := writeFiles(dir, src, rewritten[p]); err == nil {
			b.Rewritten = append(b.Rewritten, rels...)
		} else {
			errs[p] = err
		}
	}
	slices.Sort(b.Rewritten)
	overlay, err := writeOverlay(binDir, dir, src, b.Rewritten)
	if err != nil {
		return failAll(err)
	}
	b.Overlay = overlay

	names := binaryNames(testPkgs)
	var mu sync.Mutex
	// round builds pkgs, at most parallel at a time, all within timeout,
	// recording each binary in b and returning each failure.
	round := func(pkgs []string, parallel int) map[string]error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		failed := map[string]error{}
		var wg sync.WaitGroup
		sem := make(chan struct{}, parallel)
		// parallel builds at once share the CPUs, rather than each
		// running GOMAXPROCS steps of its own.
		procs := max(1, runtime.GOMAXPROCS(0)/parallel)
		for _, p := range pkgs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				bin := filepath.Join(binDir, names[p])
				err := build(ctx, dir, goTmp, overlay, bin, tags, p, procs)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case errors.Is(err, ErrNoTestBinary):
					b.NoTests[p] = true
				case err != nil:
					failed[p] = err
				default:
					b.Binaries[p] = bin
				}
			}()
		}
		wg.Wait()

		return failed
	}

	var todo []string
	for _, p := range testPkgs {
		if errs[p] == nil {
			todo = append(todo, p)
		}
	}
	// A build cut off -- at the deadline, by a signal, by the memory limit
	// -- says nothing about the source, only about the machine: it gets one
	// more go, at half the parallelism, with a fresh bound. A compile error
	// would only recur. Once the run itself has ended, nothing built would
	// be used, so nothing is retried and the error stays the run's.
	first := round(todo, runtime.GOMAXPROCS(0))
	var retry []string
	for _, p := range slices.Sorted(maps.Keys(first)) {
		err := first[p]
		switch kind := classifyBuild(err); {
		case ctx.Err() != nil:
			errs[p] = err
		case kind == buildDoesNotCompile:
			errs[p] = &buildError{pkg: p, kind: kind, err: err}
		default:
			retry = append(retry, p)
		}
	}
	if len(retry) == 0 {
		return b, errs
	}
	log.Infof("schemata: rebuilding %d packages whose build was cut off\n", len(retry))
	for p, err := range round(retry, max(1, runtime.GOMAXPROCS(0)/2)) {
		if ctx.Err() == nil {
			err = &buildError{pkg: p, kind: classifyBuild(err), retried: true, err: err}
		}
		errs[p] = err
	}

	return b, errs
}

// buildFailure is why a package's test binary did not build.
type buildFailure int

const (
	// buildDoesNotCompile is a failure the source caused: retrying it
	// would only fail again.
	buildDoesNotCompile buildFailure = iota
	// buildTimedOut is a build its bound cut off.
	buildTimedOut
	// buildKilled is a build a signal or the memory limit stopped.
	buildKilled
)

func (k buildFailure) String() string {
	switch k {
	case buildTimedOut:
		return "timed out"
	case buildKilled:
		return "was killed"
	case buildDoesNotCompile:
	}

	return "does not compile"
}

// classifyBuild says why the build that returned err failed: its bound
// ended (the context's error), or the go command or a compiler or linker it
// started was stopped -- by a signal, which the go command reports as
// "signal: killed" for a child, or by the memory limit, which shows in the
// output -- or else the source does not compile.
func classifyBuild(err error) buildFailure {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return buildTimedOut
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == -1 {
		return buildKilled
	}
	if msg := err.Error(); strings.Contains(msg, "signal: killed") || showsOutOfMemory(msg) {
		return buildKilled
	}

	return buildDoesNotCompile
}

// buildError is the failure of a package's build, with why it failed on its
// first line -- the line a netted mutant's log line carries -- and the
// build's own error, holding its output, below.
type buildError struct {
	pkg     string
	kind    buildFailure
	retried bool
	err     error
}

func (e *buildError) Error() string {
	retried := ""
	if e.retried {
		retried = " after a retry"
	}

	return fmt.Sprintf("schemata: build %s %s%s\n%v", e.pkg, e.kind, retried, e.err)
}

func (e *buildError) Unwrap() error { return e.err }

// uniquePackages returns pkgs without repeats, each at its first position.
func uniquePackages(pkgs []string) []string {
	seen := make(map[string]bool, len(pkgs))
	out := make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}

	return out
}

// writeFiles writes files, keyed by absolute path under modRoot, to the same
// places under dir, and returns their paths relative to the module root.
func writeFiles(modRoot, dir string, files map[string][]byte) ([]string, error) {
	var rels []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		rel, err := filepath.Rel(modRoot, path)
		if err != nil || !filepath.IsAbs(path) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rels, fmt.Errorf("schemata: %s is not a file under %s", path, modRoot)
		}
		dst := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return rels, fmt.Errorf("schemata: write %s: %w", rel, err)
		}
		if err := writeFile(dst, files[path], 0o600); err != nil {
			return rels, fmt.Errorf("schemata: write %s: %w", rel, err)
		}
		rels = append(rels, rel)
	}

	return rels, nil
}

// writeOverlay writes, into binDir, the go command's overlay file that lays
// each file rels names in src over the same file in the module dir, and
// returns its path. No binary is named like it: theirs end in .test.
func writeOverlay(binDir, dir, src string, rels []string) (string, error) {
	replace := make(map[string]string, len(rels))
	for _, rel := range rels {
		replace[filepath.Join(dir, rel)] = filepath.Join(src, rel)
	}
	// A map of strings always encodes.
	data, _ := json.Marshal(struct{ Replace map[string]string }{replace}) //nolint:errchkjson // see above
	path := filepath.Join(binDir, "overlay.json")
	if err := writeFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("schemata: overlay: %w", err)
	}

	return path, nil
}

// mkdirTemp and writeFile are os.MkdirTemp and os.WriteFile, which a test
// replaces to fail a build's file system steps.
var (
	mkdirTemp = os.MkdirTemp
	writeFile = os.WriteFile
)

// NoCoverage returns the go test flags that turn coverage off, over a GOFLAGS
// that turns it on. A go test with an -overlay needs them: with coverage on, the
// go command builds the original of an overlaid file. -cover=false comes last,
// because -coverpkg and -coverprofile turn coverage on, even when empty.
func NoCoverage() []string {
	return []string{"-coverpkg=", "-coverprofile=", "-cover=false"}
}

// NoListCoverage is NoCoverage for go list, and for go/packages, which runs it:
// with coverage on, they load the instrumented originals. go list has no
// -coverprofile.
func NoListCoverage() []string {
	return []string{"-coverpkg=", "-cover=false"}
}

// tagsFlag returns the go command's flag for tags, none when they are empty: an
// empty -tags would replace the one in GOFLAGS.
func tagsFlag(tags string) []string {
	if tags == "" {
		return nil
	}

	return []string{"-tags=" + tags}
}

// buildTest compiles the test binary of pkg, in the module dir with the
// overlay file laid over it, to bin, with goTmp as the go command's GOTMPDIR
// and -p procs. The go command runs in its own process group, and the deadline kills the
// whole group: killing only the go command would leave its compile and link
// processes running, competing with whatever runs next.
func buildTest(ctx context.Context, dir, goTmp, overlay, bin, tags, pkg string, procs int) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("schemata: build %s: %w", pkg, err)
	}
	args := []string{"test", "-c", "-vet=off", "-p=" + strconv.Itoa(procs), "-overlay=" + overlay, "-o", bin}
	args = slices.Concat(args, tagsFlag(tags), NoCoverage(), []string{pkg})
	cmd := exec.CommandContext(ctx, "go", args...) //nolint:gosec // G204: a fixed tool, the package list is the caller's
	cmd.Dir = dir
	// PWD, because the go command takes its working directory from it when it
	// names cmd.Dir, and otherwise from the OS, which resolves symlinks. An
	// explicit Env gets no PWD from os/exec, and the inherited one names
	// Gremlins' own directory. On macOS TMPDIR is under /var, a symlink to
	// /private/var: the resolved module path matched none of the overlay's
	// keys, every binary was built from the unmutated source, and every mutant
	// came back NOT COVERED.
	cmd.Env = append(os.Environ(), "GOTMPDIR="+goTmp, "PWD="+dir)
	procgroup.Setup(cmd)
	cmd.Cancel = func() error { return procgroup.Kill(cmd) }
	cmd.WaitDelay = waitDelay
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Start()
	if err == nil {
		procgroup.Track(cmd)
		err = cmd.Wait()
		// Kill releases what Track holds, and ends anything the build left.
		_ = procgroup.Kill(cmd)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("schemata: build %s: %w\n%s", pkg, ctxErr, out.Bytes())
	}
	if err != nil {
		return fmt.Errorf("schemata: build %s: %w\n%s", pkg, err, out.Bytes())
	}
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("%w: %s", ErrNoTestBinary, pkg)
	}

	return nil
}

// outOfMemoryMarkers are what the go command, a compiler or a linker prints
// when it runs out of memory: the Go runtime ("out of memory", "cannot
// allocate memory", "failed to reserve ...", "cannot reserve ...") and the
// dynamic loader ("failed to map segment").
var outOfMemoryMarkers = []string{
	"out of memory",
	"cannot allocate memory",
	"failed to reserve",
	"cannot reserve",
	"failed to map segment",
}

// showsOutOfMemory reports whether s holds one of outOfMemoryMarkers.
func showsOutOfMemory(s string) bool {
	for _, m := range outOfMemoryMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}

	return false
}

// unsafeNameChars matches what binaryNames replaces in an import path.
var unsafeNameChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// binaryNames gives each import path a distinct file name for its test
// binary: the path with every character outside [A-Za-z0-9._-] replaced by
// '_', suffixed with a counter when two paths sanitise alike.
func binaryNames(pkgs []string) map[string]string {
	sorted := slices.Clone(pkgs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	names := make(map[string]string, len(sorted))
	used := map[string]bool{}
	for _, p := range sorted {
		base := unsafeNameChars.ReplaceAllString(p, "_")
		name := base + ".test"
		for i := 2; used[name]; i++ {
			name = base + "-" + strconv.Itoa(i) + ".test"
		}
		used[name] = true
		names[p] = name
	}

	return names
}

// BuildTimeout is the bound on the whole schema build of pkgs packages:
// configured when it is positive, otherwise allowance, the per-mutant
// compile allowance, for each package, but never under minBuildTimeout.
func BuildTimeout(configured, allowance time.Duration, pkgs int) time.Duration {
	if configured > 0 {
		return configured
	}

	return max(allowance*time.Duration(pkgs), minBuildTimeout)
}

// minBuildTimeout is the least bound BuildTimeout derives.
const minBuildTimeout = 10 * time.Minute
